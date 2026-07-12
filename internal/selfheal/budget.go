// budget.go 实现预算护栏与 heal token 计量（tasks 1.3，切片 A；design D5，
// spec「成本递增与预算护栏」「Token 计量边界（I-4）」）。
// 常量为保守初值（design Open Questions），构造经 WithBudgets 注入覆盖；
// 配置化留 M4。本文件方法签名为 1.1 冻结 seam（l2*/l3* 切片调用）。
package selfheal

import "github.com/WW-AI-Lab/Agent-RPA/internal/cognition"

const (
	// DefaultPerStepTokens 是 L2/L3 每步认知请求预算的包内保守初值；
	// 装配层应以 cognition.default_healer.budget_tokens_per_step 覆盖。
	DefaultPerStepTokens int64 = 8192
	// DefaultRunBudgetFactor：每 Run 总预算 = 因子 × 每步预算（初值 4）。
	DefaultRunBudgetFactor int64 = 4
	// DefaultMaxL3PerRun 是每 Run L3 次数上限（初值 1）。
	DefaultMaxL3PerRun = 1
)

// withDefaults 把零值字段回落为包内保守常量。
func (b Budgets) withDefaults() Budgets {
	if b.PerStepTokens <= 0 {
		b.PerStepTokens = DefaultPerStepTokens
	}
	if b.PerRunTokens <= 0 {
		b.PerRunTokens = DefaultRunBudgetFactor * b.PerStepTokens
	}
	if b.MaxL3PerRun <= 0 {
		b.MaxL3PerRun = DefaultMaxL3PerRun
	}
	return b
}

// HealTokens 返回本 Run 已累计的 heal token（可断言查询，I-4：
// L1-only 修复与未触发自愈的 Run 恒为 0）。
func (c *Coordinator) HealTokens() int64 {
	return c.state.healTokens
}

// perStepBudget 返回信封 constraints.budget_tokens 应显式携带的每步上限。
func (c *Coordinator) perStepBudget() int64 {
	return c.budgets.PerStepTokens
}

// precheckCognition 在发起认知请求前检查护栏：总预算耗尽返回
// ErrBudgetExhausted；lvl == LevelL3 且次数达上限返回 ErrL3LimitReached。
// 超限时调用方跳过认知请求直接升级人工。
func (c *Coordinator) precheckCognition(lvl Level) error {
	if c.state.healTokens >= c.budgets.PerRunTokens {
		return ErrBudgetExhausted
	}
	if lvl == LevelL3 && c.state.l3Count >= c.budgets.MaxL3PerRun {
		return ErrL3LimitReached
	}
	return nil
}

// noteL3 登记一次 L3 发起（推进引擎在 precheck 通过、进入 L3 时调用）。
func (c *Coordinator) noteL3() {
	c.state.l3Count++
}

// noteUsage 把认知结果的实报用量计入本 Run heal token 累计。
// 实报可能超预算：结果仍被采用（token 已花，弃用只会再花一次），
// 超限止损体现在下一次 precheckCognition（design「L2 预算超限的判定」）。
func (c *Coordinator) noteUsage(u cognition.TokenUsage) {
	c.state.healTokens += u.Total()
}
