// dispatch.go 是双面（MCP/REST）共享的工具调用管道（design D1/D8：单一
// 注册表 + 单一 dispatch 层，传输只做编解码）：入参机密守卫 → agenttools
// dispatch（携带会话归属回调）→ 统一错误信封映射。语义单源，两面行为一致。
package mcpserver

import (
	"context"

	"github.com/WW-AI-Lab/Agent-RPA/internal/agenttools"
)

// Response 是工具调用的统一线格式：ok=true 携带 result；ok=false 携带语义
// 信封 error。协议/参数错误不进本形状（由各传输面按协议 error 呈现）。
type Response struct {
	OK     bool       `json:"ok"`
	Result any        `json:"result,omitempty"`
	Error  *ErrorBody `json:"error,omitempty"`
}

// callTool 执行一次工具调用。sessionID 非空表示经在场 MCP 会话发起：
// 工具直接发起的 Run 经回调登记归属（attached 路由生效）；空串为程序化
// 调用，不登记（spec「程序化调用不登记归属」）。
// 返回 (response, nil) 或 (nil, 协议级错误)。
func (c *Component) callTool(ctx context.Context, tool string, args map[string]any, sessionID string) (*Response, error) {
	if verr := guardToolArgs(tool, args); verr != nil {
		// I-5：被拒入参不落任何日志/留痕——此路径上 args 不得被记录。
		return &Response{OK: false, Error: toErrorBody(verr)}, nil
	}

	call := &agenttools.Call{Tool: tool, Args: args}
	if sessionID != "" {
		sid := sessionID
		call.RegisterRun = func(runID string) { c.sessions.RegisterRun(runID, sid) }
		call.ReleaseRun = func(runID string) { c.sessions.ReleaseRun(runID) }
	}

	payload, err := c.tools.Dispatch(ctx, call)
	if err != nil {
		if body, ok := classifyError(err); ok {
			return &Response{OK: false, Error: body}, nil
		}
		return nil, err
	}
	return &Response{OK: true, Result: payload}, nil
}
