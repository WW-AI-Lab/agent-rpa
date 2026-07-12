// governance_sc5_sc8_test.go 验证 orchestration-governance 的 SC8 与 SC5
// （change 任务 8.5/8.6）：
//   - 8.5 SC8：真实 policy.Engine + 真实 runmodel Store + fake broker/replay。
//     准入 Rejected 不申请会话；未授权高风险动作导向审批点（准入放行 +
//     执行层 EscalationSignal 暂停，对齐 cmd/praxisd/governance.go 的
//     policyGate 语义）；approve 恢复续跑 / reject 终止并恰好释放一次会话。
//   - 8.6 SC5：模拟崩溃 = 在 Store 中直接构造崩溃前状态，再用全新
//     RunManager.Recover——从检查点续跑不重复已完成步、不可恢复安全收尾、
//     会话计数无泄漏、Work Queue 业务键幂等防重复副作用。
//
// fake 端口（govGate/govBroker/govRunner）定义在 governance_i4_gate_test.go
// （同包共享）；本文件同样不 import cognition（守 I-4/I-6 的"无认知"语义）。
package invariants

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/WW-AI-Lab/Agent-RPA/internal/orchestrator"
	"github.com/WW-AI-Lab/Agent-RPA/internal/policy"
	"github.com/WW-AI-Lab/Agent-RPA/internal/runmodel"
)

// govNewPolicyEngine 在内存库上建真实 policy.Engine（8.5 要求真实准入门）。
// view=nil 时并发判定按 0 活跃——显式 MaxConcurrency=0 即封禁该域，这是
// 经 invPolicyGate（只透传 Domain）可触达的确定性拒绝路径。
func govNewPolicyEngine(t *testing.T, policies ...*policy.SitePolicy) *policy.Engine {
	t.Helper()
	store, err := policy.OpenSQLite(":memory:")
	if err != nil {
		t.Fatalf("打开内存 policy 库: %v", err)
	}
	t.Cleanup(func() { store.Close() })
	ctx := context.Background()
	for _, p := range policies {
		if err := store.Upsert(ctx, p); err != nil {
			t.Fatalf("Upsert(%s): %v", p.Domain, err)
		}
	}
	return policy.NewEngine(store, nil)
}

// govUnapprovedHighRiskPolicy 是"其余护栏全过、唯独未授权高风险"的站点
// 策略：8.5 的审批回环用例共用（RatePerSec=0 不限速，避免用例间速率耦合）。
func govUnapprovedHighRiskPolicy(domain string) *policy.SitePolicy {
	return &policy.SitePolicy{
		Domain:         domain,
		RatePerSec:     0,
		MaxConcurrency: 2,
		AllowHighRisk:  false,
		BudgetTokens:   10_000,
	}
}

// ---- 任务 8.5：SC8 准入门与审批回环 ----

