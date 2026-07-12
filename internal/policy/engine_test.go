package policy

import (
	"context"
	"testing"
	"time"
)

// fakeView 模拟会话层按域活跃数（装配层实际接 session-pool 真实计数）。
// 准入门与"会话层"共用它这一个数据源，正是 spec「准入与会话层计数一致」
// 的协调形态：policy 不自建计数。
type fakeView struct {
	active map[string]int
}

func (v *fakeView) Active(domain string) int { return v.active[domain] }

// fakeClock 注入准入时刻，让速率判定确定可测。
type fakeClock struct{ t time.Time }

func (c *fakeClock) Now() time.Time          { return c.t }
func (c *fakeClock) Advance(d time.Duration) { c.t = c.t.Add(d) }

func newTestEngine(t *testing.T, view ConcurrencyView) (*Engine, Store, *fakeClock) {
	t.Helper()
	store := openTestStore(t)
	eng := NewEngine(store, view)
	clock := &fakeClock{t: time.Date(2026, 7, 12, 10, 0, 0, 0, time.UTC)}
	eng.now = clock.Now
	return eng, store, clock
}

func mustUpsert(t *testing.T, store Store, p *SitePolicy) {
	t.Helper()
	if err := store.Upsert(context.Background(), p); err != nil {
		t.Fatalf("Upsert: %v", err)
	}
}

// ---- tasks 3.2：Policy Engine 准入门 ----

// TestAdmitAllGuardrailsPass 覆盖 spec「全部护栏通过则准入」。
func TestAdmitAllGuardrailsPass(t *testing.T) {
	view := &fakeView{active: map[string]int{"ecom-x.example": 1}}
	eng, store, _ := newTestEngine(t, view)
	mustUpsert(t, store, &SitePolicy{
		Domain: "ecom-x.example", RatePerSec: 10, MaxConcurrency: 3,
		ForbiddenZones: []string{"/admin"}, BudgetTokens: 50_000,
	})

	d := eng.Admit(context.Background(), AdmissionRequest{
		RunID: "r1", Domain: "ecom-x.example",
		TargetURL:    "https://ecom-x.example/checkout",
		BudgetTokens: 20_000, Trigger: TriggerManual,
	})
	if !d.Admitted || d.NeedsApproval || d.Reason != "" {
		t.Fatalf("应 Admitted，got %+v", d)
	}
}

// TestBudgetExceededRejected 覆盖 spec「超预算被拒绝」：原因 BUDGET_EXCEEDED。
func TestBudgetExceededRejected(t *testing.T) {
	eng, store, _ := newTestEngine(t, nil)
	mustUpsert(t, store, &SitePolicy{
		Domain: "ecom-x.example", RatePerSec: 10, MaxConcurrency: 3, BudgetTokens: 1_000,
	})

	d := eng.Admit(context.Background(), AdmissionRequest{
		RunID: "r1", Domain: "ecom-x.example",
		TargetURL:    "https://ecom-x.example/",
		BudgetTokens: 5_000,
	})
	if d.Admitted || d.NeedsApproval || d.Reason != ReasonBudgetExceeded {
		t.Fatalf("应 Rejected(BUDGET_EXCEEDED)，got %+v", d)
	}
}

// TestForbiddenZoneRejected 覆盖 spec「命中禁行区被拒绝」：前缀与通配两种模式。
func TestForbiddenZoneRejected(t *testing.T) {
	eng, store, _ := newTestEngine(t, nil)
	mustUpsert(t, store, &SitePolicy{
		Domain: "ecom-x.example", RatePerSec: 10, MaxConcurrency: 3, BudgetTokens: 50_000,
		ForbiddenZones: []string{"/admin", "*/account/delete*"},
	})

	for _, target := range []string{
		"https://ecom-x.example/admin/users",           // 前缀命中
		"https://ecom-x.example/my/account/delete?x=1", // 通配命中
	} {
		d := eng.Admit(context.Background(), AdmissionRequest{
			RunID: "r1", Domain: "ecom-x.example", TargetURL: target,
		})
		if d.Admitted || d.Reason != ReasonForbiddenZone {
			t.Errorf("目标 %s 应 Rejected(FORBIDDEN_ZONE)，got %+v", target, d)
		}
	}

	// 未命中禁行区的路径正常准入。
	d := eng.Admit(context.Background(), AdmissionRequest{
		RunID: "r2", Domain: "ecom-x.example",
		TargetURL: "https://ecom-x.example/products",
	})
	if !d.Admitted {
		t.Fatalf("未命中禁行区应准入，got %+v", d)
	}
}

