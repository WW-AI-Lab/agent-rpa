package e2e

// semantic_daemon_fullchain_test.go 是安全语义动作的 process-level 验收。
// 只有显式 PRAXIS_DRIVER_E2E=1 才拉起真实 praxisd、driver-cdp 与 headful
// Chrome；REST 与 MCP 复用同一个受管浏览器会话，证明外部 Agent 只消费
// ActionOutcome/PageState/semantic code 即可决定继续、重观察或停止。

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

const semanticDaemonPageHTML = `<!doctype html>
<html><head><meta charset="utf-8"><title>semantic daemon e2e</title></head>
<body>
<button aria-label="REST Continue" onclick="this.dataset.clicked='yes'">REST Continue</button>
<button aria-label="MCP Continue" onclick="this.dataset.clicked='yes'">MCP Continue</button>
</body></html>`

type semanticE2EStage struct {
	Phase string `json:"phase"`
}

type semanticE2EOutcome struct {
	ActionID           string              `json:"action_id"`
	TerminalState      string              `json:"terminal_state"`
	CompletionState    string              `json:"completion_state"`
	Stages             []semanticE2EStage  `json:"stages"`
	ExpectedEpoch      jsonUint64          `json:"expected_epoch"`
	ObservedEpoch      jsonUint64          `json:"observed_epoch"`
	SideEffectState    string              `json:"side_effect_state"`
	StabilityState     string              `json:"stability_state"`
	PostconditionState string              `json:"postcondition_state"`
	SemanticCode       string              `json:"semantic_code"`
	Retryable          bool                `json:"retryable"`
	InputEventCount    uint32              `json:"input_event_count"`
	InputPath          string              `json:"input_path"`
	PageState          perceptionPageState `json:"page_state"`
}

type semanticE2EActResult struct {
	PageState perceptionPageState `json:"page_state"`
	Outcome   semanticE2EOutcome  `json:"outcome"`
}

type semanticE2EError struct {
	Code       string               `json:"code"`
	SessionID  string               `json:"session_id"`
	SnapshotID string               `json:"snapshot_id"`
	Epoch      jsonUint64           `json:"epoch"`
	Reason     string               `json:"reason"`
	Details    []semanticE2EOutcome `json:"details"`
}

