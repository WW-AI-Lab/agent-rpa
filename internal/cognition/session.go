// session.go 定义 attached 路由所需的会话标识约定（design 决策 6）。
// 类型归 inbound MCP 骨架桩拥有、由 M5 mcp-agent-interface 的实现填充；
// 本文件属 M0 冻结契约面，供路由器与 MCP 桩共同依赖。
package cognition

// CallerSession 表达"谁经 inbound 发起了 Run、其会话是否仍在场"。
// attached 路由据此把认知请求回给发起的那个 Agent（蓝图 10 §3）。
type CallerSession struct {
	// CallerID 是发起 Agent 的会话标识（M5 的 MCP server 实现负责填充）。
	CallerID string
	// AdapterName 是回调该 Agent 所用的适配器注册名。
	AdapterName string
	// Present 报告会话是否仍在场；false 时同一 Run 的认知需求按 detached 处理。
	Present bool
}

// CallerSessionSource 供路由器查询某 Run 的发起会话。
// inbound MCP 骨架桩提供空实现（无会话），M5 落地真实会话表。
type CallerSessionSource interface {
	SessionForRun(runID string) (CallerSession, bool)
}