// TestAllTriggersSameConcurrencyDecision 覆盖 spec「所有触发类型都过准入门」：
// cron 与 manual 对同一超并发站点得到完全一致的判定，无触发类型可绕过。
func TestAllTriggersSameConcurrencyDecision(t *testing.T) {
	view := &fakeView{active: map[string]int{"busy.example": 2}}
	eng, store, _ := newTestEngine(t, view)
	// rate 0（不限速）隔离并发判定，避免速率检查混入本用例。
	mustUpsert(t, store, &SitePolicy{
		Domain: "busy.example", RatePerSec: 0, MaxConcurrency: 2, BudgetTokens: 50_000,
	})

	req := AdmissionRequest{
		RunID: "r1", Domain: "busy.example",
		TargetURL: "https://busy.example/", BudgetTokens: 100,
	}
	for _, trigger := range []TriggerKind{TriggerCron, TriggerManual, TriggerEvent, TriggerWebhook} {
		req.Trigger = trigger
		d := eng.Admit(context.Background(), req)
		if d.Admitted || d.Reason != ReasonConcurrencyExceeded {
			t.Errorf("触发类型 %s 应 Rejected(CONCURRENCY_EXCEEDED)，got %+v", trigger, d)
		}
	}

	// 域释放配额后，所有触发类型同样一致放行。
	view.active["busy.example"] = 1
	for _, trigger := range []TriggerKind{TriggerCron, TriggerManual} {
		req.Trigger = trigger
		if d := eng.Admit(context.Background(), req); !d.Admitted {
			t.Errorf("触发类型 %s 应 Admitted，got %+v", trigger, d)
		}
	}
}

// TestRateLimited：准入速率超过站点上限时 Rejected(RATE_LIMITED)，
// 时间推进后恢复放行。
func TestRateLimited(t *testing.T) {
	eng, store, clock := newTestEngine(t, nil)
	mustUpsert(t, store, &SitePolicy{
		Domain: "slow.example", RatePerSec: 1, MaxConcurrency: 5, BudgetTokens: 50_000,
	})

	req := AdmissionRequest{RunID: "r1", Domain: "slow.example", TargetURL: "https://slow.example/"}
	if d := eng.Admit(context.Background(), req); !d.Admitted {
		t.Fatalf("首个请求应 Admitted，got %+v", d)
	}
	if d := eng.Admit(context.Background(), req); d.Admitted || d.Reason != ReasonRateLimited {
		t.Fatalf("同秒第二个请求应 Rejected(RATE_LIMITED)，got %+v", d)
	}
	clock.Advance(time.Second)
	if d := eng.Admit(context.Background(), req); !d.Admitted {
		t.Fatalf("间隔满足后应 Admitted，got %+v", d)
	}
}

// ---- tasks 3.3：高风险动作许可与 session-pool 护栏协调 ----

// TestUnauthorizedHighRiskNeedsApproval 覆盖 spec「未授权高风险动作导向审批」：
// 无显式策略（默认禁止高风险）时高风险 Run 得 NeedsApproval，而非直接
// 执行或静默拒绝。
func TestUnauthorizedHighRiskNeedsApproval(t *testing.T) {
	eng, _, _ := newTestEngine(t, nil)

	d := eng.Admit(context.Background(), AdmissionRequest{
		RunID: "r1", Domain: "unknown.example",
		TargetURL:      "https://unknown.example/order",
		HighRiskAction: true,
	})
	if d.Admitted {
		t.Fatalf("未授权高风险动作不得放行: %+v", d)
	}
	if !d.NeedsApproval || d.Reason != ReasonHighRiskNeedsApproval {
		t.Fatalf("应导向审批点（NeedsApproval + HIGH_RISK_NEEDS_APPROVAL），got %+v", d)
	}

	// 导向审批不消耗准入速率配额：紧随其后的非高风险请求正常放行。
	d = eng.Admit(context.Background(), AdmissionRequest{
		RunID: "r2", Domain: "unknown.example",
		TargetURL: "https://unknown.example/browse",
	})
	if !d.Admitted {
		t.Fatalf("非高风险请求应 Admitted，got %+v", d)
	}
}

