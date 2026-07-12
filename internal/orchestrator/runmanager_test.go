// runmanager_test.go 覆盖 spec orchestrator「Run Manager 生命周期编排」三个
// scenario（tasks 2.1）：准入到执行、准入拒绝不申请会话、编排层零 LLM。
// 静态面（不 import cognition/LLM SDK）由 boundary_test.go 的包级扫描一并
// 守护——本文件补运行时面：回放 Run 的 token_cost 恒为 0。
package orchestrator

import (
	"context"
	"errors"
	"testing"

	"github.com/WW-AI-Lab/Agent-RPA/internal/runmodel"
)

// Scenario《回放请求走完准入到执行》：Queued→Admitted→Running→Succeeded 全程
// 经 run-model 状态机并持久化，会话按 identity/tier 申请、结束释放。
func TestSubmitAdmittedFlowReachesSucceeded(t *testing.T) {
	gate := &fakeGate{}
	broker := newFakeBroker()
	runner := &fakeRunner{
		script: func(_ int, req ReplayRequest) (*ReplayResult, error) {
			// 关键步进度点回调：编排层应把检查点持久化（SC5）。
			req.OnProgress(runmodel.Checkpoint{NodeID: "n2", Progress: "2/4"})
			return &ReplayResult{
				Succeeded: true,
				Outputs:   map[string]any{"price": "12.9"},
			}, nil
		},
	}
	mgr, store := newTestRunManager(t, gate, broker, runner)

	run, err := mgr.Submit(context.Background(), ExecRequest{
		SkillRef: "skill://shop/price",
		Inputs:   map[string]any{"query": "键盘"},
		Tier:     "T1",
		Identity: runmodel.Identity{Profile: "p1", Seed: "s1"},
		Domain:   "shop.example",
		Origin:   OriginManual,
	})
	if err != nil {
		t.Fatalf("Submit: %v", err)
	}
	if run.Status != runmodel.StatusSucceeded {
		t.Fatalf("status = %s, want succeeded", run.Status)
	}

	persisted := mustGetRun(t, store, run.RunID)
	wantPath := "queued>admitted>running>succeeded"
	if got := transitionPath(persisted); got != wantPath {
		t.Errorf("迁移史 = %s, want %s", got, wantPath)
	}
	if persisted.Checkpoint == nil || persisted.Checkpoint.NodeID != "n2" {
		t.Errorf("进度检查点未持久化: %+v", persisted.Checkpoint)
	}

	if broker.acquireCount() != 1 {
		t.Fatalf("会话申请次数 = %d, want 1", broker.acquireCount())
	}
	acq := broker.acquires[0]
	if acq.Identity != (runmodel.Identity{Profile: "p1", Seed: "s1"}) || acq.Tier != "T1" {
		t.Errorf("会话申请未传 identity/tier: %+v", acq)
	}
	if runner.callCount() != 1 {
		t.Errorf("回放调用次数 = %d, want 1", runner.callCount())
	}
	if broker.activeSessions() != 0 {
		t.Errorf("终态后仍占用会话 = %d, want 0", broker.activeSessions())
	}
}

// Scenario《准入拒绝不申请会话》：Rejected 是终态，MUST NOT 申请会话或发起回放。
func TestRejectedRunNeverAcquiresSession(t *testing.T) {
	gate := &fakeGate{
		decide: func(AdmissionRequest) (AdmissionDecision, error) {
			return AdmissionDecision{Admitted: false, Reason: "超出站点预算"}, nil
		},
	}
	broker := newFakeBroker()
	runner := &fakeRunner{}
	mgr, store := newTestRunManager(t, gate, broker, runner)

	run, err := mgr.Submit(context.Background(), ExecRequest{SkillRef: "skill://x"})
	if err != nil {
		t.Fatalf("Submit: %v", err)
	}
	if run.Status != runmodel.StatusRejected {
		t.Fatalf("status = %s, want rejected", run.Status)
	}
	if broker.acquireCount() != 0 {
		t.Errorf("拒绝后仍申请会话 %d 次", broker.acquireCount())
	}
	if runner.callCount() != 0 {
		t.Errorf("拒绝后仍发起回放 %d 次", runner.callCount())
	}

	persisted := mustGetRun(t, store, run.RunID)
	if got := transitionPath(persisted); got != "queued>rejected" {
		t.Errorf("迁移史 = %s, want queued>rejected", got)
	}
	if persisted.Transitions[len(persisted.Transitions)-1].Reason != "超出站点预算" {
		t.Errorf("拒绝原因未入审计: %+v", persisted.Transitions)
	}
}

// 准入门自身失败时按拒绝处理：无旁路（SC8），同样不申请会话。
func TestAdmissionErrorTreatedAsRejected(t *testing.T) {
	gate := &fakeGate{
		decide: func(AdmissionRequest) (AdmissionDecision, error) {
			return AdmissionDecision{}, errors.New("policy 不可用")
		},
	}
	broker := newFakeBroker()
	mgr, _ := newTestRunManager(t, gate, broker, &fakeRunner{})

	run, err := mgr.Submit(context.Background(), ExecRequest{SkillRef: "skill://x"})
	if err != nil {
		t.Fatalf("Submit: %v", err)
	}
	if run.Status != runmodel.StatusRejected {
		t.Fatalf("status = %s, want rejected", run.Status)
	}
	if broker.acquireCount() != 0 {
		t.Errorf("准入失败后仍申请会话 %d 次", broker.acquireCount())
	}
}

// Scenario《编排层零 LLM 调用》运行时面：纯确定性回放的 Run 记录 token_cost
// 恒为 0（I-4）。静态面（包内非测试源文件不 import cognition/LLM SDK）由
// boundary_test.go 对全包扫描守护，Run Manager/Scheduler/Work Queue 新文件
// 自动纳入。
func TestReplayOrchestrationZeroTokenCost(t *testing.T) {
	mgr, store := newTestRunManager(t, &fakeGate{}, newFakeBroker(), &fakeRunner{})

	run, err := mgr.Submit(context.Background(), ExecRequest{
		Mode:     runmodel.ModeReplay,
		SkillRef: "skill://pure/replay",
	})
	if err != nil {
		t.Fatalf("Submit: %v", err)
	}
	if run.Status != runmodel.StatusSucceeded {
		t.Fatalf("status = %s, want succeeded", run.Status)
	}
	persisted := mustGetRun(t, store, run.RunID)
	if persisted.TokenCost != 0 {
		t.Errorf("回放 Run token_cost = %d, want 0（I-4）", persisted.TokenCost)
	}
}

// 会话申请失败走 Failed 收尾（状态机合法路径），不留非终态。
func TestSessionAcquireFailureFinalizesFailed(t *testing.T) {
	broker := newFakeBroker()
	broker.err = errors.New("池并发耗尽")
	runner := &fakeRunner{}
	mgr, store := newTestRunManager(t, &fakeGate{}, broker, runner)

	run, err := mgr.Submit(context.Background(), ExecRequest{SkillRef: "skill://x"})
	if err != nil {
		t.Fatalf("Submit: %v", err)
	}
	if run.Status != runmodel.StatusFailed {
		t.Fatalf("status = %s, want failed", run.Status)
	}
	if runner.callCount() != 0 {
		t.Errorf("无会话仍发起回放 %d 次", runner.callCount())
	}
	left, err := store.ListRecoverable(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(left) != 0 {
		t.Errorf("留下 %d 个非终态 Run", len(left))
	}
}