// TestSC8RejectedRunNeverAcquiresSession：准入 Rejected 不申请会话。
// 禁行区/预算超限的结构化拒绝直接对 Engine.Admit 断言（invPolicyGate 同构
// 适配器只透传 Domain，TargetURL/预算映射归回放适配层）；Run Manager 侧经
// 封禁域（MaxConcurrency=0 → CONCURRENCY_EXCEEDED）验证拒绝路径不触发任何
// Acquire 与回放（spec orchestrator「准入拒绝不申请会话」）。
func TestSC8RejectedRunNeverAcquiresSession(t *testing.T) {
	ctx := context.Background()
	engine := govNewPolicyEngine(t,
		&policy.SitePolicy{
			Domain: "bank.example", RatePerSec: 0, MaxConcurrency: 1,
			ForbiddenZones: []string{"/transfer"}, BudgetTokens: 10_000,
		},
		&policy.SitePolicy{
			Domain: "blocked.example", RatePerSec: 0, MaxConcurrency: 0,
			BudgetTokens: 10_000,
		},
	)

	// 禁行区：命中即拒，附结构化原因。
	if d := engine.Admit(ctx, policy.AdmissionRequest{
		Domain: "bank.example", TargetURL: "https://bank.example/transfer/submit",
	}); d.Admitted || d.NeedsApproval || d.Reason != policy.ReasonForbiddenZone {
		t.Errorf("禁行区判定 = %+v, want Rejected(%s)", d, policy.ReasonForbiddenZone)
	}
	// 预算超限：声明预算超站点上限即拒。
	if d := engine.Admit(ctx, policy.AdmissionRequest{
		Domain: "bank.example", BudgetTokens: 999_999,
	}); d.Admitted || d.NeedsApproval || d.Reason != policy.ReasonBudgetExceeded {
		t.Errorf("预算判定 = %+v, want Rejected(%s)", d, policy.ReasonBudgetExceeded)
	}

	store := govNewRunModelStore(t)
	broker := &govBroker{}
	runner := &govRunner{}
	rm := orchestrator.NewRunManager(store, &invPolicyGate{engine: engine}, broker, runner)
	run, err := rm.Submit(ctx, orchestrator.ExecRequest{
		Mode: runmodel.ModeReplay, SkillRef: "skill.blocked@1",
		Domain: "blocked.example", Origin: orchestrator.OriginManual,
	})
	if err != nil {
		t.Fatalf("Submit: %v", err)
	}
	if run.Status != runmodel.StatusRejected {
		t.Fatalf("Run 终态 = %s, want rejected", run.Status)
	}
	if n := len(run.Transitions); n == 0 || run.Transitions[n-1].Reason != policy.ReasonConcurrencyExceeded {
		t.Errorf("拒绝原因应为结构化 %s, got %+v", policy.ReasonConcurrencyExceeded, run.Transitions)
	}
	if got := len(broker.acquireReqs()); got != 0 {
		t.Errorf("Rejected 路径 Acquire 调用数 = %d, want 0", got)
	}
	if got := len(runner.replayCalls()); got != 0 {
		t.Errorf("Rejected 路径回放调用数 = %d, want 0", got)
	}
}

// TestSC8HighRiskApprovalLoopApproveResumes：未授权高风险动作导向审批点
// 而非拒绝；approve 后 Run 经状态机迁回 Running 续跑至 Succeeded，
// ESCALATION 处置回写为 resumed（spec policy「高风险动作许可与审批引导」、
// spec orchestrator「审批通过恢复运行」）。
func TestSC8HighRiskApprovalLoopApproveResumes(t *testing.T) {
	ctx := context.Background()
	engine := govNewPolicyEngine(t, govUnapprovedHighRiskPolicy("shop.example"))

	// 引擎层：未授权高风险 → NeedsApproval（既非放行也非拒绝）。
	if d := engine.Admit(ctx, policy.AdmissionRequest{
		Domain: "shop.example", HighRiskAction: true,
	}); !d.NeedsApproval || d.Admitted || d.Reason != policy.ReasonHighRiskNeedsApproval {
		t.Errorf("高风险判定 = %+v, want NeedsApproval(%s)", d, policy.ReasonHighRiskNeedsApproval)
	}

	// 执行层：回放适配依（测试注入的）审批需求在高风险步暂停，approve 后续跑成功。
	store := govNewRunModelStore(t)
	broker := &govBroker{}
	runner := &govRunner{script: func(call int, _ orchestrator.ReplayRequest) (*orchestrator.ReplayResult, error) {
		if call == 1 {
			return &orchestrator.ReplayResult{Escalation: &orchestrator.EscalationSignal{
				Kind:   runmodel.EscalationNeedsApproval,
				Reason: runmodel.ReasonHighRiskPending,
			}}, nil
		}
		return &orchestrator.ReplayResult{Succeeded: true}, nil
	}}
	rm := orchestrator.NewRunManager(store, &invPolicyGate{engine: engine}, broker, runner)

	run, err := rm.Submit(ctx, orchestrator.ExecRequest{
		Mode: runmodel.ModeReplay, SkillRef: "skill.checkout@1",
		Domain: "shop.example", HighRisk: true, Origin: orchestrator.OriginManual,
	})
	if err != nil {
		t.Fatalf("Submit: %v", err)
	}
	if run.Status != runmodel.StatusNeedsHuman {
		t.Fatalf("Run 状态 = %s, want needs_human（导向审批点）", run.Status)
	}
	pending, err := store.ListEscalations(ctx, runmodel.EscalationFilter{
		RunID: run.RunID, Disposition: runmodel.DispositionPending,
	})
	if err != nil {
		t.Fatalf("ListEscalations: %v", err)
	}
	if len(pending) != 1 || pending[0].Kind != runmodel.EscalationNeedsApproval {
		t.Fatalf("pending ESCALATION = %+v, want 1 条 needs_approval", pending)
	}

	resumed, err := rm.Approve(ctx, run.RunID)
	if err != nil {
		t.Fatalf("Approve: %v", err)
	}
	if resumed.Status != runmodel.StatusSucceeded {
		t.Errorf("approve 后终态 = %s, want succeeded", resumed.Status)
	}
	// approve 是"迁回 Running 续跑"而非重新提交：状态史必须含该合法迁移边。
	foundResume := false
	for _, tr := range resumed.Transitions {
		if tr.From == runmodel.StatusNeedsHuman && tr.To == runmodel.StatusRunning {
			foundResume = true
		}
	}
	if !foundResume {
		t.Errorf("状态史缺少 needs_human→running 迁移: %+v", resumed.Transitions)
	}
	escs, err := store.ListEscalations(ctx, runmodel.EscalationFilter{RunID: run.RunID})
	if err != nil {
		t.Fatalf("ListEscalations: %v", err)
	}
	if len(escs) != 1 || escs[0].Disposition != runmodel.DispositionResumed {
		t.Errorf("处置结果 = %+v, want resumed", escs)
	}
	if len(escs) == 1 && escs[0].DisposedAt == nil {
		t.Error("处置时刻应被回写（审计闭环）")
	}
}

