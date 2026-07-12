package mcpserver

// MCP 协议面回环测试（mcp-agent-interface 任务 2.1 完成标准：枚举 13 工具、
// 调用 fake 工具、取消传播；另加经 MCP 会话的 Run 归属登记接线）。
// 用 httptest.Server + streamable HTTP client transport 做 in-proc 回环
// ——与 daemon 真实传输形态一致（design D3），且带真实 Mcp-Session-Id
// （in-memory transport 的会话标识为空，无法覆盖会话表接线）。

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/WW-AI-Lab/Agent-RPA/internal/agenttools"
)

// wantToolNames 是蓝图 06 §2 的 13 工具清单。
var wantToolNames = []string{
	"explore_task", "run_skill", "search_skills", "get_skill", "diff_skill",
	"generate_template", "run_batch", "open_session", "close_session",
	"observe", "act", "extract", "approve",
}

// newLoopbackClient 把组件的 MCP 面挂上 httptest 并连回一个 streamable
// HTTP client 会话（回环）。
func newLoopbackClient(t *testing.T, comp *Component) *mcp.ClientSession {
	t.Helper()
	mux := http.NewServeMux()
	if err := comp.mountMCP(mux); err != nil {
		t.Fatalf("mountMCP: %v", err)
	}
	ts := httptest.NewServer(mux)
	t.Cleanup(ts.Close)

	client := mcp.NewClient(&mcp.Implementation{Name: "praxis-test-client", Version: "0.0.1"}, nil)
	cs, err := client.Connect(context.Background(), &mcp.StreamableClientTransport{
		Endpoint: ts.URL + "/mcp",
	}, nil)
	if err != nil {
		t.Fatalf("client Connect: %v", err)
	}
	t.Cleanup(func() { _ = cs.Close() })
	return cs
}

// newFakeToolComponent 构造带若干 fake 工具的组件（Register 直接进注册表，
// 不经 NewToolset）。
func newFakeToolComponent(t *testing.T, tools ...agenttools.Tool) *Component {
	t.Helper()
	reg := agenttools.NewRegistry()
	for _, tool := range tools {
		if tool.InputSchema == nil {
			tool.InputSchema = map[string]any{"type": "object"}
		}
		if tool.Description == "" {
			tool.Description = "fake tool for test"
		}
		if err := reg.Register(tool); err != nil {
			t.Fatalf("Register %q: %v", tool.Name, err)
		}
	}
	return New(testTableConfig(), reg)
}

// decodeEnvelope 从 CallToolResult 的 TextContent 解出统一线格式。
func decodeEnvelope(t *testing.T, res *mcp.CallToolResult) map[string]any {
	t.Helper()
	if len(res.Content) == 0 {
		t.Fatal("CallToolResult.Content 为空")
	}
	text, ok := res.Content[0].(*mcp.TextContent)
	if !ok {
		t.Fatalf("Content[0] = %T, want *mcp.TextContent", res.Content[0])
	}
	var body map[string]any
	if err := json.Unmarshal([]byte(text.Text), &body); err != nil {
		t.Fatalf("返回体不是 JSON: %v\n%s", err, text.Text)
	}
	return body
}

