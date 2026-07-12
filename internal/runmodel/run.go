// Package runmodel 是 Run 模型与持久化的数据面（orchestration-governance
// tasks 1.1，design D2）：Run 记录、状态机、RUN/HEAL_EVENT/ESCALATION 持久化、
// trust_score 计算数据面与崩溃恢复检查点。
//
// 边界（design D2「Boundaries and Ownership」）：本包是被 orchestrator（驱动）、
// observability（消费）、batch（M4 消费）共同依赖的库能力，不注册为
// daemon.Component；不 import 任何驱动库、Agent 适配器与 Cognition（I-4/I-6，
// 由 test/invariants 静态校验守护）。机密在本包一切字段中只以 %vault:...%
// 占位形态存在（I-5）——本包不做解引用，也没有解引用依赖。
package runmodel

import (
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"time"
)

// Mode 是 Run 的执行模式：探索与回放同构承载（蓝图 05 §2）。
type Mode string

const (
	ModeExplore Mode = "explore"
	ModeReplay  Mode = "replay"
)

// Valid 报告 mode 是否为合法取值。
func (m Mode) Valid() bool { return m == ModeExplore || m == ModeReplay }

// Status 是 Run 状态机取值（spec「Run 状态机」）。
type Status string

const (
	StatusQueued     Status = "queued"
	StatusAdmitted   Status = "admitted"
	StatusRejected   Status = "rejected"
	StatusRunning    Status = "running"
	StatusHealing    Status = "healing"
	StatusNeedsHuman Status = "needs_human"
	StatusSucceeded  Status = "succeeded"
	StatusFailed     Status = "failed"
)

// Terminal 报告状态是否为终态：终态不可复活（spec「Run 状态机」）。
func (s Status) Terminal() bool {
	return s == StatusSucceeded || s == StatusFailed || s == StatusRejected
}

// Identity 是 Run 的身份来源标识 (profile, seed)：指纹/行为的派生来源（I-3）。
// 只承载来源标识；身份画像本体（cookies/行为参数）作为机密归 vault 治理。
type Identity struct {
	Profile string
	Seed    string
}

// Transition 是一次合法状态迁移的审计记录（spec：记录迁移时刻与原因）。
type Transition struct {
	From   Status
	To     Status
	Reason string
	At     time.Time
}

// Checkpoint 是崩溃恢复检查点（spec「崩溃恢复检查点」）：当前步进度引用与
// 已消耗预算。Progress 是解释器拥有的不透明引用，本包只存取不解析。
type Checkpoint struct {
	NodeID     string    `json:"node_id"`
	Progress   string    `json:"progress"`
	BudgetUsed int64     `json:"budget_used"`
	At         time.Time `json:"at"`
}

// Run 是一次执行的统一记录实体（spec「Run 记录字段与统一承载」）。
// Inputs 与全部字段承载机密时只允许 %vault:...% 占位，不含明文（I-5）。
type Run struct {
	RunID     string
	Mode      Mode
	SkillRef  string
	Inputs    map[string]any
	Tier      string
	Identity  Identity
	TokenCost int64
	Status    Status

	// Artifacts 是 artifact://... URI 引用集合；HealEvents/Escalations 是
	// 关联事件的 ID 引用集合（实体本体在各自表，按 run_id 关联）。
	Artifacts   []string
	HealEvents  []string
	Escalations []string

	Transitions []Transition
	Checkpoint  *Checkpoint

	CreatedAt time.Time
	UpdatedAt time.Time
}

// HealLevel 是自愈级别，取值与 skillpkg.HealRecord.Level 的 L1|L2|L3 枚举
// 一致（design D8：复用 self-heal 冻结形状，不另定义分叉语义）。
type HealLevel string

const (
	HealL1 HealLevel = "L1"
	HealL2 HealLevel = "L2"
	HealL3 HealLevel = "L3"
)

// Valid 报告自愈级别是否为合法取值。
func (l HealLevel) Valid() bool { return l == HealL1 || l == HealL2 || l == HealL3 }

// HealOutcome 是一次自愈的结局（spec「HEAL_EVENT 完整持久化」）。
type HealOutcome string

const (
	HealSucceeded HealOutcome = "success"
	HealFailed    HealOutcome = "failed"
	HealEscalated HealOutcome = "escalated"
)

// Valid 报告自愈结局是否为合法取值。
func (o HealOutcome) Valid() bool {
	return o == HealSucceeded || o == HealFailed || o == HealEscalated
}

// HealEvent 是 HEAL_EVENT 实体（接管 M2 self-heal-tiered 让渡的持久化）。
type HealEvent struct {
	ID    string
	RunID string
	// Step 是失败步引用（技能包 node id）。
	Step    string
	Level   HealLevel
	Outcome HealOutcome
	// TokenCost 是本次自愈的 Agent 侧 heal token 用量（L1 恒为 0，I-4 账目分离）。
	TokenCost int64
	At        time.Time
	// SkillChangeRef 引用本次自愈产生的技能变更（回写升版 diff），无则空。
	SkillChangeRef string
}

// EscalationKind 是升级事件类型（spec「ESCALATION 持久化」）。
type EscalationKind string

const (
	EscalationNeedsHuman    EscalationKind = "needs_human"
	EscalationNeedsApproval EscalationKind = "needs_approval"
)

// Valid 报告升级类型是否为合法取值。
func (k EscalationKind) Valid() bool {
	return k == EscalationNeedsHuman || k == EscalationNeedsApproval
}

// Disposition 是升级事件的处置结果。
type Disposition string

const (
	DispositionPending  Disposition = "pending"
	DispositionResumed  Disposition = "resumed"
	DispositionRejected Disposition = "rejected"
)

// Valid 报告处置结果是否为合法取值。
func (d Disposition) Valid() bool {
	return d == DispositionPending || d == DispositionResumed || d == DispositionRejected
}

// 升级原因的建议取值（spec：captcha / 高风险动作待批 / 无驱动 / 护栏耗尽）。
// Reason 保持自由字符串以容纳未来原因，常量避免各消费方拼写漂移。
const (
	ReasonCaptcha            = "captcha"
	ReasonHighRiskPending    = "high_risk_pending_approval"
	ReasonNoDriver           = "no_driver"
	ReasonGuardrailExhausted = "guardrail_exhausted"
)

// Escalation 是 ESCALATION 实体（复用 cognition.EscalationEvent 结构语义落库）。
type Escalation struct {
	ID     string
	RunID  string
	Kind   EscalationKind
	Reason string
	// ContextRef 引用失败/审批点上下文（artifact 或审计条目标识）。
	ContextRef  string
	At          time.Time
	Disposition Disposition
	DisposedAt  *time.Time
}

// NewID 生成带前缀的随机标识（run_/heal_/esc_）。集中在此避免各消费方
// 自造 ID 形态；测试可传显式 ID 获得确定性。
func NewID(prefix string) string {
	var b [8]byte
	if _, err := rand.Read(b[:]); err != nil {
		// crypto/rand 失败意味着系统熵源不可用，回退到时间戳保证可用性。
		return fmt.Sprintf("%s_%d", prefix, time.Now().UnixNano())
	}
	return fmt.Sprintf("%s_%s", prefix, hex.EncodeToString(b[:]))
}
