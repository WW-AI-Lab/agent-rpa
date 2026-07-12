// registry.go 定义工具注册表：工具名/语义描述/入参 JSON schema/handler 的
// 单一注册结构（mcp-agent-interface 任务 1.1，spec「工具注册单一入口与可
// 发现性」）。MCP 协议面与本地 REST 面消费同一注册表（design D1 语义单源）；
// 本包零 MCP SDK import、零驱动库 import（I-1，静态校验守护）。
package agenttools

import (
	"context"
	"fmt"
	"sort"
	"sync"
)

// Call 是一次工具调用的输入。RegisterRun/ReleaseRun 由 mcpserver 按发起会话
// 注入（在场会话的 Run 归属登记）；REST/程序化调用为 nil ——该 Run 不登记
// 归属，认知按 detached 处理（spec「真实会话表与 attached 在场性」）。
type Call struct {
	Tool string
	Args map[string]any

	// RegisterRun 在工具直接发起一个 Run 后立即回调（Run 创建后、任何认知
	// 请求发生前），使 attached 路由自 Run 起点生效。
	RegisterRun func(runID string)
	// ReleaseRun 在该 Run 到达终态（或会话语义结束）后回调，供会话表清理。
	ReleaseRun func(runID string)
}

// registerRun 安全触发归属登记（回调缺席 = 程序化调用，不登记）。
func (c *Call) registerRun(runID string) {
	if c != nil && c.RegisterRun != nil {
		c.RegisterRun(runID)
	}
}

// releaseRun 安全触发归属清理。
func (c *Call) releaseRun(runID string) {
	if c != nil && c.ReleaseRun != nil {
		c.ReleaseRun(runID)
	}
}

// Handler 是工具语义实现。返回值约定（design D8）：
//   - (payload, nil)：业务成功，payload 序列化进 result；
//   - (nil, *ToolError)：结构化业务状态/升级语义，经信封映射层进 payload；
//   - (nil, 其他 error)：协议/参数错误，由传输面按协议 error 呈现。
type Handler func(ctx context.Context, call *Call) (any, error)

// Tool 是单个工具的注册条目：元数据对 Agent 可发现（tools/list 与 REST 清单
// 的数据源），handler 是语义单源。
type Tool struct {
	Name        string
	Description string
	// InputSchema 是入参 JSON schema（map 形态，两面共享）。
	InputSchema map[string]any
	Handler     Handler
}

// Registry 是工具注册单一入口。注册期集中在装配阶段，运行期只读；
// 加锁保守护多面并发 Dispatch 的内存可见性。
type Registry struct {
	mu    sync.RWMutex
	tools map[string]Tool
}

// NewRegistry 构造空注册表。
func NewRegistry() *Registry {
	return &Registry{tools: make(map[string]Tool)}
}

// Register 注册一个工具；重名/缺 handler 是装配期编程错误，直接报错。
func (r *Registry) Register(t Tool) error {
	if t.Name == "" || t.Handler == nil {
		return fmt.Errorf("agenttools: 工具注册缺少 name 或 handler")
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if _, dup := r.tools[t.Name]; dup {
		return fmt.Errorf("agenttools: 工具 %q 重复注册", t.Name)
	}
	r.tools[t.Name] = t
	return nil
}

// Tools 返回全部工具元数据，按工具名升序（清单产出确定性）。
func (r *Registry) Tools() []Tool {
	r.mu.RLock()
	defer r.mu.RUnlock()
	out := make([]Tool, 0, len(r.tools))
	for _, t := range r.tools {
		out = append(out, t)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

// ErrUnknownTool 让传输面把"工具不存在"归入协议错误类别。
type ErrUnknownTool struct{ Name string }

func (e *ErrUnknownTool) Error() string {
	return fmt.Sprintf("agenttools: 工具 %q 未注册", e.Name)
}

// Dispatch 是双面共享的调用入口：按名查找并执行 handler，超时/取消经 ctx
// 原样传播（design：MCP cancel → ctx cancel → 底层 Run 收尾语义）。
func (r *Registry) Dispatch(ctx context.Context, call *Call) (any, error) {
	r.mu.RLock()
	t, ok := r.tools[call.Tool]
	r.mu.RUnlock()
	if !ok {
		return nil, &ErrUnknownTool{Name: call.Tool}
	}
	return t.Handler(ctx, call)
}

// Deps 聚合全部工具语义的依赖接缝（ports.go）；fake 先行、真实实现由
// daemon 装配注入（design「接口边界」）。
type Deps struct {
	// Explore 是 explore 原语访问面（低层工具与 explore_task 泵消费）。
	Explore ExploreService
	// Skills 是 skill-registry 只读面（检索/查看/校验消费）。
	Skills SkillCatalog
	// Runs 是 orchestration 的 run_skill 发起面（gate 5.1a 前 fake）。
	Runs ReplayLauncher
	// Approvals 是 orchestration 的审批处置面（gate 5.1a 前 fake）。
	Approvals ApprovalService
	// Batch 是 batch-parameter-template 能力面（gate 5.1b 前 fake）。
	Batch BatchService
	// Router 是 Cognition Port 路由器：工具面唯一消费点是 explore_task 泵
	// （I-4/I-6，静态校验守护）。
	Router CognitionRouter
}

// NewToolset 构造完整的 13 工具注册表（蓝图 06 §2 清单）。
// 依赖缺席（nil 接缝）的工具仍注册——调用时返回结构化 UNAVAILABLE，
// 保证工具清单形状稳定且失败诚实（I-6）。
func NewToolset(deps Deps) (*Registry, error) {
	reg := NewRegistry()
	for _, register := range []func(*Registry, Deps) error{
		registerSearchTools,
		registerRunSkill,
		registerExploreTask,
		registerBatchTools,
		registerSessionTools,
		registerPrimitives,
		registerApprove,
	} {
		if err := register(reg, deps); err != nil {
			return nil, err
		}
	}
	return reg, nil
}
