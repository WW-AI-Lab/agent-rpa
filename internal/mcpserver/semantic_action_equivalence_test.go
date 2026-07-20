package mcpserver

// semantic_action_equivalence_test.go 只验证 inbound 传输契约：MCP 与 REST
// 必须把同一组语义动作参数原样交给 Registry 的同一个 handler，并把 handler
// 已经产出的 ActionOutcome/ToolError 信封等价编码。本层不实现第二套 intent
// 或 outcome mapper；动作语义归 agenttools/orchestrator。

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"sync"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/WW-AI-Lab/Agent-RPA/internal/agenttools"
)

type semanticTransportHarness struct {
	mcp  *mcp.ClientSession
	base string
}

func newSemanticTransportHarness(t *testing.T, logger *slog.Logger, reg *agenttools.Registry) *semanticTransportHarness {
	t.Helper()
	comp := New(testTableConfig(), reg, WithLogger(logger))
	mux := http.NewServeMux()
	if err := comp.mountMCP(mux); err != nil {
		t.Fatalf("mountMCP: %v", err)
	}
	comp.mountREST(mux)
	server := httptest.NewServer(mux)
	t.Cleanup(server.Close)

	client := mcp.NewClient(
		&mcp.Implementation{Name: "semantic-action-test", Version: "0.0.1"}, nil,
	)
	session, err := client.Connect(context.Background(), &mcp.StreamableClientTransport{
		Endpoint: server.URL + mcpPath,
	}, nil)
	if err != nil {
		t.Fatalf("MCP connect: %v", err)
	}
	t.Cleanup(func() { _ = session.Close() })
	return &semanticTransportHarness{mcp: session, base: server.URL}
}

func (h *semanticTransportHarness) callBoth(t *testing.T, tool string, args map[string]any) (map[string]any, map[string]any) {
	t.Helper()
	mcpResult, err := h.mcp.CallTool(context.Background(), &mcp.CallToolParams{
		Name: tool, Arguments: args,
	})
	if err != nil {
		t.Fatalf("MCP CallTool(%s): %v", tool, err)
	}
	mcpBody := decodeEnvelope(t, mcpResult)

	rawArgs, err := json.Marshal(args)
	if err != nil {
		t.Fatalf("marshal REST args: %v", err)
	}
	resp, err := http.Post(h.base+"/api/tools/"+tool, "application/json", bytes.NewReader(rawArgs))
	if err != nil {
		t.Fatalf("REST POST(%s): %v", tool, err)
	}
	defer resp.Body.Close()
	rawBody, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatalf("read REST response: %v", err)
	}
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("REST POST(%s) status=%d body=%s", tool, resp.StatusCode, rawBody)
	}
	var restBody map[string]any
	if err := json.Unmarshal(rawBody, &restBody); err != nil {
		t.Fatalf("decode REST response: %v\n%s", err, rawBody)
	}
	return mcpBody, restBody
}

func cloneJSONMap(t *testing.T, value map[string]any) map[string]any {
	t.Helper()
	raw, err := json.Marshal(value)
	if err != nil {
		t.Fatalf("marshal captured args: %v", err)
	}
	var clone map[string]any
	if err := json.Unmarshal(raw, &clone); err != nil {
		t.Fatalf("unmarshal captured args: %v", err)
	}
	return clone
}