// TestSC8RejectTerminatesAndReleasesLease：审批 reject 终止 Run（Failed）、
// ESCALATION 处置为 rejected，且暂停期保留的会话租约恰好被释放一次
// （配额回收，spec orchestrator「审批拒绝终止运行」）。
func TestSC8RejectTerminatesAndReleasesLease(t *testing.T) {
	ctx := context.Background()
	engine := govNewPolicyEngine(t, govUnapprovedHighRiskPolicy("shop.example"))
	store := govNewRunModelStore(t)
	broker := &govBroker{}
	runner := &govRunner{script: func(int, orchestrator.ReplayRequest) (*orchestrator.ReplayResult, error) {
		return &orchestrator.ReplayResult{Escalation: &orchestrator.EscalationSignal{
			Kind:   runmodel.EscalationNeedsApproval,
			Reason: runmodel.ReasonHighRiskPending,
		}}, nil
	}}
	rm := orchestrator.NewRunManager(store, &invPolicyGate{engine: engine}, broker, runner)

	run, err := rm.Submit(ctx, orchestrator.ExecRequest{
		Mode: runmodel.ModeReplay, SkillRef: "skill.checkout@1",
		Domain: "shop.example", HighRisk: true, Origin: orchestrator.OriginManual,
	})
	if err != nil {
		t.Fatalf("Submit: %v", err)
	}
	if run.Status != runmodel.StatusNeedsHuman {
		t.Fatalf("Run 状态 = %s, want needs_human", run.Status)
	}

	rejected, err := rm.Reject(ctx, run.RunID)
	if err != nil {
		t.Fatalf("Reject: %v", err)
	}
	if rejected.Status != runmodel.StatusFailed {
		t.Errorf("reject 后终态 = %s, want failed", rejected.Status)
	}
	escs, err := store.ListEscalations(ctx, runmodel.EscalationFilter{RunID: run.RunID})
	if err != nil {
		t.Fatalf("ListEscalations: %v", err)
	}
	if len(escs) != 1 || escs[0].Disposition != runmodel.DispositionRejected {
		t.Errorf("处置结果 = %+v, want rejected", escs)
	}
	if releases := broker.leaseReleases(); len(releases) != 1 || releases[0] != 1 {
		t.Errorf("租约释放次数 = %v, want 恰好一次", releases)
	}
	if got := len(runner.replayCalls()); got != 1 {
		t.Errorf("reject 后不应续跑, 回放调用数 = %d, want 1", got)
	}
}

// ---- 任务 8.6：SC5 崩溃恢复 ----

