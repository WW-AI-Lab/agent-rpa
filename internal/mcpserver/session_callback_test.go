package mcpserver

// 反向请求通道闭环测试（tasks 5.3 完成标准：fake client 能力协商用例）——
// streamable HTTP 回环下，声明 sampling 能力的 client 发起工具调用登记 Run，
// 随后经 CallbackSessionForRun 取同一条 inbound 会话的通道句柄完成
// server → client 反向认知请求；未声明能力的 client 结构化降级。

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/WW-AI-Lab/Agent-RPA/internal/agenttools"
	"github.com/WW-AI-Lab/Agent-RPA/internal/cognition/adapters"
)

// newCallbackLoop 起一个带"登记 Run 的 fake 工具"的 MCP server 回环，
// 返回连接好的 client session 与组件。
func newCallbackLoop(t *testing.T, opts *mcp.ClientOptions) (*Component, *mcp.ClientSession) {
	t.Helper()
	reg := agenttools.NewRegistry()
	if err := reg.Register(agenttools.Tool{
		Name:        "start_run",
		Description: "登记一个 fake Run",
		InputSchema: map[string]any{"type": "object"},
		Handler: func(ctx context.Context, call *agenttools.Call) (any, error) {
			if call.RegisterRun != nil {
				call.RegisterRun("run-cb")
			}
			return map[string]any{"run_id": "run-cb"}, nil
		},
	}); err != nil {
		t.Fatalf("Register: %v", err)
	}

	comp := New(Config{Enabled: true, Listen: "127.0.0.1:0",
		MaxSessions: 4, MaxRuns: 8, AdapterName: DefaultAdapterName}, reg)
	mux := http.NewServeMux()
	if err := comp.mountMCP(mux); err != nil {
		t.Fatalf("mountMCP: %v", err)
	}
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)

	client := mcp.NewClient(&mcp.Implementation{Name: "fake-cursor", Version: "1.0"}, opts)
	session, err := client.Connect(context.Background(),
		&mcp.StreamableClientTransport{Endpoint: srv.URL + mcpPath}, nil)
	if err != nil {
		t.Fatalf("Connect: %v", err)
	}
	t.Cleanup(func() { _ = session.Close() })
	return comp, session
}

// Scenario: 声明 sampling 能力的 client——工具调用登记 Run 后，同一条
// inbound 会话可完成 server → client 反向认知请求闭环。
func TestCallbackLoopWithSamplingCapability(t *testing.T) {
	comp, session := newCallbackLoop(t, &mcp.ClientOptions{
		// 设置 CreateMessageHandler 即自动声明 sampling 能力。
		CreateMessageHandler: func(ctx context.Context, req *mcp.CreateMessageRequest) (*mcp.CreateMessageResult, error) {
			return &mcp.CreateMessageResult{
				Content: &mcp.TextContent{Text: `{"pass": true, "reason": "fake agent verdict"}`},
				Model:   "fake-model",
				Role:    "assistant",
			}, nil
		},
	})

	if _, err := session.CallTool(context.Background(), &mcp.CallToolParams{
		Name: "start_run", Arguments: map[string]any{},
	}); err != nil {
		t.Fatalf("CallTool: %v", err)
	}

	cb, ok := comp.Sessions().CallbackSessionForRun("run-cb")
	if !ok {
		t.Fatal("在场会话的 Run 必须能取得反向通道句柄")
	}
	if !cb.SupportsCallback() {
		t.Fatal("client 已声明 sampling 能力，SupportsCallback 应为 true")
	}
	resp, err := cb.Callback(context.Background(), adapters.CallbackRequest{
		Prompt: "validate goal", BudgetTokens: 128,
	})
	if err != nil {
		t.Fatalf("Callback: %v", err)
	}
	if resp.Text == "" || resp.Model != "fake-model" {
		t.Errorf("回调应答 = %+v，文本/模型丢失", resp)
	}
}

// Scenario: 未声明 sampling 能力的 client——通道句柄可取得但能力协商为
// 否，消费方按"等价不在场"结构化降级（不阻塞不崩溃）。
func TestCallbackDegradesWhenClientLacksSampling(t *testing.T) {
	comp, session := newCallbackLoop(t, nil)

	if _, err := session.CallTool(context.Background(), &mcp.CallToolParams{
		Name: "start_run", Arguments: map[string]any{},
	}); err != nil {
		t.Fatalf("CallTool: %v", err)
	}

	cb, ok := comp.Sessions().CallbackSessionForRun("run-cb")
	if !ok {
		t.Fatal("在场会话应有通道句柄（能力与否经 SupportsCallback 呈现）")
	}
	if cb.SupportsCallback() {
		t.Error("client 未声明 sampling 能力，SupportsCallback 必须为 false（等价不在场）")
	}
}
