package runmodel

import (
	"errors"
	"testing"
	"time"
)

func newTestRun(status Status) *Run {
	return &Run{
		RunID:    "run_test",
		Mode:     ModeReplay,
		SkillRef: "ecom-x.example/checkout@1.0.0",
		Status:   status,
	}
}

var t0 = time.Date(2026, 7, 12, 10, 0, 0, 0, time.UTC)

// TestTransitionAdmittedPath 覆盖 spec「准入通过进入运行」scenario：
// Queued → Admitted → Running，且每步记录迁移时刻与原因。
func TestTransitionAdmittedPath(t *testing.T) {
	run := newTestRun(StatusQueued)
	if err := run.ApplyTransition(StatusAdmitted, "policy admitted", t0); err != nil {
		t.Fatalf("Queued→Admitted 应合法: %v", err)
	}
	if err := run.ApplyTransition(StatusRunning, "session acquired", t0.Add(time.Second)); err != nil {
		t.Fatalf("Admitted→Running 应合法: %v", err)
	}
	if run.Status != StatusRunning {
		t.Fatalf("status = %s, want running", run.Status)
	}
	if len(run.Transitions) != 2 {
		t.Fatalf("迁移史应有 2 条，got %d", len(run.Transitions))
	}
	if run.Transitions[0].At != t0 || run.Transitions[0].Reason != "policy admitted" {
		t.Fatalf("迁移史必须记录时刻与原因: %+v", run.Transitions[0])
	}
}

// TestTransitionRejectedPath 覆盖 spec「违反站点策略被拒绝」scenario：
// Queued → Rejected 终态，之后不可再进入 Running。
func TestTransitionRejectedPath(t *testing.T) {
	run := newTestRun(StatusQueued)
	if err := run.ApplyTransition(StatusRejected, "BUDGET_EXCEEDED", t0); err != nil {
		t.Fatalf("Queued→Rejected 应合法: %v", err)
	}
	if !run.Status.Terminal() {
		t.Fatal("Rejected 应为终态")
	}
	err := run.ApplyTransition(StatusRunning, "", t0)
	if !errors.Is(err, ErrIllegalTransition) {
		t.Fatalf("Rejected→Running 应拒绝（终态复活），got %v", err)
	}
}

// TestTransitionIllegal 覆盖 spec「非法迁移被拒绝」scenario：跳过准入、
// 终态复活均返回 ErrIllegalTransition 且 Run 不被修改。
func TestTransitionIllegal(t *testing.T) {
	cases := []struct {
		name string
		from Status
		to   Status
	}{
		{"跳过准入", StatusQueued, StatusRunning},
		{"复活 Succeeded", StatusSucceeded, StatusRunning},
		{"复活 Failed", StatusFailed, StatusQueued},
		{"复活 Rejected", StatusRejected, StatusAdmitted},
		{"Queued 直接成功", StatusQueued, StatusSucceeded},
		{"Admitted 跳到 Healing", StatusAdmitted, StatusHealing},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			run := newTestRun(tc.from)
			err := run.ApplyTransition(tc.to, "", t0)
			if !errors.Is(err, ErrIllegalTransition) {
				t.Fatalf("%s→%s 应返回 ErrIllegalTransition，got %v", tc.from, tc.to, err)
			}
			if run.Status != tc.from || len(run.Transitions) != 0 {
				t.Fatal("非法迁移不得修改 Run")
			}
		})
	}
}

// TestTransitionRecoverableIntermediates 覆盖 spec「自愈与审批为可恢复中间态」
// scenario：Running → Healing → Running 与 Running → NeedsHuman → Running
// 均合法，两者皆非终态；NeedsHuman reject 迁 Failed（orchestrator 审批回环）。
func TestTransitionRecoverableIntermediates(t *testing.T) {
	run := newTestRun(StatusRunning)
	if err := run.ApplyTransition(StatusHealing, "locator miss", t0); err != nil {
		t.Fatalf("Running→Healing 应合法: %v", err)
	}
	if run.Status.Terminal() {
		t.Fatal("Healing 不是终态")
	}
	if err := run.ApplyTransition(StatusRunning, "healed", t0); err != nil {
		t.Fatalf("Healing→Running 应合法: %v", err)
	}
	if err := run.ApplyTransition(StatusNeedsHuman, "captcha", t0); err != nil {
		t.Fatalf("Running→NeedsHuman 应合法: %v", err)
	}
	if run.Status.Terminal() {
		t.Fatal("NeedsHuman 不是终态")
	}
	if err := run.ApplyTransition(StatusRunning, "approved", t0); err != nil {
		t.Fatalf("NeedsHuman→Running 应合法: %v", err)
	}

	// reject 路径：NeedsHuman → Failed。
	run2 := newTestRun(StatusNeedsHuman)
	if err := run2.ApplyTransition(StatusFailed, "rejected by human", t0); err != nil {
		t.Fatalf("NeedsHuman→Failed 应合法: %v", err)
	}
}
