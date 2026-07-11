// port.go 定义 Cognition Port 的 Go 接口面（api/proto/cognition.proto 的镜像）：
// Port（七操作）、Adapter（五方法）、Router、AdapterRegistry 及协作接口。
// 本文件属 M0 冻结契约面：M1/M2/M5 变更以实现方式接入，不得扩此接口；
// 确需修订时回到 change 流程（design.md）。
package cognition

import "context"

// DefaultModel 是 default_healer / default_explorer 未显式配置 model 时的
// 缺省子 Agent 模型（蓝图 10 §6）。
const DefaultModel = "fable-5"

// HumanAdapterName 是内置 Human Escalation 适配器在注册表中的保留名，
// 亦是配置 fallback 的缺省取值。
const HumanAdapterName = "human"

// Port 是底座回调外部 Agent 的唯一契约面（七操作）。
// 底座任何组件需要认知时必须经本接口发起，不得绕过直接调用任何 LLM/Agent（I-6）。
type Port interface {
	Plan(ctx context.Context, env *Envelope) (*SubTasks, error)
	DecideStep(ctx context.Context, env *Envelope) (*ActionDecision, error)
	Relocate(ctx context.Context, env *Envelope) (*LocatorBundle, error)
	RepairSubflow(ctx context.Context, env *Envelope) (*ActionGraphPatch, error)
	Validate(ctx context.Context, env *Envelope) (*VerdictWithReason, error)
	AssistCrystallize(ctx context.Context, env *Envelope) (*NamingAndAssertions, error)
	Capabilities(ctx context.Context) (AgentCaps, error)
}

// AdapterType 是适配器接入形态（蓝图 10 §5 三类 + inbound 对称形态）。
type AdapterType string

const (
	AdapterMCPServerInbound AdapterType = "mcp-server-inbound"
	AdapterMCPClient        AdapterType = "mcp-client"
	AdapterOpenAICompatible AdapterType = "openai-compatible"
	AdapterCLI              AdapterType = "cli"
)

// AdapterTypes 是合法取值集合的单一真理之源，供配置校验消费。
var AdapterTypes = []AdapterType{
	AdapterMCPServerInbound, AdapterMCPClient, AdapterOpenAICompatible, AdapterCLI,
}

// SandboxIsolated 是 sandbox 字段当前唯一的合法非空取值；
// type: cli 未声明 isolated 时不得担任 detached 默认驱动（design 决策 5）。
const SandboxIsolated = "isolated"

// AdapterConfig 是单个适配器的装配配置（praxis.config cognition.adapters 条目）。
// Params 中的机密值只允许 %vault:...% 占位引用（I-5），由启动校验强制。
type AdapterConfig struct {
	Name    string
	Type    AdapterType
	Sandbox string
	Params  map[string]string
}

// TokenUsage 是适配器归一化上报的 token 用量（I-4 计量数据源）。
// 各字段必须非负；契约测试将其设为准入条款。
type TokenUsage struct {
	InputTokens  int64
	OutputTokens int64
}

func (u TokenUsage) Total() int64 { return u.InputTokens + u.OutputTokens }

// Result 是一次 Invoke 的归一化产出。
type Result struct {
	// Value 是六种返回类型之一的指针（与信封 return_schema 一致），
	// 由 ReturnValidator 校验；NeedsHuman 时可为 nil。
	Value any
	// NeedsHuman 标记本次请求转入人工升级路径（Human Escalation 适配器
	// 或护栏拦截产生）。
	NeedsHuman bool
	Escalation *EscalationEvent
	// Model 是实际使用的模型标识；token 只计外部 Agent 侧账目（I-4）。
	Model string
	Usage TokenUsage
}

// Adapter 是 Agent Driver Adapter 抽象接口：接收统一信封 → 翻译为具体
// Agent 调用形态 → 归一化返回并上报 token。超时/取消经 ctx 传递；
// 重试策略由路由器单点持有，适配器不得自行静默重试。
type Adapter interface {
	Configure(cfg AdapterConfig) error
	Probe(ctx context.Context) error
	Invoke(ctx context.Context, env *Envelope) (*Result, error)
	Capabilities() AgentCaps
	Close() error
}

// DriverRef 指定 detached 模式某类默认驱动（default_healer / default_explorer）：
// 适配器注册名 + 子 Agent 模型（缺省 DefaultModel）+ 该类请求的 token 预算。
type DriverRef struct {
	Adapter      string
	Model        string
	BudgetTokens int64
}

// AdapterRegistry 按配置名解析适配器实例（适配器是配置项而非代码依赖）。
type AdapterRegistry interface {
	Register(name string, a Adapter) error
	Resolve(name string) (Adapter, bool)
	Names() []string
}

// Router 是认知请求的路由与降级单点：attached（回发起 Agent）/
// detached（healer/explorer 默认驱动）/ 无驱动（human fallback）三分支，
// 含能力裁剪、写动作护栏、schema 校验与审计的编排。
type Router interface {
	Dispatch(ctx context.Context, env *Envelope) (*Result, error)
}

// Sanitizer 在信封交给适配器之前对多模态上下文脱敏（Port 层集中，I-5）：
// %vault:...% 占位不解析、凭据输入框 value 遮罩、机密不入文本通道。
type Sanitizer interface {
	Sanitize(mc *MultimodalContext) *MultimodalContext
}

// ReturnValidator 按 return_schema 校验适配器归一化返回；失败返回包装
// ErrSchemaViolation 的结构化错误，不做自由文本兜底（design 决策 2）。
type ReturnValidator interface {
	Validate(schema ReturnSchema, value any) error
}
