// explore_test.go 覆盖 explore spec《探索 Run 会话模型》三个 scenario 与
// MarkStep / 并发隔离 / 组件挂载。
package orchestrator

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"

	browsernode "github.com/WW-AI-Lab/Agent-RPA/api/proto"
	"github.com/WW-AI-Lab/Agent-RPA/internal/recorder"
)

// Scenario《创建探索 Run 并绑定会话与录制》：返回 run_id 与就绪会话引用，
// 录制上下文已激活且元数据完整。
func TestCreateRunBindsSessionAndRecording(t *testing.T) {
	node := newFakeNode()
	svc, store := newTestService(t, node, &stubCrystallizer{})

	res, err := svc.CreateRun(context.Background(), CreateRunRequest{
		Intent:          "登录并导出账单",
		Site:            "example.com",
		Profile:         "mac-m4-chrome-stable",
		Seed:            "identity-A",
		Tier:            browsernode.Tier_TIER_T2,
		ExploredByModel: "fable-5",
	})
	if err != nil {
		t.Fatalf("CreateRun: %v", err)
	}
	if res.RunID == "" {
		t.Fatal("run_id 为空")
	}
	if res.SessionID != "sess-1" {
		t.Fatalf("会话引用 = %q, want sess-1", res.SessionID)
	}

	// 隐身会话经 LaunchSession 绑定，identity/tier 原样传递。
	if len(node.launchReqs) != 1 {
		t.Fatalf("LaunchSession 调用次数 = %d, want 1", len(node.launchReqs))
	}
	launch := node.launchReqs[0]
	if launch.GetIdentity().GetProfile() != "mac-m4-chrome-stable" || launch.GetIdentity().GetSeed() != "identity-A" {
		t.Errorf("identity 未原样传递: %+v", launch.GetIdentity())
	}
	if launch.GetTier() != browsernode.Tier_TIER_T2 {
		t.Errorf("tier = %v, want TIER_T2", launch.GetTier())
	}

	// 录制上下文已激活：Store 可查且元数据完整，StartedAt 为 RFC3339。
	trace, ok := store.Get(res.RunID)
	if !ok {
		t.Fatal("录制上下文未激活（store 查不到 trace）")
	}
	meta := trace.Meta()
	if meta.RunID != res.RunID || meta.Site != "example.com" || meta.Intent != "登录并导出账单" || meta.ExploredByModel != "fable-5" {
		t.Errorf("TraceMeta 不完整: %+v", meta)
	}
	if _, err := time.Parse(time.RFC3339, meta.StartedAt); err != nil {
		t.Errorf("StartedAt %q 不是 RFC3339: %v", meta.StartedAt, err)
	}
	if trace.Closed() {
		t.Error("新建 Run 的录制上下文不应已关闭")
	}
	if st, ok := svc.State(res.RunID); !ok || st != RunActive {
		t.Errorf("run 状态 = %v(%v), want active", st, ok)
	}
}

// Scenario《Agent 声明目标达成后移交结晶》：关闭录制→移交完整轨迹→返回
// 结晶引用，并释放浏览器会话。
func TestCompleteHandsOffToCrystallizerAndReleasesSession(t *testing.T) {
	node := newFakeNode()
	cryst := &stubCrystallizer{outcome: &CrystallizeOutcome{SkillRef: "skill://example/search", Version: "0.1.0"}}
	svc, store := newTestService(t, node, cryst)
	runID := mustCreateRun(t, svc)

	if _, err := svc.Observe(context.Background(), runID); err != nil {
		t.Fatalf("Observe: %v", err)
	}
	if _, err := svc.Act(context.Background(), runID, ActRequest{
		Action: recorder.ActionClick, Intent: "点击搜索按钮", TargetRef: 1,
	}); err != nil {
		t.Fatalf("Act: %v", err)
	}

	outcome, err := svc.Complete(context.Background(), runID)
	if err != nil {
		t.Fatalf("Complete: %v", err)
	}
	if outcome.SkillRef != "skill://example/search" || outcome.Version != "0.1.0" {
		t.Errorf("结晶引用未透传: %+v", outcome)
	}

	// 完整轨迹（meta+entries）移交 Crystallizer。
	if cryst.called != 1 {
		t.Fatalf("Crystallize 调用次数 = %d, want 1", cryst.called)
	}
	if cryst.meta.RunID != runID {
		t.Errorf("移交的 meta.RunID = %q, want %q", cryst.meta.RunID, runID)
	}
	if len(cryst.entries) != 1 || cryst.entries[0].Action != recorder.ActionClick {
		t.Errorf("移交的轨迹条目不完整: %+v", cryst.entries)
	}

	trace, _ := store.Get(runID)
	if !trace.Closed() {
		t.Error("Complete 后录制上下文应已关闭")
	}
	if len(node.closeReqs) != 1 || node.closeReqs[0].GetSession().GetId() != "sess-1" {
		t.Errorf("CloseSession 未正确调用: %+v", node.closeReqs)
	}
	if st, _ := svc.State(runID); st != RunCompleted {
		t.Errorf("run 状态 = %v, want completed", st)
	}
}

