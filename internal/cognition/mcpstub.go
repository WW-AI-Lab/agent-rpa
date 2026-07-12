// mcpstub.go 是 inbound MCP server 的组件占位（骨架桩）。
//
// 定位（蓝图 10 §2 / spec「inbound MCP server 骨架桩仅提供接口占位」）：
// 适配面刻意对称——inbound（Agent 调底座，MCP Server）与 outbound
// （底座调 Agent，Cognition Port）。本变更冻结的是 outbound 契约；
// inbound 只需占住组件位置并提供 attached 路由所需的会话查询面
// （CallerSessionSource），完整 MCP 工具面（explore_task/run_skill 等）
// 与真实会话表属 M5 mcp-agent-interface。
//
// 因此本桩 MUST NOT 含任何 MCP 工具实现，也不监听任何网络端口：
// 提前实现会侵入 M5 范围，且让"骨架桩"失去可整体替换的边界。
package cognition

import (
	"context"

	"github.com/WW-AI-Lab/Agent-RPA/internal/daemon"
)

// MCPServerStub 是 inbound MCP server 的占位组件：实现 daemon.Component
// 以占住装配位置，实现 CallerSessionSource 以供路由器编译期依赖。
type MCPServerStub struct{}

var (
	_ daemon.Component    = (*MCPServerStub)(nil)
	_ CallerSessionSource = (*MCPServerStub)(nil)
)

// NewMCPServerStub 创建 inbound MCP server 骨架桩。
func NewMCPServerStub() *MCPServerStub { return &MCPServerStub{} }

func (s *MCPServerStub) Name() string { return "mcp-server" }

// Start 立即成功：桩没有监听器或后台任务可启动。
func (s *MCPServerStub) Start(ctx context.Context) error { return nil }

// Stop 立即成功：无资源可释放。
func (s *MCPServerStub) Stop(ctx context.Context) error { return nil }

// SessionForRun 恒返回未找到：桩没有会话表，等效"所有 Run 均无发起
// Agent 在场"，路由器因此总是走 detached/无驱动分支——这正是 M5 落地
// 前的正确语义（I-6：无 Agent 时 0 Token 路径不受影响）。
func (s *MCPServerStub) SessionForRun(runID string) (CallerSession, bool) {
	return CallerSession{}, false
}