// Scenario: 工具清单对 Agent 可发现——真实注册表（deps 全空）经 tools/list
// 枚举出正好 13 个工具，名字集合与蓝图清单一致，每个含非空 description
// 与 type=object 的 input schema。
func TestMCPListToolsThirteen(t *testing.T) {
	reg, err := agenttools.NewToolset(agenttools.Deps{})
	if err != nil {
		t.Fatalf("NewToolset: %v", err)
	}
	cs := newLoopbackClient(t, New(testTableConfig(), reg))

	res, err := cs.ListTools(context.Background(), nil)
	if err != nil {
		t.Fatalf("ListTools: %v", err)
	}
	if len(res.Tools) != 13 {
		t.Fatalf("工具数 = %d, want 13", len(res.Tools))
	}
	got := make(map[string]bool, len(res.Tools))
	for _, tool := range res.Tools {
		got[tool.Name] = true
		if tool.Description == "" {
			t.Errorf("工具 %q 缺语义描述", tool.Name)
		}
		schema, ok := tool.InputSchema.(map[string]any)
		if !ok || len(schema) == 0 {
			t.Errorf("工具 %q 缺 input schema（got %T）", tool.Name, tool.InputSchema)
			continue
		}
		if schema["type"] != "object" {
			t.Errorf("工具 %q schema type = %v, want object", tool.Name, schema["type"])
		}
	}
	for _, name := range wantToolNames {
		if !got[name] {
			t.Errorf("清单缺少工具 %q", name)
		}
	}
}

// Scenario: 调用 fake 工具的三条返回路径——业务成功 {"ok":true,"result":...}；
// 语义信封（ToolError）作为正常返回（IsError=false）承载语义码（design D8）；
// 普通 error 走协议错误（client 侧 CallTool 报错或 IsError=true）。
func TestMCPCallToolPaths(t *testing.T) {
	comp := newFakeToolComponent(t,
		agenttools.Tool{
			Name: "echo",
			Handler: func(ctx context.Context, call *agenttools.Call) (any, error) {
				return map[string]any{"echo": call.Args["msg"]}, nil
			},
		},
		agenttools.Tool{
			Name: "missing_skill",
			Handler: func(ctx context.Context, call *agenttools.Call) (any, error) {
				return nil, agenttools.Errf(agenttools.CodeSkillNotFound, "x")
			},
		},
		agenttools.Tool{
			Name: "broken",
			Handler: func(ctx context.Context, call *agenttools.Call) (any, error) {
				return nil, errors.New("boom: 协议级失败")
			},
		},
	)
	cs := newLoopbackClient(t, comp)
	ctx := context.Background()

	t.Run("业务成功", func(t *testing.T) {
		res, err := cs.CallTool(ctx, &mcp.CallToolParams{
			Name:      "echo",
			Arguments: map[string]any{"msg": "hello"},
		})
		if err != nil {
			t.Fatalf("CallTool: %v", err)
		}
		if res.IsError {
			t.Fatal("业务成功不得置 IsError")
		}
		body := decodeEnvelope(t, res)
		if body["ok"] != true {
			t.Errorf("ok = %v, want true", body["ok"])
		}
		result, _ := body["result"].(map[string]any)
		if result == nil || result["echo"] != "hello" {
			t.Errorf("result = %v, want {\"echo\":\"hello\"}", body["result"])
		}
	})

	t.Run("语义信封非协议错误", func(t *testing.T) {
		res, err := cs.CallTool(ctx, &mcp.CallToolParams{Name: "missing_skill"})
		if err != nil {
			t.Fatalf("语义信封必须作为正常返回: %v", err)
		}
		if res.IsError {
			t.Error("语义信封是业务状态，IsError 必须为 false（design D8）")
		}
		text, ok := res.Content[0].(*mcp.TextContent)
		if !ok {
			t.Fatalf("Content[0] = %T", res.Content[0])
		}
		if !strings.Contains(text.Text, `"code":"SKILL_NOT_FOUND"`) {
			t.Errorf("返回体缺语义码: %s", text.Text)
		}
		body := decodeEnvelope(t, res)
		if body["ok"] != false {
			t.Errorf("ok = %v, want false", body["ok"])
		}
	})

	t.Run("协议错误", func(t *testing.T) {
		res, err := cs.CallTool(ctx, &mcp.CallToolParams{Name: "broken"})
		if err == nil && (res == nil || !res.IsError) {
			t.Fatal("普通 error 必须以协议错误呈现（CallTool 返回 err 或 IsError）")
		}
		if err != nil && !strings.Contains(err.Error(), "boom") {
			t.Errorf("协议错误应携带原始信息: %v", err)
		}
	})

	t.Run("未注册工具协议错误", func(t *testing.T) {
		if _, err := cs.CallTool(ctx, &mcp.CallToolParams{Name: "no_such_tool"}); err == nil {
			t.Fatal("未注册工具必须报协议错误")
		}
	})
}