// Scenario《Agent 声明目标达成后移交结晶》失败分支：结晶失败原因原样返回，
// 会话仍被释放，状态可查询为 crystallize_failed。
func TestCompleteCrystallizeFailureStillReleasesSession(t *testing.T) {
	node := newFakeNode()
	wantErr := errors.New("crystallizer: 去噪后无有效步骤")
	svc, store := newTestService(t, node, &stubCrystallizer{err: wantErr})
	runID := mustCreateRun(t, svc)

	_, err := svc.Complete(context.Background(), runID)
	if !errors.Is(err, wantErr) {
		t.Fatalf("结晶失败原因未原样透传: %v", err)
	}
	if len(node.closeReqs) != 1 {
		t.Errorf("结晶失败后 CloseSession 调用次数 = %d, want 1", len(node.closeReqs))
	}
	if st, _ := svc.State(runID); st != RunCrystallizeFailed {
		t.Errorf("run 状态 = %v, want crystallize_failed", st)
	}
	// 轨迹保留可审计。
	if _, ok := store.Get(runID); !ok {
		t.Error("结晶失败后轨迹应保留")
	}
}

// 结晶器未装配（nil 接缝）时 Complete 返回结构化错误且仍释放会话。
func TestCompleteWithoutCrystallizerReturnsStructuredError(t *testing.T) {
	node := newFakeNode()
	svc, _ := newTestService(t, node, nil)
	runID := mustCreateRun(t, svc)

	_, err := svc.Complete(context.Background(), runID)
	if !errors.Is(err, ErrCrystallizerNotConfigured) {
		t.Fatalf("err = %v, want ErrCrystallizerNotConfigured", err)
	}
	if len(node.closeReqs) != 1 {
		t.Errorf("CloseSession 调用次数 = %d, want 1", len(node.closeReqs))
	}
}

// Scenario《Agent 放弃探索 Run》：不结晶、保留轨迹供审计、释放会话。
func TestAbandonSkipsCrystallizeKeepsTraceReleasesSession(t *testing.T) {
	node := newFakeNode()
	cryst := &stubCrystallizer{outcome: &CrystallizeOutcome{SkillRef: "unused"}}
	svc, store := newTestService(t, node, cryst)
	runID := mustCreateRun(t, svc)

	if _, err := svc.Observe(context.Background(), runID); err != nil {
		t.Fatalf("Observe: %v", err)
	}
	if _, err := svc.Act(context.Background(), runID, ActRequest{
		Action: recorder.ActionClick, Intent: "误点了广告", TargetRef: 1,
	}); err != nil {
		t.Fatalf("Act: %v", err)
	}

	if err := svc.Abandon(context.Background(), runID); err != nil {
		t.Fatalf("Abandon: %v", err)
	}

	if cryst.called != 0 {
		t.Errorf("放弃不应触发结晶，Crystallize 调用次数 = %d", cryst.called)
	}
	trace, ok := store.Get(runID)
	if !ok {
		t.Fatal("放弃后轨迹应保留在 Store 供审计")
	}
	if entries := trace.Entries(); len(entries) != 1 {
		t.Errorf("保留的轨迹条目数 = %d, want 1", len(entries))
	}
	if !trace.Closed() {
		t.Error("放弃后录制上下文应已关闭")
	}
	if len(node.closeReqs) != 1 {
		t.Errorf("CloseSession 调用次数 = %d, want 1", len(node.closeReqs))
	}
	if st, _ := svc.State(runID); st != RunAbandoned {
		t.Errorf("run 状态 = %v, want abandoned", st)
	}
	// 放弃后原语不再可用。
	if _, err := svc.Act(context.Background(), runID, ActRequest{Action: recorder.ActionClick, TargetRef: 1}); err == nil {
		t.Error("放弃后的 act 应被拒绝")
	}
}