// govSeedCrashedRun 在 Store 中直接构造"崩溃前"的 Run 记录：状态史经真实
// 状态机推进（保证迁移合法），整体一次落库——模拟崩溃即"库里有记录、
// 进程内一切（租约/暂停登记）丢失"。只支持本组用例需要的 Running/Succeeded。
func govSeedCrashedRun(t *testing.T, store runmodel.Store, runID, skillRef string, status runmodel.Status, cp *runmodel.Checkpoint) {
	t.Helper()
	now := time.Now()
	run := &runmodel.Run{
		RunID:      runID,
		Mode:       runmodel.ModeReplay,
		SkillRef:   skillRef,
		Identity:   runmodel.Identity{Profile: "p1", Seed: "s1"},
		Status:     runmodel.StatusQueued,
		Checkpoint: cp,
		CreatedAt:  now,
		UpdatedAt:  now,
	}
	path := []runmodel.Status{runmodel.StatusAdmitted, runmodel.StatusRunning}
	if status == runmodel.StatusSucceeded {
		path = append(path, runmodel.StatusSucceeded)
	}
	for _, to := range path {
		if err := run.ApplyTransition(to, "崩溃前状态构造", now); err != nil {
			t.Fatalf("构造崩溃前状态 %s: %v", to, err)
		}
	}
	if run.Status != status {
		t.Fatalf("构造状态 = %s, want %s", run.Status, status)
	}
	if err := store.CreateRun(context.Background(), run); err != nil {
		t.Fatalf("CreateRun(%s): %v", runID, err)
	}
}

// TestSC5RecoverResumesFromCheckpoint：崩溃后重启，Running Run 从检查点
// 续跑——回放入口收到 Resume.NodeID（不从头跑，已完成副作用步不重复，
// design D5），Run 终态 Succeeded（spec orchestrator「从检查点续跑」）。
func TestSC5RecoverResumesFromCheckpoint(t *testing.T) {
	ctx := context.Background()
	store := govNewRunModelStore(t)
	govSeedCrashedRun(t, store, "run_resume", "skill.sync@1", runmodel.StatusRunning,
		&runmodel.Checkpoint{NodeID: "n7", Progress: "step-7-done", At: time.Now()})

	broker := &govBroker{}
	runner := &govRunner{}
	rm := orchestrator.NewRunManager(store, govGate{}, broker, runner)
	out, err := rm.Recover(ctx)
	if err != nil {
		t.Fatalf("Recover: %v", err)
	}
	if len(out.Resumed) != 1 || out.Resumed[0] != "run_resume" {
		t.Fatalf("Resumed = %v, want [run_resume]", out.Resumed)
	}
	calls := runner.replayCalls()
	if len(calls) != 1 {
		t.Fatalf("回放调用数 = %d, want 1", len(calls))
	}
	if calls[0].Resume == nil || calls[0].Resume.NodeID != "n7" {
		t.Errorf("续跑应携带检查点 n7（不从头跑）, got %+v", calls[0].Resume)
	}
	if run := govGetRun(t, store, "run_resume"); run.Status != runmodel.StatusSucceeded {
		t.Errorf("续跑终态 = %s, want succeeded", run.Status)
	}
}

// TestSC5UnrecoverableRunSafelyFinalized：会话不可重建的 Run 安全收尾为
// Failed 并记录不可恢复原因；ListRecoverable 复查为空——不留幽灵运行态
// （spec orchestrator「不可恢复 Run 安全收尾」）。
func TestSC5UnrecoverableRunSafelyFinalized(t *testing.T) {
	ctx := context.Background()
	store := govNewRunModelStore(t)
	govSeedCrashedRun(t, store, "run_dead", "skill.sync@1", runmodel.StatusRunning, nil)

	broker := &govBroker{errFor: func(orchestrator.AcquireRequest) error {
		return errors.New("原会话已随进程消失且驱动不可达")
	}}
	runner := &govRunner{}
	rm := orchestrator.NewRunManager(store, govGate{}, broker, runner)
	out, err := rm.Recover(ctx)
	if err != nil {
		t.Fatalf("Recover: %v", err)
	}
	if len(out.Finalized) != 1 || out.Finalized[0] != "run_dead" {
		t.Fatalf("Finalized = %v, want [run_dead]", out.Finalized)
	}

	run := govGetRun(t, store, "run_dead")
	if run.Status != runmodel.StatusFailed {
		t.Errorf("不可恢复 Run 终态 = %s, want failed", run.Status)
	}
	if n := len(run.Transitions); n == 0 || !strings.Contains(run.Transitions[n-1].Reason, "会话不可重建") {
		t.Errorf("收尾原因应含不可恢复描述, got %+v", run.Transitions)
	}
	if got := len(runner.replayCalls()); got != 0 {
		t.Errorf("不可恢复 Run 不应发起回放, 调用数 = %d, want 0", got)
	}
	left, err := store.ListRecoverable(ctx)
	if err != nil {
		t.Fatalf("ListRecoverable: %v", err)
	}
	if len(left) != 0 {
		t.Errorf("收尾后 ListRecoverable = %d 条, want 0（无幽灵运行态）", len(left))
	}
}

