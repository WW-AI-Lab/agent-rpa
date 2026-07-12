// recovery_test.go 覆盖 spec orchestrator「崩溃恢复续跑」两个 scenario
// （tasks 2.2）：从检查点续跑不重复已完成步、不可恢复安全收尾不留幽灵运行态。
package orchestrator

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/WW-AI-Lab/Agent-RPA/internal/runmodel"
)

// seedCrashedRun 直接向存储写入一个"崩溃前"的 Run：按状态机走到目标状态
// 并携带检查点，模拟进程消失后的持久化残留。
func seedCrashedRun(t *testing.T, store runmodel.Store, runID string, path []runmodel.Status, cp *runmodel.Checkpoint) *runmodel.Run {
	t.Helper()
	now := time.Date(2026, 1, 1, 10, 0, 0, 0, time.UTC)
	run := &runmodel.Run{
		RunID:     runID,
		Mode:      runmodel.ModeReplay,
		SkillRef:  "skill://crash/demo",
		Inputs:    map[string]any{"query": "键盘"},
		Tier:      "T1",
		Identity:  runmodel.Identity{Profile: "p1", Seed: "s1"},
		Status:    runmodel.StatusQueued,
		CreatedAt: now,
		UpdatedAt: now,
	}
	for _, s := range path {
		if err := run.ApplyTransition(s, "崩溃前迁移", now); err != nil {
			t.Fatalf("seed 迁移到 %s: %v", s, err)
		}
	}
	run.Checkpoint = cp
	if err := store.CreateRun(context.Background(), run); err != nil {
		t.Fatalf("seed CreateRun: %v", err)
	}
	return run
}

// Scenario《从检查点续跑未完成 Run》：会话可重建时从检查点恢复执行，检查点
// 进度传给回放入口，不重复已完成步骤。
func TestRecoverResumesFromCheckpoint(t *testing.T) {
	gate := &fakeGate{}
	broker := newFakeBroker()
	runner := &fakeRunner{}
	mgr, store := newTestRunManager(t, gate, broker, runner)

	cp := &runmodel.Checkpoint{NodeID: "n3", Progress: "3/5", At: time.Now()}
	seedCrashedRun(t, store, "run_crash_1",
		[]runmodel.Status{runmodel.StatusAdmitted, runmodel.StatusRunning}, cp)

	out, err := mgr.Recover(context.Background())
	if err != nil {
		t.Fatalf("Recover: %v", err)
	}
	if len(out.Resumed) != 1 || out.Resumed[0] != "run_crash_1" {
		t.Fatalf("Resumed = %v, want [run_crash_1]", out.Resumed)
	}
	if runner.callCount() != 1 {
		t.Fatalf("回放调用次数 = %d, want 1", runner.callCount())
	}
	// 检查点原样传给回放入口：已完成的 n1..n3 不重复执行（design D5）。
	got := runner.calls[0].Resume
	if got == nil || got.NodeID != "n3" || got.Progress != "3/5" {
		t.Errorf("续跑未携带检查点: %+v", got)
	}
	// 已 Running 的 Run 不重复准入（准入发生在崩溃前）。
	if gate.callCount() != 0 {
		t.Errorf("Running Run 恢复时重复准入 %d 次", gate.callCount())
	}

	final := mustGetRun(t, store, "run_crash_1")
	if final.Status != runmodel.StatusSucceeded {
		t.Errorf("续跑终态 = %s, want succeeded", final.Status)
	}
	if broker.activeSessions() != 0 {
		t.Errorf("恢复后会话计数泄漏 = %d", broker.activeSessions())
	}
}

// Scenario《不可恢复 Run 安全收尾》：会话无法重建时迁 Failed 并记录原因，
// 恢复后 ListRecoverable 为空——不留幽灵运行态。
func TestRecoverUnrecoverableFinalizesFailed(t *testing.T) {
	broker := newFakeBroker()
	broker.err = errors.New("身份画像已失效，无法重建会话")
	runner := &fakeRunner{}
	mgr, store := newTestRunManager(t, &fakeGate{}, broker, runner)

	seedCrashedRun(t, store, "run_crash_2",
		[]runmodel.Status{runmodel.StatusAdmitted, runmodel.StatusRunning}, nil)

	out, err := mgr.Recover(context.Background())
	if err != nil {
		t.Fatalf("Recover: %v", err)
	}
	if len(out.Finalized) != 1 || out.Finalized[0] != "run_crash_2" {
		t.Fatalf("Finalized = %v, want [run_crash_2]", out.Finalized)
	}
	if runner.callCount() != 0 {
		t.Errorf("不可恢复 Run 仍发起回放 %d 次", runner.callCount())
	}

	final := mustGetRun(t, store, "run_crash_2")
	if final.Status != runmodel.StatusFailed {
		t.Fatalf("status = %s, want failed", final.Status)
	}
	lastReason := final.Transitions[len(final.Transitions)-1].Reason
	if !strings.Contains(lastReason, "会话不可重建") {
		t.Errorf("未记录不可恢复原因: %q", lastReason)
	}

	left, err := store.ListRecoverable(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(left) != 0 {
		t.Errorf("恢复后仍有 %d 个幽灵运行态", len(left))
	}
}

// 崩溃发生在准入前（Queued）：恢复时从准入起重走生命周期，无旁路。
func TestRecoverQueuedRunGoesThroughAdmission(t *testing.T) {
	gate := &fakeGate{}
	broker := newFakeBroker()
	mgr, store := newTestRunManager(t, gate, broker, &fakeRunner{})

	seedCrashedRun(t, store, "run_crash_3", nil, nil) // 停在 Queued

	out, err := mgr.Recover(context.Background())
	if err != nil {
		t.Fatalf("Recover: %v", err)
	}
	if len(out.Resumed) != 1 {
		t.Fatalf("Resumed = %v, want 1 项", out.Resumed)
	}
	if gate.callCount() != 1 {
		t.Fatalf("Queued Run 恢复未经准入门, 调用 %d 次", gate.callCount())
	}
	if gate.calls[0].Origin != OriginRecovery {
		t.Errorf("恢复请求 Origin = %q, want recovery", gate.calls[0].Origin)
	}
	final := mustGetRun(t, store, "run_crash_3")
	if final.Status != runmodel.StatusSucceeded {
		t.Errorf("status = %s, want succeeded", final.Status)
	}
}