// Scenario: 取消传播——client 侧 cancel 经 MCP notifications/cancelled 由
// SDK 映射为 handler ctx cancel（design D9，本层零额外实现）。
func TestMCPCancelPropagation(t *testing.T) {
	entered := make(chan struct{})
	canceled := make(chan struct{})
	comp := newFakeToolComponent(t, agenttools.Tool{
		Name: "block",
		Handler: func(ctx context.Context, call *agenttools.Call) (any, error) {
			close(entered)
			<-ctx.Done()
			close(canceled)
			return nil, ctx.Err()
		},
	})
	cs := newLoopbackClient(t, comp)

	callCtx, cancel := context.WithCancel(context.Background())
	defer cancel()
	callDone := make(chan error, 1)
	go func() {
		_, err := cs.CallTool(callCtx, &mcp.CallToolParams{Name: "block"})
		callDone <- err
	}()

	select {
	case <-entered:
	case <-time.After(5 * time.Second):
		t.Fatal("handler 未在期限内进入")
	}
	cancel()

	select {
	case <-canceled:
	case <-time.After(5 * time.Second):
		t.Fatal("cancel 未在期限内传播到 handler ctx")
	}
	select {
	case err := <-callDone:
		if err == nil {
			t.Error("被取消的 CallTool 应返回错误")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("CallTool 未在期限内返回")
	}
}

// Scenario: 经 MCP 会话调用会创建 Run 的工具——dispatch 注入的 RegisterRun
// 回调把 run_id 归属到发起会话（在场可查得），client 关闭会话后连带清理
// （回落 detached）。同时覆盖会话登记路径（initialized 钩子/惰性兜底）。
func TestMCPSessionRunAttribution(t *testing.T) {
	comp := newFakeToolComponent(t, agenttools.Tool{
		Name: "make_run",
		Handler: func(ctx context.Context, call *agenttools.Call) (any, error) {
			call.RegisterRun("run-x")
			return map[string]any{"run_id": "run-x"}, nil
		},
	})
	cs := newLoopbackClient(t, comp)

	res, err := cs.CallTool(context.Background(), &mcp.CallToolParams{Name: "make_run"})
	if err != nil {
		t.Fatalf("CallTool: %v", err)
	}
	if res.IsError {
		t.Fatalf("make_run 失败: %+v", res)
	}

	sess, ok := comp.Sessions().SessionForRun("run-x")
	if !ok {
		t.Fatal("经 MCP 会话发起的 Run 必须查得归属")
	}
	if !sess.Present {
		t.Error("Present = false, want true")
	}
	if sess.AdapterName != DefaultAdapterName {
		t.Errorf("AdapterName = %q, want %q", sess.AdapterName, DefaultAdapterName)
	}
	if !strings.HasPrefix(sess.CallerID, "praxis-test-client/") {
		t.Errorf("CallerID = %q, want 前缀 praxis-test-client/", sess.CallerID)
	}
	if sessions, runs := comp.Sessions().Counts(); sessions != 1 || runs != 1 {
		t.Errorf("Counts = (%d, %d), want (1, 1)", sessions, runs)
	}

	// 会话关闭 → 注销 + 连带清理 Run 归属（Wait goroutine 异步触发，轮询）。
	if err := cs.Close(); err != nil {
		t.Fatalf("client Close: %v", err)
	}
	deadline := time.Now().Add(5 * time.Second)
	for {
		if _, ok := comp.Sessions().SessionForRun("run-x"); !ok {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("会话关闭后 Run 归属未在期限内清理")
		}
		time.Sleep(10 * time.Millisecond)
	}
}
