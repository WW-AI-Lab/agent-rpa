// alert.go 定义观测面统一的结构化告警形状（tasks 5.2/5.3/5.4，spec
// observability「回放 token_cost=0 守门告警」「自愈频发与被拦升档告警」）。
// 告警是纯数据：产生方（Gate/Monitor/TrustUpdater）只构造并返回，路由与
// 呈现归 daemon 装配层——观测面不拥有告警通道，保持可离线单测（I-6）。
// 全部字段 MUST NOT 含机密明文：来源数据已在 runmodel/interpreter 层以
// %vault:...% 占位承载，自由文本出口另过 Redact 闸。
package observability

import (
	"time"

	"github.com/WW-AI-Lab/Agent-RPA/internal/runmodel"
)

// AlertKind 是告警类别枚举。
type AlertKind string

const (
	// AlertReplayNonZeroToken 是 I-4 守门告警：mode=replay 的 Run 出现
	// token_cost > 0（design D10）。
	AlertReplayNonZeroToken AlertKind = "replay_nonzero_token"
	// AlertHealFrequency 是自愈频发告警：某技能滑动窗口内自愈频率超阈值。
	AlertHealFrequency AlertKind = "heal_frequency"
	// AlertTierEscalation 是被拦升档告警：某域升档次数超阈值。
	AlertTierEscalation AlertKind = "tier_escalation"
	// AlertTrustScoreLow 是 trust_score 低于阈值的复核信号：建议重探索/
	// 人工复核（不自动 deprecate，design Risks）。
	AlertTrustScoreLow AlertKind = "trust_score_low"
)

// AlertCause 是 token 守门告警的归因（spec：区分自愈与真违规）。
type AlertCause string

const (
	// CauseSelfHeal：Run 存在 heal_events，非零 token 最可能来自自愈的
	// Agent 侧 heal 账目（合法，计入 heal 账目而非回放路径）。
	CauseSelfHeal AlertCause = "self_heal"
	// CauseSuspectedViolation：无任何 heal_events 却出现非零 token，
	// 疑似回放路径被误接 LLM——真违规，需立即排查（I-4）。
	CauseSuspectedViolation AlertCause = "suspected_llm_on_replay_path"
)

// Alert 是结构化告警。按 Kind 填充对应字段，未涉及字段保持零值；
// 消费方按 Kind 分派，不解析 Message（Message 只供人读）。
type Alert struct {
	Kind    AlertKind
	At      time.Time
	Message string

	// RunID/SkillRef/Domain 是告警关联的实体引用，按 Kind 择一或多填。
	RunID    string
	SkillRef string
	Domain   string

	// Cause/TokenCost/HealEventRefs 供 AlertReplayNonZeroToken：
	// 非零用量、该 Run 的 heal_events 引用与归因。
	Cause         AlertCause
	TokenCost     int64
	HealEventRefs []string

	// HealFrequency 供 AlertHealFrequency：窗口内的频率原始数据。
	HealFrequency *runmodel.HealFrequency

	// EscalationCount 供 AlertTierEscalation：窗口内升档次数。
	EscalationCount int

	// TrustScore 供 AlertTrustScoreLow：计算出的低分值。
	TrustScore float64

	// Threshold 是触发本告警的配置阈值（频率比 / 次数 / 分数，按 Kind 解释）。
	Threshold float64
}
