package observability

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/WW-AI-Lab/Agent-RPA/internal/runmodel"
)

func openTestRunModel(t *testing.T) runmodel.Store {
	t.Helper()
	store, err := runmodel.OpenSQLite(":memory:")
	if err != nil {
		t.Fatalf("runmodel.OpenSQLite: %v", err)
	}
	t.Cleanup(func() { store.Close() })
	return store
}

func seedReplayRun(t *testing.T, store runmodel.Store, id, skillRef string, at time.Time) {
	t.Helper()
	err := store.CreateRun(context.Background(), &runmodel.Run{
		RunID: id, Mode: runmodel.ModeReplay, SkillRef: skillRef,
		Status: runmodel.StatusSucceeded, CreatedAt: at, UpdatedAt: at,
	})
	if err != nil {
		t.Fatalf("CreateRun(%s): %v", id, err)
	}
}

func seedHealEvent(t *testing.T, store runmodel.Store, id, runID string, at time.Time) {
	t.Helper()
	err := store.AppendHealEvent(context.Background(), &runmodel.HealEvent{
		ID: id, RunID: runID, Step: "n1", Level: runmodel.HealL2,
		Outcome: runmodel.HealSucceeded, TokenCost: 50, At: at,
	})
	if err != nil {
		t.Fatalf("AppendHealEvent(%s): %v", id, err)
	}
}

// TestHealFrequencyAlert 覆盖 spec「自愈频发触发告警」：窗口内自愈频率
// 超阈值 → 告警附 skill_ref 与频率数据；未超阈值 → 无告警。
func TestHealFrequencyAlert(t *testing.T) {
	store := openTestRunModel(t)
	ctx := context.Background()
	const skill = "ecom-x.example/checkout@1.2.0"
	now := t0.Add(time.Hour)

	// 4 次回放、3 次自愈：频率 0.75 > 阈值 0.5 且达到最小样本 3。
	for i, id := range []string{"r1", "r2", "r3", "r4"} {
		seedReplayRun(t, store, id, skill, t0.Add(time.Duration(i)*time.Minute))
	}
	seedHealEvent(t, store, "heal_1", "r1", t0.Add(1*time.Minute))
	seedHealEvent(t, store, "heal_2", "r2", t0.Add(2*time.Minute))
	seedHealEvent(t, store, "heal_3", "r3", t0.Add(3*time.Minute))

	m := NewMonitor(store, Options{
		HealFrequencyWindow:    24 * time.Hour,
		HealFrequencyThreshold: 0.5,
		HealFrequencyMinEvents: 3,
	})
	alert, err := m.CheckHealFrequency(ctx, skill, now)
	if err != nil {
		t.Fatalf("CheckHealFrequency: %v", err)
	}
	if alert == nil {
		t.Fatal("自愈频率超阈值必须告警")
	}
	if alert.Kind != AlertHealFrequency || alert.SkillRef != skill {
		t.Fatalf("告警形状不对: %+v", alert)
	}
	if alert.HealFrequency == nil || alert.HealFrequency.HealEvents != 3 ||
		alert.HealFrequency.ReplayRuns != 4 {
		t.Fatalf("告警缺频率数据: %+v", alert.HealFrequency)
	}
	if !strings.Contains(alert.Message, "重探索") {
		t.Fatalf("告警应建议重探索/人工复核: %q", alert.Message)
	}

	// 健康技能（无自愈）不告警。
	seedReplayRun(t, store, "r5", "other.example/ok@1.0.0", t0)
	quiet, err := m.CheckHealFrequency(ctx, "other.example/ok@1.0.0", now)
	if err != nil {
		t.Fatalf("CheckHealFrequency(健康技能): %v", err)
	}
	if quiet != nil {
		t.Fatalf("健康技能不应告警: %+v", quiet)
	}
}

// TestTierEscalationAlert 覆盖 spec「被拦升档频繁触发告警」：某域窗口内
// 升档达到阈值 → 告警附域与次数；未达阈值 → 无告警。
func TestTierEscalationAlert(t *testing.T) {
	store := openTestRunModel(t)
	m := NewMonitor(store, Options{
		TierEscalationWindow:    time.Hour,
		TierEscalationThreshold: 3,
	})
	clock := t0
	m.now = func() time.Time { return clock }

	if alert := m.RecordTierEscalation("shop.example.com"); alert != nil {
		t.Fatalf("第 1 次升档不应告警: %+v", alert)
	}
	clock = clock.Add(time.Minute)
	if alert := m.RecordTierEscalation("shop.example.com"); alert != nil {
		t.Fatalf("第 2 次升档不应告警: %+v", alert)
	}
	clock = clock.Add(time.Minute)
	alert := m.RecordTierEscalation("shop.example.com")
	if alert == nil {
		t.Fatal("第 3 次升档必须告警")
	}
	if alert.Kind != AlertTierEscalation || alert.Domain != "shop.example.com" ||
		alert.EscalationCount != 3 {
		t.Fatalf("告警缺域/次数: %+v", alert)
	}

	// 窗口滑出后旧事件不再计数。
	clock = clock.Add(2 * time.Hour)
	if alert := m.RecordTierEscalation("shop.example.com"); alert != nil {
		t.Fatalf("窗口滑出后单次升档不应告警: %+v", alert)
	}

	// 各域独立计数。
	if alert := m.RecordTierEscalation("another.example.com"); alert != nil {
		t.Fatalf("另一域首次升档不应告警: %+v", alert)
	}
}

