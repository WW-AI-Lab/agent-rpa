// scheduler_test.go 覆盖 spec orchestrator「Scheduler 多触发排程」三个
// scenario（tasks 2.3）：cron 触发经准入门、事件触发串联上游输出、触发可停用。
package orchestrator

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/WW-AI-Lab/Agent-RPA/internal/runmodel"
)

// Scenario《cron 触发经准入门》：到点产生的请求与手动触发一致过 policy
// 准入，无旁路；未到点不触发。
func TestCronTriggerGoesThroughAdmission(t *testing.T) {
	gate := &fakeGate{}
	broker := newFakeBroker()
	mgr, store := newTestRunManager(t, gate, broker, &fakeRunner{})
	clock := newFakeClock()
	sch := NewScheduler(mgr, WithSchedClock(clock.Now))

	if err := sch.Register(Trigger{
		ID:       "daily-price",
		Kind:     TriggerCron,
		Interval: time.Hour,
		Request:  ExecRequest{SkillRef: "skill://shop/price"},
	}); err != nil {
		t.Fatalf("Register: %v", err)
	}

	// 未到点：不产生请求、不经准入。
	if runs := sch.Tick(context.Background(), clock.Now().Add(30*time.Minute)); len(runs) != 0 {
		t.Fatalf("未到点触发了 %d 个 Run", len(runs))
	}
	if gate.callCount() != 0 {
		t.Fatalf("未到点仍经准入 %d 次", gate.callCount())
	}

	// 到点：产生请求且经准入门（Origin=cron 只作留痕）。
	runs := sch.Tick(context.Background(), clock.Now().Add(time.Hour))
	if len(runs) != 1 {
		t.Fatalf("到点触发 Run 数 = %d, want 1", len(runs))
	}
	if gate.callCount() != 1 {
		t.Fatalf("cron 触发未经准入门")
	}
	if gate.calls[0].Origin != OriginCron {
		t.Errorf("准入请求 Origin = %q, want cron", gate.calls[0].Origin)
	}
	persisted := mustGetRun(t, store, runs[0].RunID)
	if persisted.Status != runmodel.StatusSucceeded {
		t.Errorf("cron Run 终态 = %s, want succeeded", persisted.Status)
	}
}

// cron 触发被 policy 拒绝时同样不申请会话：准入门对所有触发类型一致生效。
func TestCronTriggerRejectedAcquiresNoSession(t *testing.T) {
	gate := &fakeGate{
		decide: func(AdmissionRequest) (AdmissionDecision, error) {
			return AdmissionDecision{Admitted: false, Reason: "夜间禁行"}, nil
		},
	}
	broker := newFakeBroker()
	mgr, _ := newTestRunManager(t, gate, broker, &fakeRunner{})
	clock := newFakeClock()
	sch := NewScheduler(mgr, WithSchedClock(clock.Now))

	if err := sch.Register(Trigger{
		ID: "t", Kind: TriggerCron, Interval: time.Minute,
		Request: ExecRequest{SkillRef: "skill://x"},
	}); err != nil {
		t.Fatal(err)
	}
	runs := sch.Tick(context.Background(), clock.Now().Add(time.Minute))
	if len(runs) != 1 || runs[0].Status != runmodel.StatusRejected {
		t.Fatalf("runs = %v", runs)
	}
	if broker.acquireCount() != 0 {
		t.Errorf("被拒 cron Run 仍申请会话 %d 次", broker.acquireCount())
	}
}

// Scenario《事件触发串联上游输出》：上游 Run 达成 Succeeded 后，据其输出
// 产生下游执行请求。
func TestEventTriggerChainsUpstreamOutputs(t *testing.T) {
	gate := &fakeGate{}
	broker := newFakeBroker()
	runner := &fakeRunner{
		script: func(_ int, req ReplayRequest) (*ReplayResult, error) {
			if req.SkillRef == "skill://upstream" {
				return &ReplayResult{
					Succeeded: true,
					Outputs:   map[string]any{"order_id": "ord_42"},
				}, nil
			}
			return &ReplayResult{Succeeded: true}, nil
		},
	}
	mgr, store := newTestRunManager(t, gate, broker, runner)
	sch := NewScheduler(mgr)

	if err := sch.Register(Trigger{
		ID:               "on-order",
		Kind:             TriggerEvent,
		UpstreamSkillRef: "skill://upstream",
		Request:          ExecRequest{SkillRef: "skill://downstream"},
	}); err != nil {
		t.Fatalf("Register: %v", err)
	}

	// 上游 Run 成功 → 监听器同步串联下游。
	up, err := mgr.Submit(context.Background(), ExecRequest{SkillRef: "skill://upstream"})
	if err != nil {
		t.Fatalf("Submit upstream: %v", err)
	}
	if up.Status != runmodel.StatusSucceeded {
		t.Fatalf("上游终态 = %s", up.Status)
	}

	downs, err := store.ListRuns(context.Background(), runmodel.RunFilter{SkillRef: "skill://downstream"})
	if err != nil {
		t.Fatal(err)
	}
	if len(downs) != 1 {
		t.Fatalf("下游 Run 数 = %d, want 1", len(downs))
	}
	if got := downs[0].Inputs["order_id"]; got != "ord_42" {
		t.Errorf("下游 inputs 未携带上游输出, got %v", got)
	}
	if downs[0].Status != runmodel.StatusSucceeded {
		t.Errorf("下游终态 = %s", downs[0].Status)
	}
	// 下游同样经准入门（两次准入：上游 + 下游）。
	if gate.callCount() != 2 {
		t.Errorf("准入次数 = %d, want 2", gate.callCount())
	}
	if gate.calls[1].Origin != OriginEvent {
		t.Errorf("下游 Origin = %q, want event", gate.calls[1].Origin)
	}
}

