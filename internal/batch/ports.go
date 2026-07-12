// ports.go 冻结 internal/batch 消费的外部能力端口（tasks 1.1，消费者定义
// 接口，同 orchestrator/selfheal 先例）：registry 读、Work Queue 入队、
// run-model Run/HEAL_EVENT 查询、self-heal 护栏参数装配——全部经接口注入，
// fake 先行（跨 change 实施 gate 期间第 2–5 节纯逻辑切片离线单测）。
// 真实实现由 daemon 装配层适配注入（tasks 6.2/6.5），本包在编译期不可能
// 依赖认知/驱动细节（I-1/I-4/I-6，静态守护见 test/invariants）。
package batch

import (
	"context"
	"time"

	"github.com/WW-AI-Lab/Agent-RPA/internal/registry"
	"github.com/WW-AI-Lab/Agent-RPA/internal/runmodel"
)

// SkillReader 是 skill-registry 读接口子集（registry.Registry 天然满足；
// 窄接口便于 fake 先行）。本包零写入（不调 RegisterVersion/TransitionStatus）。
type SkillReader interface {
	GetSkill(ctx context.Context, skillRef string) (*registry.Skill, error)
	GetVersion(ctx context.Context, skillRef, version string) (*registry.SkillVersion, error)
	ListVersions(ctx context.Context, skillRef string) ([]*registry.SkillVersion, error)
}

// WorkItem 是行→工作项映射产物。队列契约本体是 {skill_ref, inputs,
// priority} + 可选业务键 + 身份分片归属（orchestrator spec「Work Queue
// 批量基础设施」，契约测试锁定）；BatchID/RowID 是行回执关联标识，供
// 适配层做行↔run_id 回填，不进队列契约面；Guardrail 是该行 Run 的自愈
// 护栏装配参数，适配层经 self-heal 参数化注入点应用（design D8）。
type WorkItem struct {
	SkillRef string
	Inputs   map[string]any
	Priority int
	// BusinessKey 非空时由队列按键幂等去重（跨重试/续跑/重入队防重复
	// 副作用，R13）；未指定业务键的行为空——不隐式去重。
	BusinessKey string
	// IdentityProfile 是身份分片归属：_identity 别名列值或批次身份池
	// 分配（别名只透传，解引用归 vault，I-5）。
	IdentityProfile string

	BatchID string
	RowID   string

	Guardrail HealGuardrail
}

// HealGuardrail 是行 Run 的自愈护栏装配参数（self-heal「护栏参数化（构造
// 注入）」的批量侧，design D8）：本包只改装配、不改分级逻辑。
type HealGuardrail struct {
	// PerRunTokens 是该行 Run 的自愈 token 预算（0 = self-heal 包内缺省）。
	PerRunTokens int64
	// DisableCognitive 为 true 时该行 Run 禁用认知级自愈（L2/L3）——批次
	// 预算耗尽后装配，需认知级修复的失败经 self-heal 既有升级人工语义
	// 落 failed（原因为预算耗尽），不再发起认知请求（R12）。
	DisableCognitive bool
}

// Enqueuer 是 Work Queue 入队端口。本包 MUST NOT 自建队列/重试/退避/幂等
// 执行——只决定"何时把哪些行放进队列"（下发流控），队列决定"怎么可靠地
// 消费"（design D2 判别式）。返回 false 表示业务键已见、被幂等去重。
type Enqueuer interface {
	Enqueue(ctx context.Context, item WorkItem) (bool, error)
	// PendingRows 返回该批次已入队未消费项的 row_id 集合（断点续跑对账
	// 消费：簿记 pending 且队列无对应项的行重新入队，业务键幂等兜底）。
	PendingRows(ctx context.Context, batchID string) ([]string, error)
}

// RowOutcome 是一行一次执行的回执：适配层自 Run 终态/审批事件回填（fake
// 先行）。Token/自愈事实单源于 run-model 的 Run 记录与 HEAL_EVENT
// （design D12），本包不自建 token/自愈事实存储。
type RowOutcome struct {
	BatchID string
	RowID   string
	RunID   string
	// Version 是该行实际使用的技能版本（不 pin：每行创建时解析 published）。
	Version string
	// Succeeded false 时 Reason 承载结构化失败原因。
	Succeeded bool
	Reason    string
	// Outputs 是成功行按 output_schema 的产出（Run 记录不承载，经回执
	// 落簿记供汇聚消费）。
	Outputs map[string]any
	// TokenCost 是该行回放路径 token（I-4：恒为 0，批次账目可断言）。
	TokenCost int64
	// Healed / HealTokens 是该行自愈事实（HEAL_EVENT 派生：发生过自愈、
	// Agent 侧 heal token 用量——与回放 token 分账）。
	Healed     bool
	HealTokens int64
	Duration   time.Duration
	// HealingInProgress 表示该行自愈进行中（Run 处 Healing 态）——下发
	// 流控据此暂缓同批未下发段（design D4）。
	HealingInProgress bool
	// HardBlock 表示命中站点级硬风控（硬挑战/封禁类升级信号）——整批
	// 暂停并升级人工（spec「失败隔离与硬风控暂停」）。
	HardBlock bool
	// NeedsApproval 表示该行 Run 暂停于高风险审批点（NeedsApproval），
	// 不阻塞其余行（R13）。
	NeedsApproval bool
}

// RunReader 是 run-model 查询端口（runmodel.Store 天然满足；窄接口便于
// fake 先行）：汇聚切片回填 _heal/_run_id/token 事实的单一数据源。
type RunReader interface {
	GetRun(ctx context.Context, runID string) (*runmodel.Run, error)
	ListHealEvents(ctx context.Context, runID string) ([]*runmodel.HealEvent, error)
}

// EscalationEvent 是批次级升级事件（硬风控暂停整批交人工处置）。
type EscalationEvent struct {
	BatchID string
	Reason  string
	// ContextRef 引用触发升级的行/Run 上下文。
	ContextRef string
}

// EscalateFunc 是升级事件出口回调（装配层指向既有 escalation 路径）。
type EscalateFunc func(ev EscalationEvent)

// AlertFunc 是簿记/导出降级告警回调：写入失败告警后继续，不改变已完成
// 回放的执行结果（同构 run-model Recorder 的降级语义）。
type AlertFunc func(msg string, err error)
