// approval_test.go 覆盖 spec orchestrator「审批点恢复回环」「与 session-pool
// 的调度衔接」四个 scenario（tasks 2.5）：审批通过恢复、审批拒绝终止并释放
// 会话、按身份申请复用、Run 终态回收配额。
package orchestrator

import (
	"context"
	"errors"
	"testing"

	"github.com/WW-AI-Lab/Agent-RPA/internal/runmodel"
)

// escalatingRunner 首次回放暂停于审批点（携带暂停点检查点），恢复后成功。
func escalatingRunner(reason string) *fakeRunner {
	return &fakeRunner{
		script: func(call int, req ReplayRequest) (*ReplayResult, error) {
			if call == 1 {
				return &ReplayResult{
					Escalation: &EscalationSignal{
						Kind:   runmodel.EscalationNeedsHuman,
						Reason: reason,
					},
					Checkpoint: &runmodel.Checkpoint{NodeID: "n2", Progress: "2/4"},
				}, nil
			}
			return &ReplayResult{Succeeded: true}, nil
		},
	}
}

// Scenario《审批通过恢复运行》：NeedsHuman → approve → 迁回 Running 从暂停点
// 续跑至 Succeeded，ESCALATION 处置结果更新为已恢复。
func TestApproveResumesRun(t *testing.T) {
	broker := newFakeBroker()
	runner := escalatingRunner(runmodel.ReasonCaptcha)
	mgr, store := newTestRunManager(t, &fakeGate{}, broker, runner)
	ctx := context.Background()

	run, err := mgr.Submit(ctx, ExecRequest{
		SkillRef: "skill://x",
		Identity: runmodel.Identity{Profile: "p1", Seed: "s1"},
		Tier:     "T1",
	})
	if err != nil {
		t.Fatalf("Submit: %v", err)
	}
	if run.Status != runmodel.StatusNeedsHuman {
		t.Fatalf("status = %s, want needs_human", run.Status)
	}
	// 暂停时产生 pending ESCALATION（经 run-model）。
	pending, err := store.ListEscalations(ctx, runmodel.EscalationFilter{
		RunID: run.RunID, Disposition: runmodel.DispositionPending,
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(pending) != 1 || pending[0].Reason != runmodel.ReasonCaptcha {
		t.Fatalf("pending ESCALATION = %+v, want 1 条 captcha", pending)
	}

	resumed, err := mgr.Approve(ctx, run.RunID)
	if err != nil {
		t.Fatalf("Approve: %v", err)
	}
	if resumed.Status != runmodel.StatusSucceeded {
		t.Fatalf("恢复后终态 = %s, want succeeded", resumed.Status)
	}
	// 续跑从暂停点检查点开始，不重复已完成步。
	if got := runner.calls[1].Resume; got == nil || got.NodeID != "n2" {
		t.Errorf("续跑未携带暂停点检查点: %+v", got)
	}
	// 迁移史含 NeedsHuman→Running 回环。
	persisted := mustGetRun(t, store, run.RunID)
	wantPath := "queued>admitted>running>needs_human>running>succeeded"
	if got := transitionPath(persisted); got != wantPath {
		t.Errorf("迁移史 = %s, want %s", got, wantPath)
	}
	// 处置结果回写为已恢复并记录处置时刻。
	escs, err := store.ListEscalations(ctx, runmodel.EscalationFilter{RunID: run.RunID})
	if err != nil {
		t.Fatal(err)
	}
	if len(escs) != 1 || escs[0].Disposition != runmodel.DispositionResumed || escs[0].DisposedAt == nil {
		t.Errorf("ESCALATION 处置结果 = %+v, want resumed + 处置时刻", escs)
	}
	// 暂停期保留会话：全程仅申请一次，终态后配额归零。
	if broker.acquireCount() != 1 {
		t.Errorf("会话申请次数 = %d, want 1（暂停期保留会话）", broker.acquireCount())
	}
	if broker.activeSessions() != 0 {
		t.Errorf("终态后仍占用会话 = %d", broker.activeSessions())
	}
}

// Scenario《审批拒绝终止运行》：reject → Failed、记录拒绝、释放会话回收配额。
func TestRejectTerminatesAndReleasesSession(t *testing.T) {
	broker := newFakeBroker()
	runner := escalatingRunner(runmodel.ReasonHighRiskPending)
	mgr, store := newTestRunManager(t, &fakeGate{}, broker, runner)
	ctx := context.Background()

	run, err := mgr.Submit(ctx, ExecRequest{SkillRef: "skill://x"})
	if err != nil {
		t.Fatalf("Submit: %v", err)
	}
	if run.Status != runmodel.StatusNeedsHuman {
		t.Fatalf("status = %s, want needs_human", run.Status)
	}

	rejected, err := mgr.Reject(ctx, run.RunID)
	if err != nil {
		t.Fatalf("Reject: %v", err)
	}
	if rejected.Status != runmodel.StatusFailed {
		t.Fatalf("拒绝后 status = %s, want failed", rejected.Status)
	}
	if runner.callCount() != 1 {
		t.Errorf("拒绝后仍续跑回放 %d 次", runner.callCount()-1)
	}
	escs, err := store.ListEscalations(ctx, runmodel.EscalationFilter{RunID: run.RunID})
	if err != nil {
		t.Fatal(err)
	}
	if len(escs) != 1 || escs[0].Disposition != runmodel.DispositionRejected {
		t.Errorf("处置结果 = %+v, want rejected", escs)
	}
	if broker.activeSessions() != 0 {
		t.Errorf("拒绝后会话未释放, active = %d", broker.activeSessions())
	}
}

// Approve/Reject 只对暂停中的 Run 有意义：其余返回 ErrRunNotPaused。
func TestApproveNonPausedRunReturnsError(t *testing.T) {
	mgr, _ := newTestRunManager(t, &fakeGate{}, newFakeBroker(), &fakeRunner{})
	if _, err := mgr.Approve(context.Background(), "run_missing"); !errors.Is(err, ErrRunNotPaused) {
		t.Errorf("Approve err = %v, want ErrRunNotPaused", err)
	}
	if _, err := mgr.Reject(context.Background(), "run_missing"); !errors.Is(err, ErrRunNotPaused) {
		t.Errorf("Reject err = %v, want ErrRunNotPaused", err)
	}
}

// Scenario《按身份申请会话复用》：申请时传 identity/tier；同身份连续 Run
// 命中池内暖复用，不新建会话。
func TestAcquirePassesIdentityAndWarmReuses(t *testing.T) {
	broker := newFakeBroker()
	mgr, _ := newTestRunManager(t, &fakeGate{}, broker, &fakeRunner{})
	ctx := context.Background()
	identity := runmodel.Identity{Profile: "p1", Seed: "s1"}

	for i := 0; i < 2; i++ {
		run, err := mgr.Submit(ctx, ExecRequest{
			SkillRef: "skill://x",
			Identity: identity,
			Tier:     "T2",
		})
		if err != nil {
			t.Fatalf("Submit #%d: %v", i+1, err)
		}
		if run.Status != runmodel.StatusSucceeded {
			t.Fatalf("Submit #%d status = %s", i+1, run.Status)
		}
	}

	if broker.acquireCount() != 2 {
		t.Fatalf("会话申请次数 = %d, want 2", broker.acquireCount())
	}
	for i, acq := range broker.acquires {
		if acq.Identity != identity || acq.Tier != "T2" {
			t.Errorf("第 %d 次申请未传 identity/tier: %+v", i+1, acq)
		}
	}
	if broker.coldStarts != 1 || broker.warmHits != 1 {
		t.Errorf("cold=%d warm=%d, want 1/1（同身份暖复用）", broker.coldStarts, broker.warmHits)
	}
}

// Scenario《Run 结束释放会话配额》：Succeeded/Failed 均恰好释放一次；
// Rejected（准入拒绝）从未申请，配额不受影响。
func TestTerminalStatesReclaimQuota(t *testing.T) {
	ctx := context.Background()

	t.Run("succeeded", func(t *testing.T) {
		broker := newFakeBroker()
		mgr, _ := newTestRunManager(t, &fakeGate{}, broker, &fakeRunner{})
		if _, err := mgr.Submit(ctx, ExecRequest{SkillRef: "skill://x"}); err != nil {
			t.Fatal(err)
		}
		if broker.activeSessions() != 0 {
			t.Errorf("成功终态未回收配额, active = %d", broker.activeSessions())
		}
	})

	t.Run("failed", func(t *testing.T) {
		broker := newFakeBroker()
		runner := &fakeRunner{
			script: func(int, ReplayRequest) (*ReplayResult, error) {
				return &ReplayResult{Succeeded: false, FailReason: "断言失败"}, nil
			},
		}
		mgr, _ := newTestRunManager(t, &fakeGate{}, broker, runner)
		run, err := mgr.Submit(ctx, ExecRequest{SkillRef: "skill://x"})
		if err != nil {
			t.Fatal(err)
		}
		if run.Status != runmodel.StatusFailed {
			t.Fatalf("status = %s", run.Status)
		}
		if broker.activeSessions() != 0 {
			t.Errorf("失败终态未回收配额, active = %d", broker.activeSessions())
		}
	})

	t.Run("rejected", func(t *testing.T) {
		broker := newFakeBroker()
		gate := &fakeGate{
			decide: func(AdmissionRequest) (AdmissionDecision, error) {
				return AdmissionDecision{Admitted: false, Reason: "禁行"}, nil
			},
		}
		mgr, _ := newTestRunManager(t, gate, broker, &fakeRunner{})
		run, err := mgr.Submit(ctx, ExecRequest{SkillRef: "skill://x"})
		if err != nil {
			t.Fatal(err)
		}
		if run.Status != runmodel.StatusRejected {
			t.Fatalf("status = %s", run.Status)
		}
		if broker.acquireCount() != 0 || broker.activeSessions() != 0 {
			t.Errorf("拒绝路径触碰了会话池: acquires=%d active=%d",
				broker.acquireCount(), broker.activeSessions())
		}
	})
}

// 崩溃恢复后的 NeedsHuman Run：暂停期不占会话，approve 时按身份重新申请续跑。
func TestRecoveredPausedRunApproveReacquiresSession(t *testing.T) {
	broker := newFakeBroker()
	runner := &fakeRunner{}
	mgr, store := newTestRunManager(t, &fakeGate{}, broker, runner)
	ctx := context.Background()

	run := seedCrashedRun(t, store, "run_paused_1",
		[]runmodel.Status{runmodel.StatusAdmitted, runmodel.StatusRunning, runmodel.StatusNeedsHuman},
		&runmodel.Checkpoint{NodeID: "n1", Progress: "1/3"})
	if err := store.AppendEscalation(ctx, &runmodel.Escalation{
		ID: "esc_pre_crash", RunID: run.RunID,
		Kind: runmodel.EscalationNeedsHuman, Reason: runmodel.ReasonCaptcha,
		At: run.UpdatedAt, Disposition: runmodel.DispositionPending,
	}); err != nil {
		t.Fatal(err)
	}

	out, err := mgr.Recover(ctx)
	if err != nil {
		t.Fatalf("Recover: %v", err)
	}
	if len(out.Paused) != 1 || out.Paused[0] != run.RunID {
		t.Fatalf("Paused = %v", out.Paused)
	}
	if broker.acquireCount() != 0 {
		t.Fatalf("暂停 Run 恢复登记时申请了会话（未准入恢复即占用）")
	}

	resumed, err := mgr.Approve(ctx, run.RunID)
	if err != nil {
		t.Fatalf("Approve: %v", err)
	}
	if resumed.Status != runmodel.StatusSucceeded {
		t.Fatalf("status = %s, want succeeded", resumed.Status)
	}
	if broker.acquireCount() != 1 {
		t.Errorf("approve 后应重新申请会话一次, got %d", broker.acquireCount())
	}
	// 复用崩溃前的 pending ESCALATION 回写处置结果（审计闭环）。
	escs, err := store.ListEscalations(ctx, runmodel.EscalationFilter{RunID: run.RunID})
	if err != nil {
		t.Fatal(err)
	}
	if len(escs) != 1 || escs[0].Disposition != runmodel.DispositionResumed {
		t.Errorf("崩溃前 ESCALATION 未闭环: %+v", escs)
	}
	if got := runner.calls[0].Resume; got == nil || got.NodeID != "n1" {
		t.Errorf("续跑未携带崩溃前检查点: %+v", got)
	}
}