// TestRealDaemonSemanticActionsRESTAndMCP 保持一个 session 打开，让 REST 与
// MCP 依次消费同一 Chrome/driver 的可信 lease。每个协议面都覆盖：
// stable => continue、STALE_REF => re-observe、FOCUS_LOST => stop。
func TestRealDaemonSemanticActionsRESTAndMCP(t *testing.T) {
	if os.Getenv(driverGateEnv) == "" {
		t.Skip("真实 daemon semantic-action gate 默认跳过；设 PRAXIS_DRIVER_E2E=1 后运行")
	}

	repo := repoRoot(t)
	venvPython := envOrDefault("PRAXIS_DRIVER_E2E_VENV", filepath.Join(repo, "drivers", "driver-cdp", ".venv", "bin", "python"))
	chromePath := envOrDefault("PRAXIS_DRIVER_E2E_CHROME", "/Applications/Google Chrome.app/Contents/MacOS/Google Chrome")
	requireExecutable(t, venvPython, "driver-cdp venv python")
	requireExecutable(t, chromePath, "真实 Chrome")

	page := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = w.Write([]byte(semanticDaemonPageHTML))
	}))
	defer page.Close()

	healthAddr, apiAddr := freeLoopbackAddr(t), freeLoopbackAddr(t)
	cfg := fmt.Sprintf(`daemon:
  listen: %q
  shutdown_timeout: "20s"
  log:
    format: "text"
    level: "info"
runtime:
  pool:
    warm_reuse: false
  driver:
    enabled: true
    kind: cdp
    venv_python: %q
    chrome_path: %q
adapters:
  mcp:
    enabled: true
    listen: %q
`, healthAddr, venvPython, chromePath, apiAddr)
	d := startPraxisd(t, cfg, t.TempDir(), healthAddr, apiAddr)
	ctx, cancel := context.WithTimeout(context.Background(), 180*time.Second)
	defer cancel()

	client := mcp.NewClient(&mcp.Implementation{Name: "semantic-daemon-e2e", Version: "1.0.0"}, nil)
	mcpSession, err := client.Connect(ctx, &mcp.StreamableClientTransport{Endpoint: "http://" + apiAddr + "/mcp"}, nil)
	if err != nil {
		t.Fatalf("MCP connect: %v", err)
	}
	mcpClosed := false
	defer func() {
		if !mcpClosed {
			_ = mcpSession.Close()
		}
	}()

	var opened openSessionResult
	mustToolOK(t, ctx, d, "open_session", map[string]any{"domain": "127.0.0.1", "tier": "T2"}, &opened)
	if opened.Session == "" || opened.BrowserSession == "" {
		t.Fatalf("open_session 缺少会话句柄: %+v", opened)
	}
	closed := false
	t.Cleanup(func() {
		if !closed {
			cleanupDaemonSession(t, d, opened.Session)
		}
	})
	evidence := waitBrowserEvidence(t, d.cmd.Process.Pid, chromePath)
	uds, profile := assertPerceptionRuntimeEvidence(t, "semantic", evidence)

	mustToolOK(t, ctx, d, "act", map[string]any{
		"session": opened.Session, "action": "navigate", "action_id": "semantic-navigate", "url": page.URL + "/",
	}, nil)

	var restObserved perceptionObserveResult
	mustToolOK(t, ctx, d, "observe", map[string]any{
		"session": opened.Session, "channels": []any{"ax", "dom"},
	}, &restObserved)
	assertTrustedObservation(t, "semantic REST initial", restObserved)
	restRef := semanticE2ECandidateRef(t, "REST", restObserved.SafeCandidates, "REST Continue")

	restContinue := semanticE2ERESTCall(t, ctx, d, semanticE2EActionArgs(
		opened.Session, "rest-continue", restRef, restObserved.PageState, false,
	))
	assertSemanticE2EContinue(t, "REST", restContinue)
	semanticE2EAssertDecision(t, "REST", "re-observe", semanticE2ERESTCall(t, ctx, d, semanticE2EActionArgs(
		opened.Session, "rest-stale", restRef, restObserved.PageState, false,
	)))

	var restFresh perceptionObserveResult
	mustToolOK(t, ctx, d, "observe", map[string]any{
		"session": opened.Session, "channels": []any{"ax", "dom"},
	}, &restFresh)
	assertTrustedObservation(t, "semantic REST fresh", restFresh)
	// 上一次成功点击仍把焦点留在 REST button；改用另一安全候选，确保
	// require_focus 的最终拒绝来自真实 driver 焦点探测，而非伪造状态。
	restFreshRef := semanticE2ECandidateRef(t, "REST", restFresh.SafeCandidates, "MCP Continue")
	semanticE2EAssertDecision(t, "REST", "stop", semanticE2ERESTCall(t, ctx, d, semanticE2EActionArgs(
		opened.Session, "rest-focus-stop", restFreshRef, restFresh.PageState, true,
	)))

	var mcpObserved perceptionObserveResult
	semanticE2EMCPToolOK(t, ctx, mcpSession, "observe", map[string]any{
		"session": opened.Session, "channels": []any{"ax", "dom"},
	}, &mcpObserved)
	assertTrustedObservation(t, "semantic MCP initial", mcpObserved)
	mcpRef := semanticE2ECandidateRef(t, "MCP", mcpObserved.SafeCandidates, "MCP Continue")
	mcpContinue := semanticE2EMCPCall(t, ctx, mcpSession, semanticE2EActionArgs(
		opened.Session, "mcp-continue", mcpRef, mcpObserved.PageState, false,
	))
	assertSemanticE2EContinue(t, "MCP", mcpContinue)
	semanticE2EAssertDecision(t, "MCP", "re-observe", semanticE2EMCPCall(t, ctx, mcpSession, semanticE2EActionArgs(
		opened.Session, "mcp-stale", mcpRef, mcpObserved.PageState, false,
	)))

	var mcpFresh perceptionObserveResult
	semanticE2EMCPToolOK(t, ctx, mcpSession, "observe", map[string]any{
		"session": opened.Session, "channels": []any{"ax", "dom"},
	}, &mcpFresh)
	assertTrustedObservation(t, "semantic MCP fresh", mcpFresh)
	mcpFreshRef := semanticE2ECandidateRef(t, "MCP", mcpFresh.SafeCandidates, "REST Continue")
	semanticE2EAssertDecision(t, "MCP", "stop", semanticE2EMCPCall(t, ctx, mcpSession, semanticE2EActionArgs(
		opened.Session, "mcp-focus-stop", mcpFreshRef, mcpFresh.PageState, true,
	)))

	mustToolOK(t, ctx, d, "close_session", map[string]any{"session": opened.Session}, nil)
	closed = true
	if err := mcpSession.Close(); err != nil {
		t.Fatalf("关闭 MCP client session: %v", err)
	}
	mcpClosed = true
	waitPIDsGone(t, evidence.PIDs, 15*time.Second)
	assertPerceptionRuntimeCleanup(t, "semantic", uds, profile)
	d.stop(t)
	waitPortClosed(t, healthAddr, 10*time.Second)
	waitPortClosed(t, apiAddr, 10*time.Second)
	t.Logf("real daemon semantic gate 通过: driver=cdp driver_pid=%d chrome_pid=%d REST+MCP=same-session continue=stable reobserve=ACTION_STALE_REF stop=ACTION_FOCUS_LOST cleanup=passed",
		evidence.Driver.PID, evidence.Chrome.PID)
}

