// server.go 实现 MCP 协议面（mcp-agent-interface 任务 2.1，design D2/D3/D9）：
// 基于官方 MCP Go SDK 的 streamable HTTP server——tools/list 从 agenttools
// 注册表产出工具元数据、tools/call 转发共享 dispatch 管道、MCP 会话生命
// 周期登记/注销会话表、取消经 ctx 传播。SDK 类型封装包内，不出导出面。
package mcpserver

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"sync"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// mcpImplName 是 initialize 应答中的服务器 Implementation 标识。
const (
	mcpImplName    = "praxis"
	mcpImplVersion = "0.1.0"
	mcpPath        = "/mcp"
)

// mountMCP 把 MCP 协议端点挂载到组件监听 mux（路径 /mcp）。
// SDK 的 streamable HTTP handler 承载协议状态机（initialize/tools/list/
// tools/call/取消通知），本层只做注册表 → SDK 工具的元数据映射与会话
// 生命周期接线。
func (c *Component) mountMCP(mux *http.ServeMux) error {
	srv, err := c.newMCPServer()
	if err != nil {
		return err
	}
	handler := mcp.NewStreamableHTTPHandler(
		func(*http.Request) *mcp.Server { return srv },
		&mcp.StreamableHTTPOptions{Logger: c.logger},
	)
	mux.Handle(mcpPath, handler)
	return nil
}

// newMCPServer 构造 SDK server：注册表全部工具经底层 AddTool 注册（入参是
// 运行期动态 map，泛型 AddTool 无益；schema 校验归 agenttools handler 与
// 机密守卫，见 dispatch.go）。
func (c *Component) newMCPServer() (*mcp.Server, error) {
	binder := &sessionBinder{
		table: c.sessions,
		bound: make(map[string]bool),
	}
	srv := mcp.NewServer(
		&mcp.Implementation{Name: mcpImplName, Version: mcpImplVersion},
		&mcp.ServerOptions{
			Logger: c.logger,
			// 会话建立钩子：client 发 notifications/initialized 时登记会话表。
			// 容量满时这里无法拒绝（通知无应答），留给 tools/call 的惰性登记
			// 路径按协议错误拒绝该调用。
			InitializedHandler: func(_ context.Context, req *mcp.InitializedRequest) {
				if _, err := binder.ensure(req.Session); err != nil {
					c.logger.Warn("mcp-server 会话登记被拒",
						"component", c.Name(), "error", err)
				}
			},
		},
	)
	for _, t := range c.tools.Tools() {
		schema := any(t.InputSchema)
		if schema == nil {
			// SDK AddTool 要求非 nil 且 type=object 的 schema；注册表条目
			// 未带 schema 时以"任意对象"兜底，保证清单形状稳定。
			schema = map[string]any{"type": "object"}
		}
		tool := &mcp.Tool{
			Name:        t.Name,
			Description: t.Description,
			InputSchema: schema,
		}
		name := t.Name
		srv.AddTool(tool, func(ctx context.Context, req *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
			return c.handleToolCall(ctx, name, req, binder)
		})
	}
	return srv, nil
}

// handleToolCall 是全部工具共用的 SDK handler：解码入参 → 会话登记（惰性
// 兜底）→ 共享 dispatch 管道 → 统一线格式。取消传播由 SDK 承载（MCP
// notifications/cancelled → ctx cancel），本层只透传 ctx。
func (c *Component) handleToolCall(ctx context.Context, tool string, req *mcp.CallToolRequest, binder *sessionBinder) (*mcp.CallToolResult, error) {
	var args map[string]any
	if len(req.Params.Arguments) > 0 {
		if err := json.Unmarshal(req.Params.Arguments, &args); err != nil {
			return nil, fmt.Errorf("mcpserver: 工具 %q 入参必须是 JSON 对象: %w", tool, err)
		}
	}
	sessionID, err := binder.ensure(req.Session)
	if err != nil {
		// 会话容量满：按协议错误拒绝该调用（client 可稍后重试）。
		return nil, err
	}
	resp, err := c.callTool(ctx, tool, args, sessionID)
	if err != nil {
		// 协议/参数错误：交 SDK 转 JSON-RPC error。
		return nil, err
	}
	return toCallToolResult(resp)
}

// toCallToolResult 把统一线格式编为 SDK 返回。语义信封（resp.OK == false）
// 是业务状态不是协议错误（design D8）：IsError 恒为 false，Agent 从 payload
// 的 ok/error 字段编程消费语义码。
func toCallToolResult(resp *Response) (*mcp.CallToolResult, error) {
	data, err := json.Marshal(resp)
	if err != nil {
		return nil, fmt.Errorf("mcpserver: 序列化工具返回失败: %w", err)
	}
	return &mcp.CallToolResult{
		Content:           []mcp.Content{&mcp.TextContent{Text: string(data)}},
		StructuredContent: json.RawMessage(data),
	}, nil
}

// sessionBinder 把 SDK 会话生命周期接线到会话表：登记走双路径（initialized
// 通知钩子 + tools/call 惰性兜底，幂等），注销靠每会话一个 goroutine 等
// ServerSession.Wait 返回（client 关闭/DELETE/server 停止均触发）。
// bound 只为幂等去重——会话表本体（含容量判定）始终归 SessionTable。
type sessionBinder struct {
	mu    sync.Mutex
	table *SessionTable
	bound map[string]bool
}

// ensure 幂等登记一条 SDK 会话，返回其 sessionID。无会话标识的传输（如
// stdio/in-memory）返回空串——该路径按程序化调用处理，不登记归属。
func (b *sessionBinder) ensure(ss *mcp.ServerSession) (string, error) {
	if ss == nil {
		return "", nil
	}
	id := ss.ID()
	if id == "" {
		return "", nil
	}
	b.mu.Lock()
	if b.bound[id] {
		b.mu.Unlock()
		return id, nil
	}
	if err := b.table.AddSession(id, callerIDFor(ss, id)); err != nil {
		b.mu.Unlock()
		return "", err
	}
	b.bound[id] = true
	b.mu.Unlock()

	// outbound 双接口接线（tasks 5.3）：同一条 inbound 会话即反向请求通道
	// ——挂接 sampling 包装句柄，能力协商结果经 SupportsCallback 呈现。
	b.table.SetCallback(id, &serverSessionCallback{ss: ss})

	go func() {
		_ = ss.Wait()
		b.release(id)
	}()
	return id, nil
}

// serverSessionCallback 的实现见 session_callback.go（会话对象的 outbound
// 双接口半边，tasks 5.3）。

// release 注销会话（连带清理其全部 Run 归属，见 SessionTable.RemoveSession）。
func (b *sessionBinder) release(id string) {
	b.mu.Lock()
	delete(b.bound, id)
	b.mu.Unlock()
	b.table.RemoveSession(id)
}

// callerIDFor 拼接会话的 CallerID：client Implementation 名 + 会话标识，
// 供 attached 路由与审计辨识发起 Agent。
func callerIDFor(ss *mcp.ServerSession, id string) string {
	if params := ss.InitializeParams(); params != nil && params.ClientInfo != nil && params.ClientInfo.Name != "" {
		return params.ClientInfo.Name + "/" + id
	}
	return id
}