// Scenario: select 与 scroll 的全部语义字段经两种 inbound 传输到达同一个
// handler，JSON 语义不变；handler 的 ActionOutcome 与 PageState 也逐字段等价。
func TestSemanticActionIntentAndOutcomeMCPRESTGoldenEquivalent(t *testing.T) {
	var (
		mu       sync.Mutex
		captured []map[string]any
	)
	reg := agenttools.NewRegistry()
	if err := reg.Register(agenttools.Tool{
		Name:        "semantic_act",
		Description: "semantic action transport golden",
		InputSchema: map[string]any{"type": "object"},
		Handler: func(_ context.Context, call *agenttools.Call) (any, error) {
			got := cloneJSONMap(t, call.Args)
			mu.Lock()
			captured = append(captured, got)
			mu.Unlock()

			outcome := map[string]any{
				"action_id":           call.Args["action_id"],
				"expected_epoch":      call.Args["expected_epoch"],
				"observed_epoch":      float64(42),
				"terminal_state":      "asserted",
				"input_state":         "completed",
				"navigation_state":    "none",
				"stability_state":     "stable",
				"postcondition_state": "asserted",
				"side_effect_state":   "complete",
				"input_event_count":   float64(2),
				"input_path":          "cdp_fallback",
				"retryable":           false,
			}
			switch call.Args["kind"] {
			case "select":
				outcome["selected_value"] = call.Args["option"].(map[string]any)["value"]
			case "scroll":
				outcome["actual_scroll"] = map[string]any{
					"container_ref": call.Args["container_ref"],
					"delta":         call.Args["distance"],
					"unit":          call.Args["unit"],
				}
			}
			return map[string]any{
				"outcome": outcome,
				"page_state": map[string]any{
					"status": "ready", "snapshot_id": "snap-42", "epoch": float64(42),
				},
			}, nil
		},
	}); err != nil {
		t.Fatalf("Register semantic_act: %v", err)
	}
	h := newSemanticTransportHarness(t, slog.New(slog.DiscardHandler), reg)

	cases := []struct {
		name string
		args map[string]any
	}{
		{
			name: "select_value",
			args: map[string]any{
				"action_id": "act-select-1", "kind": "select", "ref": float64(17),
				"expected_snapshot_id": "snap-41", "expected_epoch": float64(41),
				"deadline_unix_ms": float64(2_000_000_000_000),
				"wait_policy":      "asserted",
				"postcondition": map[string]any{
					"kind": "selected_value", "expected": "x",
				},
				"option": map[string]any{"value": "x"},
			},
		},
		{
			name: "nested_scroll",
			args: map[string]any{
				"action_id": "act-scroll-1", "kind": "scroll",
				"expected_snapshot_id": "snap-41", "expected_epoch": float64(41),
				"deadline_unix_ms": float64(2_000_000_000_000),
				"wait_policy":      "stable", "direction": "down", "distance": float64(3),
				"unit": "viewport", "container_ref": float64(23),
				"scroll_into_view_target": float64(29), "reading_intent": true,
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			mu.Lock()
			before := len(captured)
			mu.Unlock()
			mcpBody, restBody := h.callBoth(t, "semantic_act", tc.args)
			if !reflect.DeepEqual(mcpBody, restBody) {
				t.Fatalf("MCP/REST response 不等价\nMCP=%v\nREST=%v", mcpBody, restBody)
			}
			mu.Lock()
			gotCalls := append([]map[string]any(nil), captured[before:]...)
			mu.Unlock()
			if len(gotCalls) != 2 {
				t.Fatalf("handler 调用数=%d, want 2（MCP/REST 各一次）", len(gotCalls))
			}
			want := cloneJSONMap(t, tc.args)
			for i, got := range gotCalls {
				if !reflect.DeepEqual(got, want) {
					t.Errorf("handler args[%d] 发生语义丢失\n got=%v\nwant=%v", i, got, want)
				}
			}
		})
	}
}

// Scenario: 动作失败由 agenttools 的 ToolError/ActionOutcome 明细单一映射，
// stale/blocked/not-actionable/focus-lost/cancelled/timeout/assertion-failed/
// duplicate 在 MCP 与 REST 下保持相同 code、epoch、action_id 与 side effect。
func TestSemanticActionErrorEnvelopeMCPRESTGoldenEquivalent(t *testing.T) {
	cases := []struct {
		name       string
		code       agenttools.Code
		sideEffect string
	}{
		{"stale", agenttools.Code("ACTION_STALE_REF"), "none"},
		{"blocked", agenttools.Code("ACTION_BLOCKED"), "none"},
		{"not_actionable", agenttools.Code("ACTION_NOT_ACTIONABLE"), "none"},
		{"focus_lost", agenttools.Code("ACTION_FOCUS_LOST"), "partial"},
		{"cancelled", agenttools.Code("ACTION_CANCELLED"), "unknown"},
		{"timeout", agenttools.Code("ACTION_TIMEOUT"), "unknown"},
		{"assertion_failed", agenttools.Code("ACTION_ASSERTION_FAILED"), "complete"},
		{"duplicate", agenttools.Code("ACTION_DUPLICATE"), "complete"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			reg := agenttools.NewRegistry()
			if err := reg.Register(agenttools.Tool{
				Name:        "semantic_error",
				InputSchema: map[string]any{"type": "object"},
				Handler: func(_ context.Context, call *agenttools.Call) (any, error) {
					return nil, &agenttools.ToolError{
						Code: tc.code, SnapshotID: "snap-observed", Epoch: 12,
						Reason: tc.name, Details: []map[string]any{{
							"action_id": "act-error-1", "expected_epoch": uint64(11),
							"observed_epoch": uint64(12), "side_effect_state": tc.sideEffect,
							"input_event_count": uint64(0), "retryable": false,
						}},
					}
				},
			}); err != nil {
				t.Fatalf("Register semantic_error: %v", err)
			}
			h := newSemanticTransportHarness(t, slog.New(slog.DiscardHandler), reg)
			mcpBody, restBody := h.callBoth(t, "semantic_error", map[string]any{
				"action_id": "act-error-1", "expected_epoch": float64(11),
			})
			if !reflect.DeepEqual(mcpBody, restBody) {
				t.Fatalf("MCP/REST error envelope 不等价\nMCP=%v\nREST=%v", mcpBody, restBody)
			}
			errorBody := mcpBody["error"].(map[string]any)
			if errorBody["code"] != string(tc.code) || errorBody["epoch"] != float64(12) {
				t.Errorf("error code/epoch 丢失: %v", errorBody)
			}
			details := errorBody["details"].([]any)
			outcome := details[0].(map[string]any)
			if outcome["action_id"] != "act-error-1" ||
				outcome["side_effect_state"] != tc.sideEffect ||
				outcome["expected_epoch"] != float64(11) ||
				outcome["observed_epoch"] != float64(12) {
				t.Errorf("ActionOutcome 结构化字段丢失: %v", outcome)
			}
		})
	}
}

