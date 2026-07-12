// budget_test.go 覆盖批次自愈预算账目与护栏装配（tasks 4.4 完成标准）：
// 预算耗尽不发认知请求且行 failed / 未超限正常装配 / 版本不兼容防御
// （模板过期 failed 并告警），另含 DefaultHealBudget 缺省值断言。
package batch

import (
	"reflect"
	"strings"
	"testing"

	"github.com/WW-AI-Lab/Agent-RPA/pkg/skillpkg"
)

// TestDefaultHealBudget 覆盖 design Open Questions 初值：min(行数, 10) × 8192。
func TestDefaultHealBudget(t *testing.T) {
	for _, tc := range []struct {
		rows int
		want int64
	}{
		{0, 0}, {1, 8192}, {3, 3 * 8192}, {10, 10 * 8192},
		{100, 10 * 8192}, // 封顶 10 行
		{-1, 0},
	} {
		if got := DefaultHealBudget(tc.rows); got != tc.want {
			t.Errorf("DefaultHealBudget(%d) = %d, want %d", tc.rows, got, tc.want)
		}
	}
	// Batch.HealBudgetTokens == 0 → 取缺省；显式声明 → 原样生效。
	if a := NewBudgetAccount(0, 3); a.Total() != 3*8192 {
		t.Errorf("缺省预算 = %d, want %d", a.Total(), 3*8192)
	}
	if a := NewBudgetAccount(1000, 3); a.Total() != 1000 {
		t.Errorf("声明预算 = %d, want 1000", a.Total())
	}
}

// TestBudgetWithinLimitAssemblesAuditableGuardrail 覆盖未超限装配：把批次
// 剩余额度显式落到 PerRunTokens，self-heal 可机器强制且审计；不禁用认知级。
func TestBudgetWithinLimitAssemblesDefaultGuardrail(t *testing.T) {
	rows := []*Row{dispatchRowFixture("1", "")}
	b := dispatchBatch("b1", 0, nil)
	b.HealBudgetTokens = 10000
	env := newDispatchEnv(t, b, rows, 10)

	env.budget.Note(9999) // 已用未超
	if env.budget.Exhausted() {
		t.Fatal("未达预算不应 Exhausted")
	}
	if err := env.d.Start(env.ctx, "b1"); err != nil {
		t.Fatalf("Start: %v", err)
	}
	items := env.queue.take()
	if len(items) != 1 {
		t.Fatalf("入队项数 = %d, want 1", len(items))
	}
	if g := items[0].Guardrail; g.DisableCognitive || g.PerRunTokens != 1 {
		t.Fatalf("未超限护栏 = %+v, want 显式剩余额度 1", g)
	}
}

// TestBudgetReservationsBoundConcurrentRuns 覆盖并行窗口的批次硬上限：
// 在途 Run 的 PerRunTokens 预留合计不超过 total；额度用完后的行直接禁用
// 认知级。终态结算释放未用预留，重复回执不重复计费。
func TestBudgetReservationsBoundConcurrentRuns(t *testing.T) {
	a := NewBudgetAccount(10_000, 3)
	g1 := a.Reserve("1")
	g2 := a.Reserve("2")
	g3 := a.Reserve("3")
	if g1.DisableCognitive || g1.PerRunTokens != DefaultHealBudgetPerRowTokens {
		t.Fatalf("row1 guardrail = %+v", g1)
	}
	if g2.DisableCognitive || g2.PerRunTokens != 10_000-DefaultHealBudgetPerRowTokens {
		t.Fatalf("row2 guardrail = %+v", g2)
	}
	if !g3.DisableCognitive || g3.PerRunTokens != 0 {
		t.Fatalf("row3 应禁用认知级，got %+v", g3)
	}

	a.Settle("1", 2_000)
	g3 = a.Reserve("3")
	if g3.DisableCognitive || g3.PerRunTokens != 6_192 {
		t.Fatalf("释放未用预留后 row3 = %+v, want 6192 tokens", g3)
	}
	a.Settle("1", 2_000) // 重复回执幂等
	if got := a.Used(); got != 2_000 {
		t.Fatalf("重复 settle 后 used = %d, want 2000", got)
	}
}

