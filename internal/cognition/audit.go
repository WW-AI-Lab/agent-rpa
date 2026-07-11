// audit.go 定义认知调用的计量/审计钩子（I-4 可验证性来源）。
// 只定义结构化条目与记录接口；落地存储由 M4 orchestration-governance 承接。
package cognition

import "time"

// AuditEntry 是一次 outbound 认知调用的审计条目。
// 每次请求（成功或失败）都必须产生一条（spec「每次认知调用被计量与审计」）。
type AuditEntry struct {
	AdapterName string
	Model       string
	Usage       TokenUsage
	Elapsed     time.Duration
	RequestType RequestType
	RunID       string
	// SchemaValid 报告返回是否通过 return_schema 校验。
	SchemaValid bool
	// SkillChangeRef 引用由本次认知产生的技能变更（如回写升版的 diff）；
	// 无变更时为空。
	SkillChangeRef string
	// NeedsHuman 标记本次调用落入人工升级路径。
	NeedsHuman bool
	// Err 是失败原因描述；成功时为空。
	Err string
}

// AuditRecorder 是审计记录钩子。实现必须对机密不可见：
// 条目内容只允许出现 %vault:...% 占位符（I-5）。
type AuditRecorder interface {
	Record(entry AuditEntry)
}

// EscalationEvent 是升级人工的结构化事件（完整审批流属 M4，本处只冻结形状）。
type EscalationEvent struct {
	RunID       string
	RequestType RequestType
	// Reason 说明升级原因（无驱动 / 越权写动作 / 适配器失败等）。
	Reason string
	// ContextRef 引用失败上下文（如 artifact 或审计条目标识）。
	ContextRef string
	At         time.Time
}