// 上游失败不触发事件串联：只有 Succeeded 才据输出产生下游请求。
func TestEventTriggerIgnoresFailedUpstream(t *testing.T) {
	runner := &fakeRunner{
		script: func(int, ReplayRequest) (*ReplayResult, error) {
			return &ReplayResult{Succeeded: false, FailReason: "断言失败"}, nil
		},
	}
	mgr, store := newTestRunManager(t, &fakeGate{}, newFakeBroker(), runner)
	sch := NewScheduler(mgr)
	if err := sch.Register(Trigger{
		ID: "on-x", Kind: TriggerEvent, UpstreamSkillRef: "skill://up",
		Request: ExecRequest{SkillRef: "skill://down"},
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := mgr.Submit(context.Background(), ExecRequest{SkillRef: "skill://up"}); err != nil {
		t.Fatal(err)
	}
	downs, err := store.ListRuns(context.Background(), runmodel.RunFilter{SkillRef: "skill://down"})
	if err != nil {
		t.Fatal(err)
	}
	if len(downs) != 0 {
		t.Errorf("失败上游仍触发了 %d 个下游 Run", len(downs))
	}
}

// Scenario《触发可停用》：停用后到点不再产生执行请求；触发定义可枚举；
// 手动触发停用项返回结构化错误。
func TestDisabledTriggerDoesNotFire(t *testing.T) {
	gate := &fakeGate{}
	mgr, _ := newTestRunManager(t, gate, newFakeBroker(), &fakeRunner{})
	clock := newFakeClock()
	sch := NewScheduler(mgr, WithSchedClock(clock.Now))

	if err := sch.Register(Trigger{
		ID: "nightly", Kind: TriggerCron, Interval: time.Minute,
		Request: ExecRequest{SkillRef: "skill://x"},
	}); err != nil {
		t.Fatal(err)
	}
	if err := sch.SetEnabled("nightly", false); err != nil {
		t.Fatal(err)
	}

	if runs := sch.Tick(context.Background(), clock.Now().Add(2*time.Minute)); len(runs) != 0 {
		t.Errorf("停用触发到点仍产生 %d 个 Run", len(runs))
	}
	if gate.callCount() != 0 {
		t.Errorf("停用触发仍经准入 %d 次", gate.callCount())
	}

	infos := sch.List()
	if len(infos) != 1 || infos[0].ID != "nightly" || infos[0].Enabled {
		t.Errorf("触发枚举不符: %+v", infos)
	}

	if _, err := sch.Fire(context.Background(), "nightly"); !errors.Is(err, ErrTriggerDisabled) {
		t.Errorf("手动触发停用项 err = %v, want ErrTriggerDisabled", err)
	}

	// 重新启用：从当下重排周期，到点恢复触发。
	if err := sch.SetEnabled("nightly", true); err != nil {
		t.Fatal(err)
	}
	clock.Advance(2 * time.Minute)
	if runs := sch.Tick(context.Background(), clock.Now().Add(time.Minute)); len(runs) != 1 {
		t.Errorf("重新启用后到点触发 Run 数 = %d, want 1", len(runs))
	}
}

// Webhook 触发：载荷并入请求模板 inputs，同样经准入门。
func TestWebhookTriggerMergesPayload(t *testing.T) {
	gate := &fakeGate{}
	mgr, store := newTestRunManager(t, gate, newFakeBroker(), &fakeRunner{})
	sch := NewScheduler(mgr)

	if err := sch.Register(Trigger{
		ID: "hook", Kind: TriggerWebhook,
		Request: ExecRequest{SkillRef: "skill://x", Inputs: map[string]any{"mode": "fast"}},
	}); err != nil {
		t.Fatal(err)
	}
	run, err := sch.HandleWebhook(context.Background(), "hook", map[string]any{"item": "sku-1"})
	if err != nil {
		t.Fatalf("HandleWebhook: %v", err)
	}
	persisted := mustGetRun(t, store, run.RunID)
	if persisted.Inputs["item"] != "sku-1" || persisted.Inputs["mode"] != "fast" {
		t.Errorf("webhook 载荷未并入 inputs: %v", persisted.Inputs)
	}
	if gate.calls[0].Origin != OriginWebhook {
		t.Errorf("Origin = %q, want webhook", gate.calls[0].Origin)
	}
}
