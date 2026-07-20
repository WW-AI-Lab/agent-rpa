package mcpserver

// perception_projection_test.go 证明 MCP 与 REST 只使用 callTool 的单一
// 映射：可信 PageState/candidate/diagnostic/provenance 成功结果，以及带
// run/session/snapshot 的失败信封，在两种传输包装下 JSON 语义完全相同。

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

func TestPerceptionProjectionMCPRESTGoldenEquivalent(t *testing.T) {
	reg := agenttools.NewRegistry()
	register := func(tool agenttools.Tool) {
		t.Helper()
		tool.Description = "perception projection golden"
		tool.InputSchema = map[string]any{"type": "object"}
		if err := reg.Register(tool); err != nil {
			t.Fatalf("Register(%s): %v", tool.Name, err)
		}
	}
	register(agenttools.Tool{Name: "golden_perception", Handler: func(context.Context, *agenttools.Call) (any, error) {
		return map[string]any{
			"page_state":      map[string]any{"status": "ready", "snapshot_id": "snap-9", "epoch": 9},
			"safe_candidates": []any{map[string]any{"ref": 17, "snapshot_id": "snap-9", "epoch": 9, "safety": "safe"}},
			"diagnostics":     []any{},
			"provenance":      []any{map[string]any{"field_path": "$.title", "ref": 17, "snapshot_id": "snap-9", "epoch": 9}},
			"token_cost":      0,
		}, nil
	}})
	register(agenttools.Tool{Name: "golden_blocked", Handler: func(context.Context, *agenttools.Call) (any, error) {
		return nil, &agenttools.ToolError{
			Code: agenttools.CodeNeedsHuman, RunID: "run-9", SessionID: "session-9",
			SnapshotID: "snap-9", Epoch: 9, Reason: "login_required",
			Details: []map[string]any{{
				"page_state":      map[string]any{"status": "blocked", "snapshot_id": "snap-9", "epoch": 9},
				"safe_candidates": []any{}, "diagnostics": []any{}, "token_cost": 0,
			}},
		}
	}})

	mcpClient := newLoopbackClient(t, New(testTableConfig(), reg))
	_, restServer := newRESTServer(t, reg)
	for _, tool := range []string{"golden_perception", "golden_blocked"} {
		t.Run(tool, func(t *testing.T) {
			mcpResult, err := mcpClient.CallTool(context.Background(), &mcp.CallToolParams{
				Name: tool, Arguments: map[string]any{"session": "session-9"},
			})
			if err != nil {
				t.Fatalf("MCP CallTool: %v", err)
			}
			mcpBody := decodeEnvelope(t, mcpResult)

			reqBody, _ := json.Marshal(map[string]any{"session": "session-9"})
			resp, err := http.Post(restServer.URL+"/api/tools/"+tool, "application/json", bytes.NewReader(reqBody))
			if err != nil {
				t.Fatalf("REST POST: %v", err)
			}
			defer resp.Body.Close()
			raw, _ := io.ReadAll(resp.Body)
			if resp.StatusCode != http.StatusOK {
				t.Fatalf("REST status=%d body=%s", resp.StatusCode, raw)
			}
			var restBody map[string]any
			if err := json.Unmarshal(raw, &restBody); err != nil {
				t.Fatalf("REST decode: %v", err)
			}
			if !reflect.DeepEqual(mcpBody, restBody) {
				t.Fatalf("MCP/REST 语义不等价\nMCP=%v\nREST=%v", mcpBody, restBody)
			}
		})
	}
}
