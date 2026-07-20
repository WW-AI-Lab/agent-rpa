package mcpserver

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"reflect"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/WW-AI-Lab/Agent-RPA/internal/agenttools"
)

// MCP 与 REST 必须消费同一动作信封映射；本测试对包含 epoch、副作用、完成状态
// 和 actual input path 的失败 outcome 做线格式 golden 对比。
func TestActionOutcomeMCPRESTGoldenEquivalent(t *testing.T) {
	reg := agenttools.NewRegistry()
	if err := reg.Register(agenttools.Tool{
		Name: "golden_action", Description: "action outcome golden",
		InputSchema: map[string]any{"type": "object"},
		Handler: func(context.Context, *agenttools.Call) (any, error) {
			return nil, &agenttools.ToolError{
				Code: agenttools.CodeActionStaleRef, ActionID: "act-stale-1",
				ExpectedEpoch: 3, ObservedEpoch: 4,
				TerminalState: "rejected", SideEffectState: "none",
				NavigationState: "not_started", StabilityState: "not_waited",
				PostconditionState: "not_requested", InputPath: "unknown",
				InputEventCount: 0, Retryable: true,
			}
		},
	}); err != nil {
		t.Fatal(err)
	}

	mcpClient := newLoopbackClient(t, New(testTableConfig(), reg))
	_, restServer := newRESTServer(t, reg)
	mcpResult, err := mcpClient.CallTool(context.Background(), &mcp.CallToolParams{Name: "golden_action"})
	if err != nil {
		t.Fatalf("MCP CallTool: %v", err)
	}
	mcpBody := decodeEnvelope(t, mcpResult)

	resp, err := http.Post(restServer.URL+"/api/tools/golden_action", "application/json", bytes.NewReader([]byte(`{}`)))
	if err != nil {
		t.Fatalf("REST POST: %v", err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(resp.Body)
	var restBody map[string]any
	if err := json.Unmarshal(raw, &restBody); err != nil {
		t.Fatalf("REST decode: %v (%s)", err, raw)
	}
	if !reflect.DeepEqual(mcpBody, restBody) {
		t.Fatalf("MCP/REST action outcome 不等价\nMCP=%v\nREST=%v", mcpBody, restBody)
	}
}
