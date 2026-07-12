// ports.go 冻结 adapters 包对外的共享接口面（tasks 1.1，design D3/D7）。
// 这些接口是本 change 拥有的消费端口：生产实现分属其它 change——
// SecretResolver 的 vault 生产实现归 M4 orchestration-governance，
// CallbackSessionSource 的真实会话表归 M5 mcp-agent-interface。
package adapters

import "context"

// SecretResolver 把 %vault:...% 占位引用解析为明文凭据（I-5 消费端口）。
// 契约：只认完整占位形态（^%vault:[^%]+%$），其它输入一律拒绝；
// 解析只发生在出站调用构造的瞬间（Configure 不解析不缓存，design D7）；
// 一切失败路径的错误信息只含占位符名，不含任何已解析片段。
type SecretResolver interface {
	Resolve(ref string) (string, error)
}

// CallbackRequest 是经发起会话反向通道交回 Agent 的认知请求载荷。
// Prompt 由共享 codec 渲染（含 return_schema JSON 形状约束），本类型
// 不携带任何厂商私有字段。
type CallbackRequest struct {
	Prompt string
	// BudgetTokens 是信封约束的 token 预算上限；0 表示调用方未设置。
	BudgetTokens int64
}

// CallbackResponse 是反向回调的归一化应答。token 计数取会话侧实报值，
// 未提供时为 0——适配器不做任何本地估算（I-4）。
type CallbackResponse struct {
	// Text 是 Agent 的原始文本输出，由适配器经共享解码器严格解码。
	Text string
	// Model 是会话侧实际使用的模型标识；未知时为空。
	Model        string
	InputTokens  int64
	OutputTokens int64
}

// CallbackSession 是"能向在场发起会话发出反向认知请求"的通道句柄
// （MCP server→client 的 sampling 类语义，design D3）。与 M0 冻结的
// cognition.CallerSessionSource 刻意分开：那边是路由查询（判在场），
// 这边是传输执行（发回调）——两职责分属两个 change，互不反向修改。
type CallbackSession interface {
	// SupportsCallback 报告发起客户端是否声明了反向认知请求能力；
	// false 时适配器返回结构化错误，Router 按既有降级路径处理。
	SupportsCallback() bool
	Callback(ctx context.Context, req CallbackRequest) (*CallbackResponse, error)
}

// CallbackSessionSource 按 run_id 取发起会话的反向回调通道。
// Cursor 回调适配器消费本接口；mcp-agent-interface 的 inbound MCP server
// 会话对象须同时实现 cognition.CallerSessionSource 与本接口
// （协调点见 design「Boundaries and Ownership」）。
type CallbackSessionSource interface {
	CallbackSessionForRun(runID string) (CallbackSession, bool)
}