// MarkStep 把 Agent 的步级判定写进轨迹（思考在 Agent 侧，底座只承接标记）。
func TestMarkStepWritesVerdict(t *testing.T) {
	node := newFakeNode()
	svc, store := newTestService(t, node, &stubCrystallizer{})
	runID := mustCreateRun(t, svc)
	if _, err := svc.Observe(context.Background(), runID); err != nil {
		t.Fatalf("Observe: %v", err)
	}

	res, err := svc.Act(context.Background(), runID, ActRequest{
		Action: recorder.ActionClick, Intent: "点开无关菜单", TargetRef: 1,
	})
	if err != nil {
		t.Fatalf("Act: %v", err)
	}
	if err := svc.MarkStep(runID, res.StepID, recorder.VerdictDeadEnd); err != nil {
		t.Fatalf("MarkStep: %v", err)
	}

	trace, _ := store.Get(runID)
	entries := trace.Entries()
	if entries[0].Verdict != recorder.VerdictDeadEnd {
		t.Errorf("verdict = %q, want dead_end", entries[0].Verdict)
	}
	if err := svc.MarkStep(runID, "no-such-step", recorder.VerdictOK); err == nil {
		t.Error("标记不存在的步应报错")
	}
}

// 多 Run 并发：每 Run 独立录制上下文与会话，互不串扰（-race 守护）。
func TestConcurrentRunsAreIsolated(t *testing.T) {
	node := newFakeNode()
	svc, store := newTestService(t, node, &stubCrystallizer{})

	const n = 4
	runIDs := make([]string, n)
	for i := range runIDs {
		runIDs[i] = mustCreateRun(t, svc)
	}

	var wg sync.WaitGroup
	for i, runID := range runIDs {
		wg.Add(1)
		go func(i int, runID string) {
			defer wg.Done()
			if _, err := svc.Observe(context.Background(), runID); err != nil {
				t.Errorf("run %s Observe: %v", runID, err)
				return
			}
			if _, err := svc.Act(context.Background(), runID, ActRequest{
				StepID: fmt.Sprintf("%s-click", runID),
				Action: recorder.ActionClick, Intent: "点击搜索", TargetRef: 1,
			}); err != nil {
				t.Errorf("run %s Act: %v", runID, err)
			}
		}(i, runID)
	}
	wg.Wait()

	for _, runID := range runIDs {
		trace, ok := store.Get(runID)
		if !ok {
			t.Fatalf("run %s 轨迹缺失", runID)
		}
		entries := trace.Entries()
		if len(entries) != 1 || entries[0].StepID != runID+"-click" {
			t.Errorf("run %s 轨迹被串扰: %+v", runID, entries)
		}
	}
}

// component.go 扩展：零参 New 兼容，WithExplore 挂载后可经 Explore() 取回，
// daemon.Component 语义不变。
func TestComponentCarriesOptionalExploreService(t *testing.T) {
	plain := New()
	if plain.Explore() != nil {
		t.Error("零参 New 不应携带探索服务")
	}
	if plain.Name() != "orchestrator" {
		t.Errorf("Name = %q", plain.Name())
	}
	if err := plain.Start(context.Background()); err != nil {
		t.Errorf("Start: %v", err)
	}
	if err := plain.Stop(context.Background()); err != nil {
		t.Errorf("Stop: %v", err)
	}

	es := NewExploreService(NoTransportDialer, recorder.NewStore(), nil)
	svc := New(WithExplore(es))
	if svc.Explore() != es {
		t.Error("WithExplore 挂载的服务未能取回")
	}
}

// 传输接缝缺席（NoTransportDialer）时 CreateRun 返回结构化 ErrNoTransport。
func TestCreateRunWithoutTransportReturnsErrNoTransport(t *testing.T) {
	svc := NewExploreService(NoTransportDialer, recorder.NewStore(), nil)
	_, err := svc.CreateRun(context.Background(), CreateRunRequest{Intent: "x", Site: "example.com"})
	if !errors.Is(err, ErrNoTransport) {
		t.Fatalf("err = %v, want ErrNoTransport", err)
	}
}
