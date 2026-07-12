// mcptools_envelope_test.go 是统一错误与升级语义信封的契约测试
// （mcp-agent-interface tasks 7.6，spec「统一错误与升级语义信封」，
// design D8）：六语义码逐一触发，MCP 面与 REST 面同一用例集各跑一遍——
// 两面 JSON 语义等价、结构化字段（run_id/reason/from/to/cost）齐备、
// MCP 面 IsError=false（信封是业务状态不是协议错误）；另附协议错误的
// 双面行为分界（REST 5xx / MCP 协议 error 或 IsError）。
//
// 装配姿势：可编程 fake 工具注册表 + 真实组件 Start 于 loopback 随机端口，
// 同一监听同时服务 REST（/api/tools/*）与 MCP（/mcp）两面——两面消费同一
// 注册表与 dispatch 管道，正是被守护的"语义单源"形态。
package invariants

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"reflect"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/WW-AI-Lab/Agent-RPA/internal/agenttools"
	"github.com/WW-AI-Lab/Agent-RPA/internal/mcpserver"
)

// envelopeTriggerErrors 是六语义码 → 预置 ToolError 的触发表：结构化字段
// 按 spec 要求逐码配齐（NEEDS_HUMAN 附 reason、TIER_ESCALATED 附 from/to、
// BUDGET_EXCEEDED 附已耗用量，适用时携带 run_id）。
var envelopeTriggerErrors = map[string]*agenttools.ToolError{
	"SKILL_NOT_FOUND": {
		Code:    agenttools.CodeSkillNotFound,
		Message: "技能 orders@shop.example 不存在",
	},
	"SKILL_DEPRECATED": {
		Code:    agenttools.CodeSkillDeprecated,
		Message: "技能 orders@shop.example 已废弃",
	},
	"NEEDS_HUMAN": {
		Code:   agenttools.CodeNeedsHuman,
		RunID:  "run-1",
		Reason: "captcha",
	},
	"NEEDS_APPROVAL": {
		Code:    agenttools.CodeNeedsApproval,
		RunID:   "run-2",
		Message: "下单动作待人工审批",
	},
	"TIER_ESCALATED": {
		Code:  agenttools.CodeTierEscalated,
		RunID: "run-3",
		From:  "T1",
		To:    "T2",
	},
	"BUDGET_EXCEEDED": {
		Code:  agenttools.CodeBudgetExceeded,
		RunID: "run-4",
		Cost:  &agenttools.Cost{Tokens: 5000},
	},
}

// startEnvelopeComponent 装配可编程注册表（trigger 按 code 入参返回预置
// ToolError；boom 返回普通 error 走协议错误路径）并 Start 真实组件，
// 返回 REST base URL 与已连接的 MCP client 会话。
func startEnvelopeComponent(t *testing.T) (string, *mcp.ClientSession) {
	t.Helper()
	reg := agenttools.NewRegistry()
	if err := reg.Register(agenttools.Tool{
		Name:        "trigger",
		Description: "按 code 入参返回对应语义信封（契约测试用 fake）",
		InputSchema: map[string]any{"type": "object"},
		Handler: func(ctx context.Context, call *agenttools.Call) (any, error) {
			code, _ := call.Args["code"].(string)
			te, ok := envelopeTriggerErrors[code]
			if !ok {
				return nil, errors.New("envelope test: 未知 code " + code)
			}
			return nil, te
		},
	}); err != nil {
		t.Fatalf("Register trigger: %v", err)
	}
	if err := reg.Register(agenttools.Tool{
		Name:        "boom",
		Description: "恒返回普通 error（协议错误路径契约测试用 fake）",
		InputSchema: map[string]any{"type": "object"},
		Handler: func(ctx context.Context, call *agenttools.Call) (any, error) {
			return nil, errors.New("boom: 非信封协议级失败")
		},
	}); err != nil {
		t.Fatalf("Register boom: %v", err)
	}

	comp := mcpserver.New(mcpserver.Config{
		Enabled:     true,
		Listen:      "127.0.0.1:0",
		MaxSessions: 4,
		MaxRuns:     16,
		AdapterName: mcpserver.DefaultAdapterName,
	}, reg)
	if err := comp.Start(context.Background()); err != nil {
		t.Fatalf("Start: %v", err)
	}
	t.Cleanup(func() {
		// 先归还 http.DefaultClient 池中的空闲长连接（本测试与 SDK client
		// 共用 DefaultClient）：连接池 dial race 可能留下一条从未发过请求的
		// 连接，服务端视其为 StateNew，http.Server.Shutdown 对 StateNew 要
		// 等满 5s 才按空闲关闭——恰好耗尽 Stop 的 5s 预算造成假超时。
		http.DefaultClient.CloseIdleConnections()
		if err := comp.Stop(context.Background()); err != nil {
			t.Errorf("Stop: %v", err)
		}
	})
	base := "http://" + comp.Endpoint()

	client := mcp.NewClient(&mcp.Implementation{
		Name: "invariants-envelope-client", Version: "0.0.1",
	}, nil)
	cs, err := client.Connect(context.Background(),
		&mcp.StreamableClientTransport{Endpoint: base + "/mcp"}, nil)
	if err != nil {
		t.Fatalf("MCP client Connect: %v", err)
	}
	t.Cleanup(func() { _ = cs.Close() })
	return base, cs
}