func semanticE2EActionArgs(session, actionID string, ref int64, state perceptionPageState, requireFocus bool) map[string]any {
	return map[string]any{
		"session": session, "action": "click", "action_id": actionID, "ref": ref,
		"snapshot_id": state.SnapshotID, "epoch": uint64(state.Epoch),
		"deadline_unix_ms": time.Now().Add(20 * time.Second).UnixMilli(),
		"require_focus":    requireFocus,
	}
}

func semanticE2ECandidateRef(t *testing.T, face string, candidates []map[string]any, name string) int64 {
	t.Helper()
	for _, candidate := range candidates {
		candidateName, _ := candidate["name"].(string)
		if !strings.EqualFold(strings.TrimSpace(candidateName), name) {
			continue
		}
		ref, ok := candidate["ref"].(float64)
		if !ok || ref < 1 {
			t.Fatalf("%s candidate %q ref 非法: %+v", face, name, candidate)
		}
		return int64(ref)
	}
	t.Fatalf("%s observe 缺少安全候选 %q: %+v", face, name, candidates)
	return 0
}

func semanticE2ERESTCall(t *testing.T, ctx context.Context, d *daemonProcess, args map[string]any) toolEnvelope {
	t.Helper()
	status, body, env, err := callTool(ctx, d.apiAddr, "act", args)
	if err != nil || status != http.StatusOK {
		t.Fatalf("REST act 传输失败: status=%d err=%v body=%s", status, err, body)
	}
	return env
}

func semanticE2EMCPCall(t *testing.T, ctx context.Context, session *mcp.ClientSession, args map[string]any) toolEnvelope {
	t.Helper()
	res, err := session.CallTool(ctx, &mcp.CallToolParams{Name: "act", Arguments: args})
	if err != nil {
		t.Fatalf("MCP act 传输失败: %v", err)
	}
	if len(res.Content) == 0 {
		t.Fatal("MCP act 返回空 content")
	}
	content, ok := res.Content[0].(*mcp.TextContent)
	if !ok {
		t.Fatalf("MCP act content=%T, want *mcp.TextContent", res.Content[0])
	}
	var env toolEnvelope
	if err := json.Unmarshal([]byte(content.Text), &env); err != nil {
		t.Fatalf("MCP act envelope decode: %v payload=%s", err, content.Text)
	}
	return env
}

