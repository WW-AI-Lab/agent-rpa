// budget.go 实现批次级自愈 Token 预算账目（tasks 4.4，spec batch-execution
// 「批量自愈边界与预算硬上限（R12）」，design D8）：账目单处实现——下发前
// 查账装配护栏，超限的行装配"禁用认知级"参数，self-heal 既有升级人工语义
// 使该行落 failed（原因预算耗尽），不再发起任何认知请求。每 Run 上限由
// self-heal 既有机制独立强制（两级取先触者），本包只做批次侧累计与硬上限。
package batch

import "sync"

// 缺省预算参数（design Open Questions 初值，实现期冻结为包内常量）：
// 批次预算 = min(行数, 10) × 8192——8192 对应 cognition default_healer 的
// 每步保守预算量级；封顶 10 行防长批次预算随行数无界膨胀（R12 本体风险）。
const (
	// DefaultHealBudgetPerRowTokens 是每行计入缺省批次预算的 token 量。
	DefaultHealBudgetPerRowTokens int64 = 8192
	// DefaultHealBudgetRowCap 是缺省预算计费行数封顶。
	DefaultHealBudgetRowCap = 10
)

// DefaultHealBudget 计算批次级自愈 Token 总预算的保守缺省值：
// min(rows, 10) × 8192（Batch.HealBudgetTokens == 0 时取用）。
func DefaultHealBudget(rows int) int64 {
	if rows < 0 {
		rows = 0
	}
	if rows > DefaultHealBudgetRowCap {
		rows = DefaultHealBudgetRowCap
	}
	return int64(rows) * DefaultHealBudgetPerRowTokens
}

// BudgetAccount 是一个批次的自愈 Token 预算账目：heal token 自行回执累计
// （单源 run-model HEAL_EVENT 派生的 RowOutcome.HealTokens，design D12，
// 本包不自建 token 事实存储），Exhausted 是下发护栏装配的查账判定点。
type BudgetAccount struct {
	mu       sync.Mutex
	total    int64
	used     int64
	reserved int64
	// leases 是已下发、尚未收到终态回执的行预算。批次可并行下发一个
	// 窗口，若只在终态回执后累计 used，同一窗口的多个 Run 都可能各自
	// 看见完整剩余额度并合计突破批次硬上限。预留把批次上限先分配给每
	// 个 Run，再经 HealGuardrail.PerRunTokens 交给 self-heal 强制。
	leases map[string]int64
	// settled 使重复终态回执不会重复计费。
	settled map[string]bool
}

// NewBudgetAccount 构造批次预算账目：totalTokens 为批次声明预算
// （Batch.HealBudgetTokens），<= 0 时取 DefaultHealBudget(rows) 缺省。
func NewBudgetAccount(totalTokens int64, rows int) *BudgetAccount {
	if totalTokens <= 0 {
		totalTokens = DefaultHealBudget(rows)
	}
	return &BudgetAccount{
		total:   totalTokens,
		leases:  map[string]int64{},
		settled: map[string]bool{},
	}
}

// Reserve 为一条即将下发的行预留认知级自愈额度并返回护栏装配参数。
// 单行最多预留缺省每 Run 量级，全部在途行的预留之和不会超过批次剩余
// 预算，因此即使一个滑动窗口并行启动也不会把批次硬上限放大 N 倍。
// rowID 重复调用返回同一租约，不重复占额。
func (a *BudgetAccount) Reserve(rowID string) HealGuardrail {
	a.mu.Lock()
	defer a.mu.Unlock()

	if limit, ok := a.leases[rowID]; ok {
		return HealGuardrail{PerRunTokens: limit}
	}
	remaining := a.total - a.used - a.reserved
	if remaining <= 0 {
		return HealGuardrail{DisableCognitive: true}
	}
	limit := remaining
	if limit > DefaultHealBudgetPerRowTokens {
		limit = DefaultHealBudgetPerRowTokens
	}
	a.leases[rowID] = limit
	a.reserved += limit
	return HealGuardrail{PerRunTokens: limit}
}

// Release 释放尚未执行的行预算（簿记/入队失败或队列幂等跳过）。这不是
// 重试机制，只是撤销未发生 Run 的额度占用；是否再次下发由显式 Recover
// 对账决定。
func (a *BudgetAccount) Release(rowID string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.releaseLocked(rowID)
}

// Settle 以终态回执中的 Agent 侧 heal token 结算一行：先释放预留，再
// 累计实际用量。rowID 维度幂等，重复回执不会重复烧账。
func (a *BudgetAccount) Settle(rowID string, healTokens int64) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.settled[rowID] {
		return
	}
	a.releaseLocked(rowID)
	if healTokens > 0 {
		a.used += healTokens
	}
	a.settled[rowID] = true
}

func (a *BudgetAccount) releaseLocked(rowID string) {
	if limit, ok := a.leases[rowID]; ok {
		a.reserved -= limit
		delete(a.leases, rowID)
	}
}

// Note 自回执累计 heal token 用量（终态回执才计入，进行中回执不计——
// 防同一次自愈分段重复记账）。
func (a *BudgetAccount) Note(healTokens int64) {
	if healTokens <= 0 {
		return
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	a.used += healTokens
}

// Exhausted 报告批次预算是否已耗尽：耗尽后后续行装配"禁用认知级"护栏。
func (a *BudgetAccount) Exhausted() bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.used+a.reserved >= a.total
}

// Used 返回已累计的 heal token 用量（批次汇总分账呈现消费）。
func (a *BudgetAccount) Used() int64 {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.used
}

// Total 返回批次预算总额。
func (a *BudgetAccount) Total() int64 {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.total
}