// TestSC5RecoveryNoSessionCountLeak：混合恢复场景（1 可续跑 + 1 不可恢复 +
// 1 终态不出现）后，成功发放的租约数与释放数相等且每个租约恰好释放一次
// ——按域并发计数无泄漏（SC5）。
func TestSC5RecoveryNoSessionCountLeak(t *testing.T) {
	ctx := context.Background()
	store := govNewRunModelStore(t)
	govSeedCrashedRun(t, store, "run_ok", "skill.mix@1", runmodel.StatusRunning,
		&runmodel.Checkpoint{NodeID: "n2", At: time.Now()})
	govSeedCrashedRun(t, store, "run_dead", "skill.mix@1", runmodel.StatusRunning, nil)
	govSeedCrashedRun(t, store, "run_done", "skill.mix@1", runmodel.StatusSucceeded, nil)

	broker := &govBroker{errFor: func(req orchestrator.AcquireRequest) error {
		if req.RunID == "run_dead" {
			return errors.New("会话重建失败（注入）")
		}
		return nil
	}}
	runner := &govRunner{}
	rm := orchestrator.NewRunManager(store, govGate{}, broker, runner)
	out, err := rm.Recover(ctx)
	if err != nil {
		t.Fatalf("Recover: %v", err)
	}
	if total := len(out.Resumed) + len(out.Finalized) + len(out.Paused); total != 2 {
		t.Errorf("恢复处置总数 = %d, want 2（终态 Run 不得出现）", total)
	}
	for _, req := range broker.acquireReqs() {
		if req.RunID == "run_done" {
			t.Error("终态 Run 不应出现在恢复的会话申请中")
		}
	}
	releases := broker.leaseReleases()
	if len(releases) != 1 {
		t.Errorf("成功租约数 = %d, want 1（仅 run_ok）", len(releases))
	}
	for i, n := range releases {
		// 成功 Acquire 次数 == Release 次数：既无泄漏也无重复释放。
		if n != 1 {
			t.Errorf("租约 %d 释放次数 = %d, want 1", i, n)
		}
	}
}

// TestSC5WorkQueueBusinessKeyIdempotent：同一业务键入队两次，第二次被
// 去重、回放只执行一次——崩溃后批量重提交不产生重复写副作用
// （spec orchestrator「业务键幂等去重」，design D5 幂等边界）。
func TestSC5WorkQueueBusinessKeyIdempotent(t *testing.T) {
	ctx := context.Background()
	store := govNewRunModelStore(t)
	runner := &govRunner{}
	rm := orchestrator.NewRunManager(store, govGate{}, &govBroker{}, runner)
	wq := orchestrator.NewWorkQueue(rm, orchestrator.QueueConfig{})

	item := orchestrator.WorkItem{
		SkillRef:    "skill.order@1",
		Inputs:      map[string]any{"order_id": "42"},
		BusinessKey: "order-42",
		Identity:    runmodel.Identity{Profile: "p1", Seed: "s1"},
	}
	if !wq.Enqueue(item) {
		t.Fatal("首次入队不应被去重")
	}
	if wq.Enqueue(item) {
		t.Fatal("相同业务键第二次入队应被去重")
	}
	if err := wq.Drain(ctx); err != nil {
		t.Fatalf("Drain: %v", err)
	}
	if got := len(runner.replayCalls()); got != 1 {
		t.Errorf("回放执行次数 = %d, want 1（幂等防重复副作用）", got)
	}
}