// TestBudgetExhaustedDisablesCognitiveAndRowFails 覆盖 spec「批次预算耗尽
// 标记失败不烧钱」（R12）：账目自回执累计至耗尽后，后续行装配
// DisableCognitive 护栏（不再发起认知请求——认知禁用发生在 self-heal 侧，
// 本包只装配）；该行需认知级自愈时经既有升级语义落 failed，原因（预算
// 耗尽）经回执 Reason 透传落簿记。
func TestBudgetExhaustedDisablesCognitiveAndRowFails(t *testing.T) {
	rows := []*Row{dispatchRowFixture("1", ""), dispatchRowFixture("2", "")}
	b := dispatchBatch("b1", 0, nil)
	b.HealBudgetTokens = 800
	env := newDispatchEnv(t, b, rows, 1) // 窗口 1：逐行下发，耗尽点在行间生效

	if err := env.d.Start(env.ctx, "b1"); err != nil {
		t.Fatalf("Start: %v", err)
	}
	items := env.queue.take()
	if len(items) != 1 || items[0].Guardrail.DisableCognitive {
		t.Fatalf("首行护栏 = %+v, want 未禁用", items)
	}

	// 行 1 自愈成功但烧掉 1000 token：账目累计 → 预算（800）耗尽。
	out := successOutcome("1")
	out.Healed = true
	out.HealTokens = 1000
	env.d.ApplyOutcome(env.ctx, out)
	if !env.budget.Exhausted() {
		t.Fatalf("账目 used=%d total=%d 应已耗尽", env.budget.Used(), env.budget.Total())
	}

	// 行 2 在耗尽后下发：装配禁用认知级护栏。
	items = env.queue.take()
	if len(items) != 1 || items[0].RowID != "2" {
		t.Fatalf("行 2 未下发: %v", items)
	}
	if !items[0].Guardrail.DisableCognitive {
		t.Fatal("预算耗尽后必须装配 DisableCognitive 护栏")
	}

	// 行 2 需要认知级自愈 → self-heal 既有升级人工语义落 failed，
	// 原因经回执透传。
	env.d.ApplyOutcome(env.ctx, RowOutcome{
		BatchID: "b1", RowID: "2", RunID: "run-2", Succeeded: false,
		Reason: "自愈预算耗尽，认知级自愈被禁用，已升级人工",
	})
	r := env.row("2")
	if r.Status != RowFailed || !strings.Contains(r.Reason, "预算耗尽") {
		t.Fatalf("行 2 = (%s, %q), want failed + 预算耗尽原因", r.Status, r.Reason)
	}
	if got := env.batchStatus(); got != BatchCompleted {
		t.Fatalf("批次状态 = %s, want completed（其余行照常）", got)
	}
}

// TestVersionDriftDefense 覆盖 design Risks「批次执行中技能升版语义漂移」
// 防御：发布不兼容新版本（必填输入变化）后，后续行下发前的兼容性校验
// 拦截——该行不入队、置 failed（结构化"模板过期"文案）并 AlertFunc 告警。
func TestVersionDriftDefense(t *testing.T) {
	rows := []*Row{dispatchRowFixture("1", ""), dispatchRowFixture("2", "")}
	env := newDispatchEnv(t, dispatchBatch("b1", 0, nil), rows, 1)

	if err := env.d.Start(env.ctx, "b1"); err != nil {
		t.Fatalf("Start: %v", err)
	}
	if got := env.enqueuedRowIDs(); !reflect.DeepEqual(got, []string{"1"}) {
		t.Fatalf("首段 = %v, want [1]", got)
	}
	env.consume()

	// 批次执行中发布不兼容新版本：新增必填输入 + 改 topN 类型。
	drifted := searchInputs()
	drifted["mustHave"] = skillpkg.InputSpec{Type: "string", Required: true, Desc: "新增必填"}
	drifted["topN"] = skillpkg.InputSpec{Type: "string", Desc: "类型漂移"}
	env.skills.add(testSkill, "2.0.0", skillpkg.StatusPublished,
		testSkillDoc(t, testSkill, "2.0.0", drifted, nil, nil))

	env.d.ApplyOutcome(env.ctx, successOutcome("1"))

	// 行 2 被防御拦截：不入队、failed 原因为结构化"模板过期"、已告警。
	if got := env.enqueuedRowIDs(); len(got) != 0 {
		t.Fatalf("不兼容版本的行不得入队, got %v", got)
	}
	r := env.row("2")
	if r.Status != RowFailed || !strings.Contains(r.Reason, "模板过期") {
		t.Fatalf("行 2 = (%s, %q), want failed + 模板过期", r.Status, r.Reason)
	}
	found := false
	for _, a := range env.alerts {
		if strings.Contains(a, "模板过期") {
			found = true
		}
	}
	if !found {
		t.Fatalf("版本不兼容防御必须告警: %v", env.alerts)
	}
	if got := env.batchStatus(); got != BatchCompleted {
		t.Fatalf("批次状态 = %s, want completed（失败隔离）", got)
	}
}

// TestVersionResolutionNotPinned 覆盖 spec「一次修复全批受益」的版本半边：
// 批次执行中发布兼容新版本（如 patch 修复回写），后续行解析到新版本并
// 预记入行（回执前审计可见），已完成行保留旧版本——混版本批次可审计。
func TestVersionResolutionNotPinned(t *testing.T) {
	rows := []*Row{dispatchRowFixture("1", ""), dispatchRowFixture("2", "")}
	env := newDispatchEnv(t, dispatchBatch("b1", 0, nil), rows, 1)

	if err := env.d.Start(env.ctx, "b1"); err != nil {
		t.Fatalf("Start: %v", err)
	}
	env.consume()

	// 自愈回写 patch 版并发布（io 不变——patch 语义，指纹一致）。
	env.skills.add(testSkill, "1.0.1", skillpkg.StatusPublished,
		testSkillDoc(t, testSkill, "1.0.1", searchInputs(), nil, nil))

	env.d.ApplyOutcome(env.ctx, successOutcome("1")) // 回执版本 1.0.0

	items := env.queue.take()
	if len(items) != 1 || items[0].RowID != "2" {
		t.Fatalf("行 2 未下发: %v", items)
	}
	// 行 2 预记新 published 版本（不 pin）。
	if r := env.row("2"); r.Version != "1.0.1" {
		t.Fatalf("行 2 预记版本 = %q, want 1.0.1（每行解析当前 published）", r.Version)
	}
	// 已完成行保留实际使用版本。
	if r := env.row("1"); r.Version != "1.0.0" {
		t.Fatalf("行 1 版本 = %q, want 1.0.0（审计保留）", r.Version)
	}
}
