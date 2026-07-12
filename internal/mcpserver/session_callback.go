// session_callback.go 让会话对象同时满足 outbound 双接口（mcp-agent-interface
// 任务 5.3，spec「会话对象满足 inbound 与 outbound 双接口」）：
// inbound 侧 cognition.CallerSessionSource（session.go，路由判在场）+
// outbound 侧 adapters.CallbackSessionSource（本文件，回调执行通道）。
//
// 接口定义权分属（design D5）：CallerSessionSource 归 M0 冻结，
// CallbackSessionSource 归 agent-driver-adapters——本文件只做实现，
// MUST NOT 变形任何一个。反向请求通道基于同一条 inbound MCP 会话；
// client 未声明 sampling 类能力时按"等价不在场"结构化降级（不阻塞不崩溃）。
package mcpserver

import (
	"context"
	"fmt"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/WW-AI-Lab/Agent-RPA/internal/cognition/adapters"
)

var _ adapters.CallbackSessionSource = (*SessionTable)(nil)

// SetCallback 为在场会话挂接反向请求通道句柄（MCP 协议面在会话建立/能力
// 协商后调用；句柄实现 SupportsCallback 报告 client 的 sampling 类能力）。
// 会话不存在时静默忽略（会话已关闭的窗口期竞态，安全侧偏移）。
func (t *SessionTable) SetCallback(sessionID string, cb adapters.CallbackSession) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if sess, ok := t.sessions[sessionID]; ok {
		sess.callback = cb
	}
}

// CallbackSessionForRun 实现 adapters.CallbackSessionSource：按 run_id 取
// 发起会话的反向通道句柄。Run 未登记/会话已关闭/会话无回调通道一律
// (nil, false)——Router 侧语义等价"会话不在场"，按既有降级路径处理。
func (t *SessionTable) CallbackSessionForRun(runID string) (adapters.CallbackSession, bool) {
	t.mu.Lock()
	defer t.mu.Unlock()
	sessionID, ok := t.runs[runID]
	if !ok {
		return nil, false
	}
	sess, ok := t.sessions[sessionID]
	if !ok || sess.callback == nil {
		return nil, false
	}
	return sess.callback, true
}

// defaultCallbackMaxTokens 是反向认知请求未携带预算时的 sampling 上限
// （CreateMessageParams.MaxTokens 必填，client 可自行少采样）。
const defaultCallbackMaxTokens = 4096

// serverSessionCallback 把 SDK 会话包装为 adapters.CallbackSession：
// server → client 的 sampling 类反向请求（design D3），基于同一条 inbound
// MCP 会话。SDK 类型封装在非导出符号内，不出导出面。
type serverSessionCallback struct {
	ss *mcp.ServerSession
}

var _ adapters.CallbackSession = (*serverSessionCallback)(nil)

// SupportsCallback 报告发起 client 是否在 initialize 能力协商中声明了
// sampling 能力；未声明时消费方（CursorCallbackAdapter）按"等价不在场"
// 结构化降级（spec「client 不支持反向请求时结构化降级」）。
func (s *serverSessionCallback) SupportsCallback() bool {
	params := s.ss.InitializeParams()
	return params != nil && params.Capabilities != nil && params.Capabilities.Sampling != nil
}

// Callback 经 ServerSession.CreateMessage 把认知请求交回发起 Agent。
// token 计数取会话侧实报值——CreateMessageResult 无用量通道，恒为 0
// （adapters 契约：未提供时为 0，不做本地估算，I-4）。
func (s *serverSessionCallback) Callback(ctx context.Context, req adapters.CallbackRequest) (*adapters.CallbackResponse, error) {
	maxTokens := req.BudgetTokens
	if maxTokens <= 0 {
		maxTokens = defaultCallbackMaxTokens
	}
	res, err := s.ss.CreateMessage(ctx, &mcp.CreateMessageParams{
		MaxTokens: maxTokens,
		Messages: []*mcp.SamplingMessage{{
			Role:    "user",
			Content: &mcp.TextContent{Text: req.Prompt},
		}},
	})
	if err != nil {
		return nil, fmt.Errorf("mcpserver: 反向认知请求失败: %w", err)
	}
	text, ok := res.Content.(*mcp.TextContent)
	if !ok || text == nil {
		return nil, fmt.Errorf("mcpserver: 反向认知返回不是文本内容（%T）", res.Content)
	}
	return &adapters.CallbackResponse{Text: text.Text, Model: res.Model}, nil
}
