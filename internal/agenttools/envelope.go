// envelope.go 单处定义工具面的统一错误与升级语义信封（mcp-agent-interface
// 任务 1.1，design D8，spec「统一错误与升级语义信封」）。
//
// 信封承载于工具返回 payload（业务状态），协议级 error 只留给协议/参数错误
// ——两面（MCP/REST）经 mcpserver 的单一映射层消费本类型，语义单源。
package agenttools

import "fmt"

// Code 是信封语义码。
type Code string

// 六个核心语义码（蓝图 06 §6，spec 最小集合）。
const (
	CodeSkillNotFound   Code = "SKILL_NOT_FOUND"
	CodeSkillDeprecated Code = "SKILL_DEPRECATED"
	CodeNeedsHuman      Code = "NEEDS_HUMAN"
	CodeNeedsApproval   Code = "NEEDS_APPROVAL"
	CodeTierEscalated   Code = "TIER_ESCALATED"
	CodeBudgetExceeded  Code = "BUDGET_EXCEEDED"
)

// 工具面补充语义码：同信封承载的结构化业务状态（spec 允许"映射到语义码或
// 作为结构化明细透传"；六核心码是最小集合而非全集）。
const (
	// CodeSecretRejected：入参机密守卫检出疑似明文机密（I-5），Param 指明参数路径。
	CodeSecretRejected Code = "SECRET_REJECTED"
	// CodeNoDriver：explore_task 无认知驱动且发起会话不支持反向请求，
	// 指引改用低层工具姿势（open_session/observe/act/extract）。
	CodeNoDriver Code = "NO_DRIVER"
	// CodeRunNotPending：approve 收到不存在或不处于待批状态的 run_id。
	CodeRunNotPending Code = "RUN_NOT_PENDING"
	// CodePolicyRejected：Run 被准入门拒绝（policy Rejected 的信封呈现）。
	CodePolicyRejected Code = "POLICY_REJECTED"
	// CodeRunFailed：Run 到达失败终态（业务失败而非协议错误）。
	CodeRunFailed Code = "RUN_FAILED"
	// CodeInvalidDecision：explore_task 泵收到空/非法结构化决策——泵零兜底，
	// 结构化失败（design D4）。
	CodeInvalidDecision Code = "INVALID_DECISION"
	// CodeCrystallizeFailed：save_as 结晶失败（轨迹保留，原因透传）。
	CodeCrystallizeFailed Code = "CRYSTALLIZE_FAILED"
	// CodeBatchImportFailed：run_batch 导入校验失败，Details 承载逐行报告。
	CodeBatchImportFailed Code = "BATCH_IMPORT_FAILED"
	// CodeUnavailable：依赖能力未装配（跨 change gate 期间的诚实失败，I-6）。
	CodeUnavailable Code = "UNAVAILABLE"
	// extraction 受限 DSL 的冻结失败码；与 BrowserNode 枚举同名，避免传输面二次翻译。
	CodeExtractionFailed     Code = "EXTRACTION_FAILED"
	CodeRequiredFieldMissing Code = "REQUIRED_FIELD_MISSING"
	CodeTypeConversionFailed Code = "TYPE_CONVERSION_FAILED"
	CodeSchemaUnsupported    Code = "SCHEMA_UNSUPPORTED"
	CodeDOMMissing           Code = "DOM_MISSING"
	CodeSnapshotUnstable     Code = "SNAPSHOT_UNSTABLE"
	CodeStaleSnapshot        Code = "STALE_SNAPSHOT"
	CodeSizeLimit            Code = "SIZE_LIMIT"
	// 安全语义动作的稳定工具面代码。它们与 BrowserNode ActionErrorCode
	// 解耦但一一映射，允许 MCP/REST 在不解析自由文本时确定性分流。
	CodeActionStaleRef        Code = "ACTION_STALE_REF"
	CodeActionBlocked         Code = "ACTION_BLOCKED"
	CodeActionNotActionable   Code = "ACTION_TARGET_NOT_ACTIONABLE"
	CodeActionFocusLost       Code = "ACTION_FOCUS_LOST"
	CodeActionCancelled       Code = "ACTION_CANCELLED"
	CodeActionTimeout         Code = "ACTION_TIMEOUT"
	CodeActionAssertionFailed Code = "ACTION_ASSERTION_FAILED"
	CodeActionDuplicate       Code = "ACTION_DUPLICATE"
	CodeActionPolicyDenied    Code = "ACTION_POLICY_DENIED"
	CodeActionInvalidIntent   Code = "ACTION_INVALID_INTENT"
	CodeActionUnknown         Code = "ACTION_UNKNOWN"
)

// Cost 是工具面统一的 Token 账目：只计外部 Agent 侧经 cognition 审计的用量，
// 底座自身组件恒为零（I-4，spec「工具面 Token 边界」）。
type Cost struct {
	Tokens int64 `json:"tokens"`
}

// HealEvent 是自愈事件的工具面呈现（run_skill 的 heal_events 元素；
// spec「高层工具 run_skill」：每条含失败步、级别、修复说明与版本变化）。
type HealEvent struct {
	Step           string `json:"step"`
	Level          string `json:"level"`
	Outcome        string `json:"outcome,omitempty"`
	Note           string `json:"note,omitempty"`
	SkillChangeRef string `json:"skill_change_ref,omitempty"`
	Tokens         int64  `json:"tokens,omitempty"`
}

// ToolError 是信封的 Go 载体：handler 以 *ToolError 返回业务级错误/升级语义，
// 其余 error 一律按协议/参数错误处理（mcpserver 映射层的分类依据）。
type ToolError struct {
	Code    Code
	Message string
	// RunID 在适用时携带（供 approve 回环与 Run 查询）。
	RunID string
	// SessionID 是低层 open_session/observe/extract 的会话引用。当前低层
	// ExploreService 以 run id 作为 session handle，两字段仍显式投影，避免
	// 对外协议依赖这一内部等价关系。
	SessionID string
	// Reason 是升级原因（如 NEEDS_HUMAN 的 captcha）。
	Reason string
	// SnapshotID/Epoch 在页面感知升级时关联不可变事实信封；RunID 仍承载
	// explore run，传输层 session 标识由 mcpserver 的会话表补充。
	SnapshotID string
	Epoch      uint64
	// From/To 是 TIER_ESCALATED 的档位变化。
	From string
	To   string
	// Param 是被拒入参的参数路径（SECRET_REJECTED / 输入校验适用）。
	Param string
	// Cost 在适用时携带已耗用量（BUDGET_EXCEEDED 返回已耗用）。
	Cost *Cost
	// Details 承载结构化明细（批量逐行错误报告等），不折叠为自由文本。
	Details []map[string]any
	// 动作语义字段由 act outcome 的单一投影器填充。MCP/REST 共用同一
	// mcpserver mapper，避免把 input complete、timeout 或 duplicate 二次猜测成 success。
	ActionID           string
	ExpectedEpoch      uint64
	ObservedEpoch      uint64
	TerminalState      string
	SideEffectState    string
	NavigationState    string
	StabilityState     string
	PostconditionState string
	InputPath          string
	InputEventCount    uint32
	Retryable          bool
	Duplicate          bool
	Degraded           bool
}

func (e *ToolError) Error() string {
	if e.Message != "" {
		return fmt.Sprintf("%s: %s", e.Code, e.Message)
	}
	return string(e.Code)
}

// Errf 构造带格式化消息的信封错误。
func Errf(code Code, format string, args ...any) *ToolError {
	return &ToolError{Code: code, Message: fmt.Sprintf(format, args...)}
}