func semanticE2EMCPToolOK(t *testing.T, ctx context.Context, session *mcp.ClientSession, tool string, args map[string]any, out any) {
	t.Helper()
	res, err := session.CallTool(ctx, &mcp.CallToolParams{Name: tool, Arguments: args})
	if err != nil {
		t.Fatalf("MCP tool %s: %v", tool, err)
	}
	if len(res.Content) == 0 {
		t.Fatalf("MCP tool %s 返回空 content", tool)
	}
	content, ok := res.Content[0].(*mcp.TextContent)
	if !ok {
		t.Fatalf("MCP tool %s content=%T", tool, res.Content[0])
	}
	var env toolEnvelope
	if err := json.Unmarshal([]byte(content.Text), &env); err != nil || !env.OK {
		t.Fatalf("MCP tool %s 未成功: decode=%v payload=%s", tool, err, content.Text)
	}
	if err := json.Unmarshal(env.Result, out); err != nil {
		t.Fatalf("MCP tool %s result decode: %v payload=%s", tool, err, env.Result)
	}
}

func assertSemanticE2EContinue(t *testing.T, face string, env toolEnvelope) {
	t.Helper()
	if !env.OK {
		t.Fatalf("%s continue 动作失败: %s", face, env.Error)
	}
	var got semanticE2EActResult
	if err := json.Unmarshal(env.Result, &got); err != nil {
		t.Fatalf("%s continue result decode: %v payload=%s", face, err, env.Result)
	}
	if got.Outcome.ActionID == "" || got.Outcome.TerminalState != "stable" ||
		got.Outcome.CompletionState != "stable" || got.Outcome.SideEffectState != "complete" ||
		got.Outcome.StabilityState != "stable" || got.Outcome.PostconditionState != "not_requested" ||
		got.Outcome.InputEventCount == 0 || got.Outcome.InputPath != "cdp_fallback" ||
		got.PageState.Status != "ready" || got.PageState.Blocked || got.PageState.SnapshotID == "" || got.PageState.Epoch == 0 {
		t.Fatalf("%s continue outcome/page_state 不足以继续: %+v", face, got)
	}
	if !semanticE2EHasStage(got.Outcome.Stages, "stable") {
		t.Fatalf("%s continue 缺 stable 阶段: %+v", face, got.Outcome.Stages)
	}
}

func semanticE2EAssertDecision(t *testing.T, face, want string, env toolEnvelope) {
	t.Helper()
	if env.OK {
		t.Fatalf("%s %s 场景不应返回成功: %s", face, want, env.Result)
	}
	var got semanticE2EError
	if err := json.Unmarshal(env.Error, &got); err != nil {
		t.Fatalf("%s %s error decode: %v payload=%s", face, want, err, env.Error)
	}
	if got.SessionID == "" || got.SnapshotID == "" || got.Epoch == 0 || len(got.Details) != 1 {
		t.Fatalf("%s %s error 缺结构化 lease/outcome: %+v", face, want, got)
	}
	outcome := got.Details[0]
	if outcome.ActionID == "" || outcome.SideEffectState != "none" ||
		outcome.InputEventCount != 0 || outcome.SemanticCode != got.Code {
		t.Fatalf("%s %s 无法安全决策: error=%+v outcome=%+v", face, want, got, outcome)
	}
	switch want {
	case "re-observe":
		if got.Code != "ACTION_STALE_REF" || outcome.TerminalState != "rejected" || !outcome.Retryable ||
			outcome.PageState.SnapshotID == "" || outcome.PageState.SnapshotID != got.SnapshotID {
			t.Fatalf("%s stale 未指示重观察: error=%+v outcome=%+v", face, got, outcome)
		}
	case "stop":
		// focus lost 可以在重新观察/重新聚焦后形成新 attempt，但当前
		// action_id 必须停止；side_effect=none 已证明无需盲重放。
		if got.Code != "ACTION_FOCUS_LOST" || outcome.TerminalState != "failed" {
			t.Fatalf("%s focus lost 未指示停止: error=%+v outcome=%+v", face, got, outcome)
		}
	default:
		t.Fatalf("未知决策 %q", want)
	}
}

func semanticE2EHasStage(stages []semanticE2EStage, want string) bool {
	for _, stage := range stages {
		if stage.Phase == want {
			return true
		}
	}
	return false
}