// Scenario: secretRef 只作为 Vault 占位到达 handler，响应/日志只保留摘要；
// 明文 secret 经两种协议都在 dispatch 前拒绝，且语义 envelope、日志均不回显。
// 成功 outcome 同时禁止逐帧轨迹、鼠标路径或键间隔进入 evidence/artifact。
func TestSemanticActionSecretAndEvidenceRedactionAcrossTransports(t *testing.T) {
	const (
		vaultRef  = "%vault:checkout.password%"
		plaintext = "Sup3rSecret-transport-sentinel"
	)
	var logBuf bytes.Buffer
	logger := slog.New(slog.NewTextHandler(&logBuf, &slog.HandlerOptions{Level: slog.LevelDebug}))
	reg := agenttools.NewRegistry()
	if err := reg.Register(agenttools.Tool{
		Name:        "secret_type",
		InputSchema: map[string]any{"type": "object"},
		Handler: func(_ context.Context, call *agenttools.Call) (any, error) {
			if call.Args["secret_ref"] != vaultRef {
				return nil, &agenttools.ErrBadArg{Param: "secret_ref", Message: "必须是 Vault 占位"}
			}
			return map[string]any{
				"outcome": map[string]any{
					"action_id": "act-secret-1", "terminal_state": "stable",
					"side_effect_state": "complete", "input_event_count": float64(12),
					"input_path": "cdp_fallback",
				},
				"evidence": map[string]any{
					"snapshot_id": "snap-secret", "epoch": float64(7),
					"artifact_refs": []any{"screenshot://snap-secret/final"},
				},
			}, nil
		},
	}); err != nil {
		t.Fatalf("Register secret_type: %v", err)
	}
	h := newSemanticTransportHarness(t, logger, reg)

	mcpBody, restBody := h.callBoth(t, "secret_type", map[string]any{
		"action_id": "act-secret-1", "kind": "type", "ref": float64(8),
		"secret_ref": vaultRef, "expected_snapshot_id": "snap-secret", "expected_epoch": float64(7),
	})
	if !reflect.DeepEqual(mcpBody, restBody) {
		t.Fatalf("secretRef success envelope 不等价\nMCP=%v\nREST=%v", mcpBody, restBody)
	}
	assertSemanticEnvelopeRedacted(t, mcpBody, plaintext, vaultRef)

	mcpRejected, restRejected := h.callBoth(t, "secret_type", map[string]any{
		"action_id": "act-secret-reject", "kind": "type", "password": plaintext,
	})
	if !reflect.DeepEqual(mcpRejected, restRejected) {
		t.Fatalf("plaintext rejection envelope 不等价\nMCP=%v\nREST=%v", mcpRejected, restRejected)
	}
	if got := mcpRejected["error"].(map[string]any)["code"]; got != string(agenttools.CodeSecretRejected) {
		t.Fatalf("明文拒绝 code=%v, want SECRET_REJECTED", got)
	}
	assertSemanticEnvelopeRedacted(t, mcpRejected, plaintext)

	logs := logBuf.String()
	for _, forbidden := range []string{plaintext, vaultRef, "secret_ref", "trajectory", "pointer_path", "keystroke_intervals", "per_frame"} {
		if strings.Contains(logs, forbidden) {
			t.Errorf("请求日志泄露 %q: %s", forbidden, logs)
		}
	}
}

func assertSemanticEnvelopeRedacted(t *testing.T, body map[string]any, forbidden ...string) {
	t.Helper()
	raw, err := json.Marshal(body)
	if err != nil {
		t.Fatalf("marshal semantic envelope: %v", err)
	}
	text := string(raw)
	for _, value := range forbidden {
		if strings.Contains(text, value) {
			t.Errorf("semantic envelope 泄露 %q: %s", value, text)
		}
	}
	for _, artifact := range []string{
		"trajectory", "pointer_path", "mouse_path", "keystroke_intervals",
		"wheel_frames", "per_frame", "frame_timing", "timing_samples",
	} {
		if strings.Contains(text, artifact) {
			t.Errorf("semantic envelope 含逐帧/时序产物 %q: %s", artifact, text)
		}
	}
}