// envelopeViaREST 经 REST 面调用工具并解回信封 JSON。
func envelopeViaREST(t *testing.T, baseURL, tool, code string) map[string]any {
	t.Helper()
	resp, err := http.Post(baseURL+"/api/tools/"+tool, "application/json",
		strings.NewReader(`{"code":"`+code+`"}`))
	if err != nil {
		t.Fatalf("POST /api/tools/%s: %v", tool, err)
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatalf("读取响应失败: %v", err)
	}
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("REST status = %d, want 200（信封是业务状态）\n%s", resp.StatusCode, raw)
	}
	var body map[string]any
	if err := json.Unmarshal(raw, &body); err != nil {
		t.Fatalf("REST 响应不是 JSON: %v\n%s", err, raw)
	}
	return body
}

// envelopeFromMCP 从 CallToolResult 解出信封 JSON：优先 StructuredContent，
// 缺席回退首个 TextContent；两处 JSON 若同时存在必须一致（同一编码产物）。
func envelopeFromMCP(t *testing.T, res *mcp.CallToolResult) map[string]any {
	t.Helper()
	var fromText map[string]any
	if len(res.Content) > 0 {
		text, ok := res.Content[0].(*mcp.TextContent)
		if !ok {
			t.Fatalf("Content[0] = %T, want *mcp.TextContent", res.Content[0])
		}
		if err := json.Unmarshal([]byte(text.Text), &fromText); err != nil {
			t.Fatalf("TextContent 不是 JSON: %v\n%s", err, text.Text)
		}
	}
	if res.StructuredContent == nil {
		if fromText == nil {
			t.Fatal("CallToolResult 既无 StructuredContent 也无 TextContent")
		}
		return fromText
	}
	raw, err := json.Marshal(res.StructuredContent)
	if err != nil {
		t.Fatalf("marshal StructuredContent: %v", err)
	}
	var fromStructured map[string]any
	if err := json.Unmarshal(raw, &fromStructured); err != nil {
		t.Fatalf("StructuredContent 不是 JSON 对象: %v\n%s", err, raw)
	}
	if fromText != nil && !reflect.DeepEqual(fromStructured, fromText) {
		t.Errorf("StructuredContent 与 TextContent 语义不一致:\n structured %v\n text %v",
			fromStructured, fromText)
	}
	return fromStructured
}

// envelopeError 从信封 JSON 取 error 字段对象。
func envelopeError(t *testing.T, body map[string]any) map[string]any {
	t.Helper()
	if body["ok"] != false {
		t.Fatalf("ok = %v, want false: %v", body["ok"], body)
	}
	errBody, ok := body["error"].(map[string]any)
	if !ok {
		t.Fatalf("error 字段缺失或非对象: %v", body)
	}
	return errBody
}

