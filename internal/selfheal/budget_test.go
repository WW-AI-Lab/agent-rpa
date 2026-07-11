// budget_test.go 覆盖预算护栏与 heal token 计量 scenario（tasks 1.3）：
// 预算耗尽不发请求、L3 次数上限、每步预算查询、L1-only 计量为 0。
package selfheal

import (
	"context"
	"errors"
	"testing"
)

func TestBudgetsWithDefaults(t *testing.T) {
	b := Budgets{}.withDefaults()
	if b.PerStepTokens != DefaultPerStepTokens {
		t.Fatalf("PerStepTokens = %d", b.PerStepTokens)
	}
	if b.PerRunTokens != DefaultRunBudgetFactor*DefaultPerStepTokens {
		t.Fatalf("PerRunTokens = %d，want 因子×每步（design Open Questions）", b.PerRunTokens)
	}
	if b.MaxL3PerRun != DefaultMaxL3PerRun {
		t.Fatalf("MaxL3PerRun = %d", b.MaxL3PerRun)
	}

	custom := Budgets{PerStepTokens: 100}.withDefaults()
	if custom.PerRunTokens != 400 {
		t.Fatalf("注入每步预算后总预算 = %d，want 400", custom.PerRunTokens)
	}
}

func TestPerStepBudgetQueryable(t *testing.T) {
	c := New("run-1", Deps{}, WithBudgets(Budgets{PerStepTokens: 512}))
	if got := c.perStepBudget(); got != 512 {
		t.Fatalf("perStepBudget = %d，want 512（信封显式携带值）", got)
	}
}

func TestRunBudgetExhaustedSkipsCognition(t *testing.T) {
	// 每 Run 总预算 60：L2 实报 usage 100 超预算——结果仍被采用（token
	// 已花），但下一步认知请求被前置拦截、直接升级人工。
	eng := &fakeEngine{
		l1Err:        ErrNoCandidates,
		usageByLevel: map[Level]int64{LevelL2: 100},
		writeVersion: "1.0.1",
	}
	c := newTestCoordinator(t, eng, WithBudgets(Budgets{PerStepTokens: 20, PerRunTokens: 60}))

	fix, err := c.HealStep(context.Background(), failure("n1"))
	if err != nil {
		t.Fatalf("超预算的已产生结果仍应被采用: %v", err)
	}
	if fix.Level != LevelL2 || fix.HealTokens != 100 {
		t.Fatalf("fix = %+v", fix)
	}

	eng.calls = nil
	_, err = c.HealStep(context.Background(), failure("n2"))
	if !errors.Is(err, ErrBudgetExhausted) {
		t.Fatalf("err = %v，want ErrBudgetExhausted", err)
	}
	// L1 照常执行（0 Token 无需护栏）；L2 请求未发起，直接升级人工。
	wantCalls(t, eng.calls, []string{"L1", "escalate"})
}

func TestL3LimitSkipsRepairRequest(t *testing.T) {
	eng := &fakeEngine{l1Err: ErrNoCandidates, l2Err: ErrNoCandidates, writeVersion: "1.1.0"}
	c := newTestCoordinator(t, eng, WithBudgets(Budgets{MaxL3PerRun: 1}))

	if _, err := c.HealStep(context.Background(), failure("n1")); err != nil {
		t.Fatalf("首次 L3 修复失败: %v", err)
	}

	eng.calls = nil
	_, err := c.HealStep(context.Background(), failure("n2"))
	if !errors.Is(err, ErrL3LimitReached) {
		t.Fatalf("err = %v，want ErrL3LimitReached", err)
	}
	// L3 未被再次发起（次数上限在请求发起前拦截）。
	wantCalls(t, eng.calls, []string{"L1", "L2", "escalate"})
}

func TestL1OnlyHealTokensZero(t *testing.T) {
	eng := &fakeEngine{writeVersion: "1.0.1"}
	c := newTestCoordinator(t, eng)

	fix, err := c.HealStep(context.Background(), failure("n1"))
	if err != nil {
		t.Fatalf("HealStep err = %v", err)
	}
	// I-4：仅经 L1 修复的 Run，heal token 恒为 0 且可断言。
	if fix.HealTokens != 0 {
		t.Fatalf("fix.HealTokens = %d，want 0", fix.HealTokens)
	}
	if c.HealTokens() != 0 {
		t.Fatalf("HealTokens() = %d，want 0", c.HealTokens())
	}
}

func TestHealTokensAccumulateFromUsage(t *testing.T) {
	eng := &fakeEngine{
		l1Err:        ErrNoCandidates,
		usageByLevel: map[Level]int64{LevelL2: 42},
		writeVersion: "1.0.1",
	}
	c := newTestCoordinator(t, eng)

	fix, err := c.HealStep(context.Background(), failure("n1"))
	if err != nil {
		t.Fatalf("HealStep err = %v", err)
	}
	if fix.HealTokens != 42 || c.HealTokens() != 42 {
		t.Fatalf("heal tokens = (%d, %d)，want 42", fix.HealTokens, c.HealTokens())
	}
}

func TestLevelEnumValues(t *testing.T) {
	// level 取值枚举化 scenario（spec「回写升版与审计」）。
	for _, l := range Levels {
		if !l.Valid() {
			t.Fatalf("枚举值 %q 未通过 Valid", l)
		}
	}
	if Level("L0").Valid() || Level("human").Valid() {
		t.Fatal("非法取值不得通过 Valid")
	}
}