// TestAuthorizedHighRiskAdmitted 覆盖 spec「已授权高风险动作放行」：
// 站点策略显式允许后无需审批点拦截。
func TestAuthorizedHighRiskAdmitted(t *testing.T) {
	eng, store, _ := newTestEngine(t, nil)
	mustUpsert(t, store, &SitePolicy{
		Domain: "pay.example", RatePerSec: 10, MaxConcurrency: 3,
		AllowHighRisk: true, BudgetTokens: 50_000,
	})

	d := eng.Admit(context.Background(), AdmissionRequest{
		RunID: "r1", Domain: "pay.example",
		TargetURL:      "https://pay.example/order",
		HighRiskAction: true,
	})
	if !d.Admitted || d.NeedsApproval {
		t.Fatalf("已授权高风险动作应放行，got %+v", d)
	}
}

// TestGuardrailForDrivesSessionPool 覆盖 spec「策略上限驱动会话池护栏」：
// GuardrailFor 返回 Site Policy 的每域上限（显式或保守默认），装配层以此
// 灌入 session-pool 护栏参数，policy 不在会话层重复实现计数。
func TestGuardrailForDrivesSessionPool(t *testing.T) {
	eng, store, _ := newTestEngine(t, nil)
	mustUpsert(t, store, &SitePolicy{
		Domain: "ecom-x.example", RatePerSec: 2.5, MaxConcurrency: 3, BudgetTokens: 50_000,
	})

	g, err := eng.GuardrailFor(context.Background(), "ecom-x.example")
	if err != nil {
		t.Fatalf("GuardrailFor: %v", err)
	}
	if g.Concurrency != 3 || g.RatePerSec != 2.5 {
		t.Fatalf("护栏参数应取自 Site Policy，got %+v", g)
	}

	// 未配置域导出保守默认，session-pool 侧同样以保守值执行。
	g, err = eng.GuardrailFor(context.Background(), "unknown.example")
	if err != nil {
		t.Fatalf("GuardrailFor 默认: %v", err)
	}
	if g.Concurrency != DefaultMaxConcurrency || g.RatePerSec != DefaultRatePerSec {
		t.Fatalf("未配置域应导出保守默认护栏，got %+v", g)
	}
}

// TestAdmissionConsistentWithSessionLayer 覆盖 spec「准入与会话层计数一致」：
// 准入门与会话层共用同一 ConcurrencyView 数据源——域满时二者判定一致
// （新 Run Rejected），配额释放后放行；无双重计数。
func TestAdmissionConsistentWithSessionLayer(t *testing.T) {
	// view 即"会话层"的活跃计数：域已达上限 2。
	view := &fakeView{active: map[string]int{"ecom-x.example": 2}}
	eng, store, _ := newTestEngine(t, view)
	mustUpsert(t, store, &SitePolicy{
		Domain: "ecom-x.example", RatePerSec: 0, MaxConcurrency: 2, BudgetTokens: 50_000,
	})

	req := AdmissionRequest{
		RunID: "r1", Domain: "ecom-x.example",
		TargetURL: "https://ecom-x.example/",
	}
	d := eng.Admit(context.Background(), req)
	if d.Admitted || d.Reason != ReasonConcurrencyExceeded {
		t.Fatalf("域满时应与会话层一致判 Rejected，got %+v", d)
	}

	// 会话层回收一个会话（同一数据源计数减一），准入门立即看到同一事实。
	view.active["ecom-x.example"] = 1
	if d := eng.Admit(context.Background(), req); !d.Admitted {
		t.Fatalf("配额释放后应 Admitted，got %+v", d)
	}
}