// TestEnvelopeSixCodesBothFacesConsistent：六语义码逐一经 REST 与 MCP 两面
// 触发——语义码/结构化字段逐码齐备、两面信封 JSON 语义等价（DeepEqual）、
// MCP 面 IsError=false（spec scenario「错误信封双面一致」+ design D8）。
func TestEnvelopeSixCodesBothFacesConsistent(t *testing.T) {
	base, cs := startEnvelopeComponent(t)
	ctx := context.Background()

	for code, want := range envelopeTriggerErrors {
		t.Run(code, func(t *testing.T) {
			fromREST := envelopeViaREST(t, base, "trigger", code)

			res, err := cs.CallTool(ctx, &mcp.CallToolParams{
				Name:      "trigger",
				Arguments: map[string]any{"code": code},
			})
			if err != nil {
				t.Fatalf("MCP CallTool: %v（信封必须作为正常返回）", err)
			}
			if res.IsError {
				t.Error("MCP 面 IsError = true：语义信封是业务状态，不得置协议错误位（design D8）")
			}
			fromMCP := envelopeFromMCP(t, res)

			// 双面语义等价：同一 dispatch 管道产物，整个信封 JSON 逐字段一致。
			if !reflect.DeepEqual(fromREST, fromMCP) {
				t.Errorf("双面信封不一致:\n REST %v\n MCP  %v", fromREST, fromMCP)
			}

			// 结构化字段齐备（对 REST 面断言即可——上面已证两面等价）。
			errBody := envelopeError(t, fromREST)
			if errBody["code"] != code {
				t.Errorf("error.code = %v, want %q", errBody["code"], code)
			}
			if want.RunID != "" && errBody["run_id"] != want.RunID {
				t.Errorf("error.run_id = %v, want %q", errBody["run_id"], want.RunID)
			}
			if want.Reason != "" && errBody["reason"] != want.Reason {
				t.Errorf("error.reason = %v, want %q", errBody["reason"], want.Reason)
			}
			if want.From != "" && errBody["from"] != want.From {
				t.Errorf("error.from = %v, want %q", errBody["from"], want.From)
			}
			if want.To != "" && errBody["to"] != want.To {
				t.Errorf("error.to = %v, want %q", errBody["to"], want.To)
			}
			if want.Message != "" && errBody["message"] != want.Message {
				t.Errorf("error.message = %v, want %q", errBody["message"], want.Message)
			}
			if want.Cost != nil {
				cost, ok := errBody["cost"].(map[string]any)
				if !ok || cost["tokens"] != float64(want.Cost.Tokens) {
					t.Errorf("error.cost = %v, want tokens=%d", errBody["cost"], want.Cost.Tokens)
				}
			}
		})
	}
}

// TestEnvelopeProtocolErrorBothFaces：handler 返回普通 error 时的双面分界
// ——REST 面 5xx 协议错误（非信封 200），MCP 面 CallTool 报错（协议 error
// 或 IsError，按 SDK 呈现），与信封路径显式区分（design D8）。
func TestEnvelopeProtocolErrorBothFaces(t *testing.T) {
	base, cs := startEnvelopeComponent(t)

	resp, err := http.Post(base+"/api/tools/boom", "application/json",
		strings.NewReader(`{}`))
	if err != nil {
		t.Fatalf("POST /api/tools/boom: %v", err)
	}
	raw, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode < 500 || resp.StatusCode >= 600 {
		t.Errorf("REST status = %d, want 5xx（普通 error 是协议错误不是信封）\n%s",
			resp.StatusCode, raw)
	}

	res, err := cs.CallTool(context.Background(), &mcp.CallToolParams{
		Name:      "boom",
		Arguments: map[string]any{},
	})
	if err == nil && (res == nil || !res.IsError) {
		t.Fatal("MCP 面普通 error 必须以协议错误呈现（CallTool 返回 err 或 IsError=true）")
	}
	if err != nil && !strings.Contains(err.Error(), "boom") {
		t.Errorf("MCP 协议错误应携带原始信息: %v", err)
	}
}