// TestPendingEscalations 覆盖 spec「列举待处理审批点」：只列 pending，
// 含 run_id/类型/原因/产生时刻。
func TestPendingEscalations(t *testing.T) {
	store := openTestRunModel(t)
	ctx := context.Background()
	const skill = "ecom-x.example/checkout@1.2.0"

	seedReplayRun(t, store, "r1", skill, t0)
	seedReplayRun(t, store, "r2", skill, t0.Add(time.Minute))
	mustAppendEscalation(t, store, &runmodel.Escalation{
		ID: "esc_1", RunID: "r1", Kind: runmodel.EscalationNeedsHuman,
		Reason: runmodel.ReasonCaptcha, At: t0.Add(2 * time.Minute),
	})
	mustAppendEscalation(t, store, &runmodel.Escalation{
		ID: "esc_2", RunID: "r2", Kind: runmodel.EscalationNeedsApproval,
		Reason: runmodel.ReasonHighRiskPending, At: t0.Add(3 * time.Minute),
	})
	// 已处置的不出现在待处理列表。
	mustAppendEscalation(t, store, &runmodel.Escalation{
		ID: "esc_3", RunID: "r1", Kind: runmodel.EscalationNeedsHuman,
		Reason: runmodel.ReasonNoDriver, At: t0.Add(4 * time.Minute),
	})
	if err := store.SetEscalationDisposition(ctx, "esc_3", runmodel.DispositionResumed, t0.Add(5*time.Minute)); err != nil {
		t.Fatalf("SetEscalationDisposition: %v", err)
	}

	m := NewMonitor(store, Options{})
	pending, err := m.PendingEscalations(ctx)
	if err != nil {
		t.Fatalf("PendingEscalations: %v", err)
	}
	if len(pending) != 2 {
		t.Fatalf("待处理数 = %d, 期望 2", len(pending))
	}
	if pending[0].ID != "esc_1" || pending[0].RunID != "r1" ||
		pending[0].Kind != runmodel.EscalationNeedsHuman ||
		pending[0].Reason != runmodel.ReasonCaptcha || pending[0].At.IsZero() {
		t.Fatalf("待处理条目缺 run_id/类型/原因/时刻: %+v", pending[0])
	}
	if pending[1].ID != "esc_2" || pending[1].Kind != runmodel.EscalationNeedsApproval {
		t.Fatalf("第二条不一致: %+v", pending[1])
	}
}

// TestEscalationDispositionAudit 覆盖 spec「处置结果反映在审计」：orchestrator
// 处置（SetEscalationDisposition）后，经 observability 可审计查回处置结果
// 与时刻。
func TestEscalationDispositionAudit(t *testing.T) {
	store := openTestRunModel(t)
	ctx := context.Background()

	seedReplayRun(t, store, "r1", "ecom-x.example/checkout@1.2.0", t0)
	mustAppendEscalation(t, store, &runmodel.Escalation{
		ID: "esc_1", RunID: "r1", Kind: runmodel.EscalationNeedsApproval,
		Reason: runmodel.ReasonHighRiskPending, At: t0.Add(time.Minute),
	})

	disposedAt := t0.Add(10 * time.Minute)
	if err := store.SetEscalationDisposition(ctx, "esc_1", runmodel.DispositionRejected, disposedAt); err != nil {
		t.Fatalf("SetEscalationDisposition: %v", err)
	}

	m := NewMonitor(store, Options{})
	audit, err := m.EscalationAudit(ctx, "r1")
	if err != nil {
		t.Fatalf("EscalationAudit: %v", err)
	}
	if len(audit) != 1 {
		t.Fatalf("审计条数 = %d, 期望 1", len(audit))
	}
	if audit[0].Disposition != runmodel.DispositionRejected {
		t.Fatalf("处置结果未反映: %+v", audit[0])
	}
	if audit[0].DisposedAt == nil || !audit[0].DisposedAt.Equal(disposedAt) {
		t.Fatalf("处置时刻未反映: %+v", audit[0].DisposedAt)
	}

	// 处置后不再出现在待处理列表（闭环）。
	pending, err := m.PendingEscalations(ctx)
	if err != nil {
		t.Fatalf("PendingEscalations: %v", err)
	}
	if len(pending) != 0 {
		t.Fatalf("已处置不应待处理: %+v", pending)
	}
}

func mustAppendEscalation(t *testing.T, store runmodel.Store, esc *runmodel.Escalation) {
	t.Helper()
	if err := store.AppendEscalation(context.Background(), esc); err != nil {
		t.Fatalf("AppendEscalation(%s): %v", esc.ID, err)
	}
}
