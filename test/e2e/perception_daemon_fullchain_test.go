package e2e

// perception_daemon_fullchain_test.go 是 real daemon 双面 gate。只有显式
// PRAXIS_DRIVER_E2E=1 才拉起 praxisd、driver-cdp 与 headful Chrome；REST 与
// MCP 分别独立完成 open→navigate→observe→安全动作→extract→close，并核对资源释放。

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

const realSiteGateEnv = "PRAXIS_1688_E2E"

const perceptionDaemonPageHTML = `<!doctype html><html><head><title>daemon-perception</title></head><body>
<button aria-label="Apply" onclick="document.querySelector('#action-status').textContent='applied'">Apply</button>
<span id="action-status">idle</span>
<input aria-label="Field">
<select aria-label="Choice"><option value="a">Alpha</option><option value="b">Beta</option></select>
<main id="catalog">
<article class="card"><h2 class="title">Widget</h2><span class="price">$12.50</span><a href="/p/1">详情</a></article>
<article class="card"><h2 class="title">Gadget</h2><span class="price">$8.00</span><a href="/p/2">详情</a></article>
</main></body></html>`

type perceptionPageState struct {
	Status        string                    `json:"status"`
	SnapshotID    string                    `json:"snapshot_id"`
	Epoch         jsonUint64                `json:"epoch"`
	Blocked       bool                      `json:"blocked"`
	PrimaryReason string                    `json:"primary_reason"`
	Channels      []perceptionChannelStatus `json:"channels"`
	Blockers      []perceptionBlocker       `json:"blockers"`
	Modals        []perceptionModal         `json:"modals"`
	Candidates    perceptionCandidateCounts `json:"candidates"`
}

type perceptionChannelStatus struct {
	Channel      string     `json:"channel"`
	Availability string     `json:"availability"`
	SnapshotID   string     `json:"snapshot_id"`
	Epoch        jsonUint64 `json:"epoch"`
}

type perceptionBlocker struct {
	Kind             string   `json:"kind"`
	Blocking         bool     `json:"blocking"`
	Reason           string   `json:"reason"`
	EvidenceChannels []string `json:"evidence_channels"`
}

type perceptionModal struct {
	Visible bool `json:"visible"`
	Global  bool `json:"global"`
	Login   bool `json:"login"`
}

type perceptionCandidateCounts struct {
	Safe uint32 `json:"safe"`
}

// protojson 按规范把 uint64 编码为 JSON string；测试同时接受 REST adapter
// 或手写 fixture 可能给出的 number，避免把传输表示差异误判为状态缺失。
type jsonUint64 uint64

func (v *jsonUint64) UnmarshalJSON(data []byte) error {
	raw := strings.Trim(string(data), `"`)
	parsed, err := strconv.ParseUint(raw, 10, 64)
	if err != nil {
		return err
	}
	*v = jsonUint64(parsed)
	return nil
}

type perceptionObserveResult struct {
	DOMSummary     string              `json:"dom_summary"`
	PageState      perceptionPageState `json:"page_state"`
	SafeCandidates []map[string]any    `json:"safe_candidates"`
	Diagnostics    []map[string]any    `json:"diagnostics"`
	TokenCost      uint64              `json:"token_cost"`
}

type perceptionExtractResult struct {
	Data        []map[string]any    `json:"data"`
	Status      string              `json:"status"`
	Diagnostics []map[string]any    `json:"diagnostics"`
	Provenance  []map[string]any    `json:"provenance"`
	PageState   perceptionPageState `json:"page_state"`
	TokenCost   uint64              `json:"token_cost"`
}

type semanticDaemonOutcome struct {
	ActionID           string                `json:"action_id"`
	TerminalState      string                `json:"terminal_state"`
	CompletionState    string                `json:"completion_state"`
	Stages             []semanticDaemonStage `json:"stages"`
	ObservedEpoch      jsonUint64            `json:"observed_epoch"`
	SideEffectState    string                `json:"side_effect_state"`
	StabilityState     string                `json:"stability_state"`
	PostconditionState string                `json:"postcondition_state"`
	InputEventCount    uint32                `json:"input_event_count"`
	SelectedValue      string                `json:"selected_value"`
}

type semanticDaemonStage struct {
	Phase string `json:"phase"`
}

type semanticDaemonActResult struct {
	AxTree    []map[string]any      `json:"ax_tree"`
	PageState perceptionPageState   `json:"page_state"`
	Outcome   semanticDaemonOutcome `json:"outcome"`
}

func TestRealDaemonPerceptionRESTAndMCP(t *testing.T) {
	if os.Getenv(driverGateEnv) == "" {
		t.Skip("真实 daemon perception gate 默认跳过；设 PRAXIS_DRIVER_E2E=1 后运行")
	}
	repo := repoRoot(t)
	venvPython := envOrDefault("PRAXIS_DRIVER_E2E_VENV", filepath.Join(repo, "drivers", "driver-cdp", ".venv", "bin", "python"))
	chromePath := envOrDefault("PRAXIS_DRIVER_E2E_CHROME", "/Applications/Google Chrome.app/Contents/MacOS/Google Chrome")
	requireExecutable(t, venvPython, "driver-cdp venv python")
	requireExecutable(t, chromePath, "真实 Chrome")

	page := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = w.Write([]byte(perceptionDaemonPageHTML))
	}))
	defer page.Close()
	healthAddr, apiAddr := freeLoopbackAddr(t), freeLoopbackAddr(t)
	dataRoot := t.TempDir()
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
	d := startPraxisd(t, cfg, dataRoot, healthAddr, apiAddr)
	ctx, cancel := context.WithTimeout(context.Background(), 180*time.Second)
	defer cancel()

	restEvidence := runRESTPerceptionJourney(t, ctx, d, page.URL, chromePath)
	mcpEvidence := runMCPPerceptionJourney(t, ctx, d, page.URL, chromePath)
	allPIDs := append(append([]int{}, restEvidence.PIDs...), mcpEvidence.PIDs...)
	d.stop(t)
	waitPortClosed(t, healthAddr, 10*time.Second)
	waitPortClosed(t, apiAddr, 10*time.Second)
	waitPIDsGone(t, allPIDs, 10*time.Second)
	t.Logf("real daemon 双面 perception 通过: driver=cdp rest_driver_pid=%d rest_chrome_pid=%d mcp_driver_pid=%d mcp_chrome_pid=%d chrome=%q transport=UDS REST=http://%s/api/tools MCP=http://%s/mcp target=%s token_cost=0 cleanup=passed",
		restEvidence.Driver.PID, restEvidence.Chrome.PID, mcpEvidence.Driver.PID, mcpEvidence.Chrome.PID,
		chromeVersion(t, chromePath), apiAddr, apiAddr, page.URL)
}

func TestRealSite1688UnauthorizedReadOnly(t *testing.T) {
	if os.Getenv(realSiteGateEnv) == "" {
		t.Skip("1688 只读 gate 默认跳过；设 PRAXIS_1688_E2E=1 后运行")
	}
	target := envOrDefault("PRAXIS_1688_URL", "https://www.1688.com/")
	if !strings.HasPrefix(target, "http://") && !strings.HasPrefix(target, "https://") {
		t.Fatalf("1688 gate 只接受 http:// 或 https:// endpoint: %s", target)
	}
	repo := repoRoot(t)
	venvPython := envOrDefault("PRAXIS_DRIVER_E2E_VENV", filepath.Join(repo, "drivers", "driver-cdp", ".venv", "bin", "python"))
	chromePath := envOrDefault("PRAXIS_DRIVER_E2E_CHROME", "/Applications/Google Chrome.app/Contents/MacOS/Google Chrome")
	requireExecutable(t, venvPython, "driver-cdp venv python")
	requireExecutable(t, chromePath, "真实 Chrome")
	healthAddr, apiAddr := freeLoopbackAddr(t), freeLoopbackAddr(t)
	cfg := fmt.Sprintf(`daemon:
  listen: %q
  shutdown_timeout: "20s"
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
	ctx, cancel := context.WithTimeout(context.Background(), 150*time.Second)
	defer cancel()
	daemonStopped := false
	var evidence browserEvidence
	var uds, profile string
	defer func() {
		if !daemonStopped {
			d.stop(t)
			waitPortClosed(t, healthAddr, 10*time.Second)
			waitPortClosed(t, apiAddr, 10*time.Second)
		}
		if len(evidence.PIDs) > 0 {
			waitPIDsGone(t, evidence.PIDs, 15*time.Second)
		}
		if uds != "" && profile != "" {
			assertPerceptionRuntimeCleanup(t, "1688", uds, profile)
		}
	}()
	var opened openSessionResult
	mustToolOK(t, ctx, d, "open_session", map[string]any{"domain": "www.1688.com", "tier": "T2"}, &opened)
	if opened.Session == "" || opened.BrowserSession == "" {
		t.Fatalf("1688 open_session 缺少会话句柄: %+v", opened)
	}
	sessionClosed := false
	defer func() {
		if !sessionClosed {
			cleanupDaemonSession(t, d, opened.Session)
		}
	}()
	evidence = waitBrowserEvidence(t, d.cmd.Process.Pid, chromePath)
	uds, profile = assertPerceptionRuntimeEvidence(t, "1688", evidence)

	status, body, env, err := callTool(ctx, d.apiAddr, "act", map[string]any{
		"session": opened.Session, "action": "navigate", "url": target,
	})
	if err != nil || status != http.StatusOK || !env.OK {
		if err == nil && isExternalNavigationFailure(status, body) {
			hash := sha256.Sum256(body)
			t.Logf("1688 只读 gate: observed_status=unknown result=external-unavailable status=%d evidence_sha256=%x", status, hash)
			return
		}
		t.Fatalf("1688 navigate 失败但不能归因于目标站点外部不可用: status=%d err=%v body_sha256=%x", status, err, sha256.Sum256(body))
	}

	status, body, env, err = callTool(ctx, d.apiAddr, "observe", map[string]any{
		"session": opened.Session, "channels": []any{"ax", "screenshot", "dom"},
	})
	if err != nil || status != http.StatusOK {
		t.Fatalf("1688 observe 结构不可验证: status=%d err=%v body=%s", status, err, body)
	}
	if env.OK {
		t.Fatalf("1688 未授权页面不得乐观返回成功: body=%s", body)
	}
	var semantic struct {
		Code       string           `json:"code"`
		RunID      string           `json:"run_id"`
		SessionID  string           `json:"session_id"`
		SnapshotID string           `json:"snapshot_id"`
		Epoch      uint64           `json:"epoch"`
		Reason     string           `json:"reason"`
		Details    []map[string]any `json:"details"`
	}
	if err := json.Unmarshal(env.Error, &semantic); err != nil {
		t.Fatalf("1688 error envelope decode: %v body=%s", err, body)
	}
	if semantic.Code != "NEEDS_HUMAN" || semantic.Reason != "login_required" || semantic.RunID == "" ||
		semantic.SessionID == "" || semantic.SnapshotID == "" || semantic.Epoch == 0 || len(semantic.Details) != 1 {
		t.Fatalf("1688 未按 login_required 升级或标识不完整: %+v body=%s", semantic, body)
	}
	detail := semantic.Details[0]
	pageStateRaw, err := json.Marshal(detail["page_state"])
	if err != nil {
		t.Fatalf("1688 page_state 重编码失败: %v", err)
	}
	var pageState perceptionPageState
	if err := json.Unmarshal(pageStateRaw, &pageState); err != nil {
		t.Fatalf("1688 page_state 解码失败: %v", err)
	}
	safe, _ := detail["safe_candidates"].([]any)
	if !pageState.Blocked || pageState.PrimaryReason != "login_required" || pageState.SnapshotID != semantic.SnapshotID ||
		uint64(pageState.Epoch) != semantic.Epoch || len(safe) != 0 || pageState.Candidates.Safe != 0 || detail["token_cost"] != float64(0) {
		t.Fatalf("1688 fail-closed 细节不完整: %+v", detail)
	}
	assertRealSiteChannelsAligned(t, pageState)
	loginBlocker := false
	loginEvidence := map[string]bool{}
	for _, blocker := range pageState.Blockers {
		if normalizePerceptionEnum(blocker.Kind, "blocker_kind_") == "login_required" && blocker.Blocking {
			loginBlocker = true
			for _, channel := range blocker.EvidenceChannels {
				loginEvidence[normalizePerceptionEnum(channel, "snapshot_channel_")] = true
			}
		}
	}
	loginModal := false
	for _, modal := range pageState.Modals {
		if modal.Visible && modal.Global && modal.Login {
			loginModal = true
		}
	}
	if !loginBlocker || (!loginModal && len(loginEvidence) < 2) {
		t.Fatalf("1688 登录事实缺少跨模态证据: blockers=%+v modals=%+v evidence=%v", pageState.Blockers, pageState.Modals, loginEvidence)
	}

	// 本 gate 的调用序列只有 navigate/observe；不调用 click/type/select/scroll，
	// 以测试结构保证未授权页面零输入副作用。
	mustToolOK(t, ctx, d, "close_session", map[string]any{"session": opened.Session}, nil)
	sessionClosed = true
	waitPIDsGone(t, evidence.PIDs, 15*time.Second)
	assertPerceptionRuntimeCleanup(t, "1688", uds, profile)
	d.stop(t)
	daemonStopped = true
	waitPortClosed(t, healthAddr, 10*time.Second)
	waitPortClosed(t, apiAddr, 10*time.Second)
	envelopeHash := sha256.Sum256(env.Error)
	t.Logf("1688 只读 gate: observed_status=needs-human result=passed target_origin=https://www.1688.com reason=login_required snapshot=%s/%d safe_candidates=0 token_cost=0 input_events=0 envelope_sha256=%x cleanup=passed",
		semantic.SnapshotID, semantic.Epoch, envelopeHash)
}

func isExternalNavigationFailure(_ int, body []byte) bool {
	text := strings.ToLower(string(body))
	for _, marker := range []string{
		"err_name_not_resolved", "err_connection_refused", "err_connection_reset",
		"err_connection_closed", "err_timed_out", "err_internet_disconnected",
		"dns", "tls handshake", "certificate", "connection timeout",
	} {
		if strings.Contains(text, marker) {
			return true
		}
	}
	return false
}

func assertRealSiteChannelsAligned(t *testing.T, state perceptionPageState) {
	t.Helper()
	want := map[string]bool{"ax_tree": false, "screenshot": false, "dom_summary": false}
	for _, channel := range state.Channels {
		name := normalizePerceptionEnum(channel.Channel, "snapshot_channel_")
		if _, ok := want[name]; !ok {
			continue
		}
		availability := normalizePerceptionEnum(channel.Availability, "snapshot_channel_availability_")
		if availability != "available" || channel.SnapshotID != state.SnapshotID || channel.Epoch != state.Epoch {
			t.Fatalf("1688 requested channel 未对齐: channel=%+v state=%s/%d", channel, state.SnapshotID, state.Epoch)
		}
		want[name] = true
	}
	for name, seen := range want {
		if !seen {
			t.Fatalf("1688 缺少 requested channel 状态: %s channels=%+v", name, state.Channels)
		}
	}
}

func normalizePerceptionEnum(value, prefix string) string {
	return strings.TrimPrefix(strings.ToLower(value), prefix)
}

func runRESTPerceptionJourney(t *testing.T, ctx context.Context, d *daemonProcess, target, chromePath string) browserEvidence {
	t.Helper()
	var opened openSessionResult
	mustToolOK(t, ctx, d, "open_session", map[string]any{"domain": "127.0.0.1", "tier": "T2"}, &opened)
	if opened.Session == "" || opened.BrowserSession == "" {
		t.Fatalf("REST open_session 缺少会话句柄: %+v", opened)
	}
	closed := false
	t.Cleanup(func() {
		if !closed {
			cleanupDaemonSession(t, d, opened.Session)
		}
	})
	evidence := waitBrowserEvidence(t, d.cmd.Process.Pid, chromePath)
	uds, profile := assertPerceptionRuntimeEvidence(t, "REST", evidence)
	mustToolOK(t, ctx, d, "act", map[string]any{"session": opened.Session, "action": "navigate", "url": target + "/"}, nil)
	var observed perceptionObserveResult
	mustToolOK(t, ctx, d, "observe", map[string]any{"session": opened.Session, "channels": []any{"ax", "screenshot", "dom"}}, &observed)
	assertTrustedObservation(t, "REST", observed)
	runRESTSemanticActionJourney(t, ctx, d, opened.Session, observed)
	mustToolOK(t, ctx, d, "observe", map[string]any{"session": opened.Session, "channels": []any{"ax", "dom"}}, &observed)
	assertTrustedObservation(t, "REST post-action", observed)
	var extracted perceptionExtractResult
	mustToolOK(t, ctx, d, "extract", extractionArgs(opened.Session, observed.PageState), &extracted)
	assertTrustedExtraction(t, "REST", observed.PageState, extracted)
	mustToolOK(t, ctx, d, "close_session", map[string]any{"session": opened.Session}, nil)
	closed = true
	waitPIDsGone(t, evidence.PIDs, 15*time.Second)
	assertPerceptionRuntimeCleanup(t, "REST", uds, profile)
	return evidence
}

func runMCPPerceptionJourney(t *testing.T, ctx context.Context, d *daemonProcess, target, chromePath string) browserEvidence {
	t.Helper()
	client := mcp.NewClient(&mcp.Implementation{Name: "perception-e2e", Version: "1.0.0"}, nil)
	session, err := client.Connect(ctx, &mcp.StreamableClientTransport{Endpoint: "http://" + d.apiAddr + "/mcp"}, nil)
	if err != nil {
		t.Fatalf("MCP connect: %v", err)
	}
	defer session.Close() //nolint:errcheck
	var opened openSessionResult
	mcpToolOK(t, ctx, session, "open_session", map[string]any{"domain": "127.0.0.1", "tier": "T2"}, &opened)
	if opened.Session == "" || opened.BrowserSession == "" {
		t.Fatalf("MCP open_session 缺少会话句柄: %+v", opened)
	}
	closed := false
	t.Cleanup(func() {
		if !closed {
			cleanupDaemonSession(t, d, opened.Session)
		}
	})
	evidence := waitBrowserEvidence(t, d.cmd.Process.Pid, chromePath)
	uds, profile := assertPerceptionRuntimeEvidence(t, "MCP", evidence)
	mcpToolOK(t, ctx, session, "act", map[string]any{"session": opened.Session, "action": "navigate", "url": target + "/"}, nil)
	var observed perceptionObserveResult
	mcpToolOK(t, ctx, session, "observe", map[string]any{"session": opened.Session, "channels": []any{"ax", "screenshot", "dom"}}, &observed)
	assertTrustedObservation(t, "MCP", observed)
	runMCPSemanticActionJourney(t, ctx, session, opened.Session, observed)
	mcpToolOK(t, ctx, session, "observe", map[string]any{"session": opened.Session, "channels": []any{"ax", "dom"}}, &observed)
	assertTrustedObservation(t, "MCP post-action", observed)
	var extracted perceptionExtractResult
	mcpToolOK(t, ctx, session, "extract", extractionArgs(opened.Session, observed.PageState), &extracted)
	assertTrustedExtraction(t, "MCP", observed.PageState, extracted)
	mcpToolOK(t, ctx, session, "close_session", map[string]any{"session": opened.Session}, nil)
	closed = true
	waitPIDsGone(t, evidence.PIDs, 15*time.Second)
	assertPerceptionRuntimeCleanup(t, "MCP", uds, profile)
	return evidence
}

func runRESTSemanticActionJourney(t *testing.T, ctx context.Context, d *daemonProcess, session string, observed perceptionObserveResult) {
	t.Helper()
	steps := []struct {
		id       string
		name     string
		action   string
		extra    map[string]any
		terminal string
	}{
		{id: "rest-click", name: "Apply", action: "click", extra: map[string]any{
			"postcondition": map[string]any{"expression": "document.querySelector('#action-status').textContent === 'applied'"},
			"wait_policy":   map[string]any{"until": "domcontentloaded", "timeout_ms": 5000},
		}, terminal: "asserted"},
		{id: "rest-type", name: "Field", action: "type", extra: map[string]any{
			"text": "safe", "postcondition": map[string]any{"expression": "document.querySelector('[aria-label=Field]').value === 'safe'"},
		}, terminal: "asserted"},
		{id: "rest-select", name: "Choice", action: "select", extra: map[string]any{
			"select":        map[string]any{"value": "b"},
			"postcondition": map[string]any{"expression": "document.querySelector('[aria-label=Choice]').value === 'b'"},
		}, terminal: "asserted"},
		{id: "rest-scroll", action: "scroll", extra: map[string]any{
			"scroll": map[string]any{"direction": "down", "distance": 120, "unit": "css_pixel", "reading_intent": true},
		}, terminal: "stable"},
	}
	for i, step := range steps {
		args := semanticActionArgs(session, step.id, step.action, observed.PageState, step.extra)
		t.Logf("REST semantic step=%s snapshot=%s epoch=%d", step.id, observed.PageState.SnapshotID, observed.PageState.Epoch)
		if step.name != "" {
			args["ref"] = semanticCandidateRef(t, "REST", observed.SafeCandidates, step.name)
		}
		var acted semanticDaemonActResult
		mustToolOK(t, ctx, d, "act", args, &acted)
		assertSemanticDaemonOutcome(t, "REST", step.id, step.terminal, acted)
		if step.action == "select" && acted.Outcome.SelectedValue != "b" {
			t.Fatalf("REST select selected_value=%q, want b", acted.Outcome.SelectedValue)
		}
		if i+1 < len(steps) {
			mustToolOK(t, ctx, d, "observe", map[string]any{"session": session, "channels": []any{"ax", "dom"}}, &observed)
			assertTrustedObservation(t, "REST action re-observe", observed)
		}
	}
}

func runMCPSemanticActionJourney(t *testing.T, ctx context.Context, client *mcp.ClientSession, session string, observed perceptionObserveResult) {
	t.Helper()
	steps := []struct {
		id       string
		name     string
		action   string
		extra    map[string]any
		terminal string
	}{
		{id: "mcp-click", name: "Apply", action: "click", extra: map[string]any{
			"postcondition": map[string]any{"expression": "document.querySelector('#action-status').textContent === 'applied'"},
		}, terminal: "asserted"},
		{id: "mcp-type", name: "Field", action: "type", extra: map[string]any{
			"text": "safe", "postcondition": map[string]any{"expression": "document.querySelector('[aria-label=Field]').value === 'safe'"},
		}, terminal: "asserted"},
		{id: "mcp-select", name: "Choice", action: "select", extra: map[string]any{
			"select":        map[string]any{"label": "Beta"},
			"postcondition": map[string]any{"expression": "document.querySelector('[aria-label=Choice]').value === 'b'"},
		}, terminal: "asserted"},
		{id: "mcp-scroll", action: "scroll", extra: map[string]any{
			"scroll": map[string]any{"direction": "down", "distance": 120, "unit": "css_pixel", "reading_intent": true},
		}, terminal: "stable"},
	}
	for i, step := range steps {
		args := semanticActionArgs(session, step.id, step.action, observed.PageState, step.extra)
		t.Logf("MCP semantic step=%s snapshot=%s epoch=%d", step.id, observed.PageState.SnapshotID, observed.PageState.Epoch)
		if step.name != "" {
			args["ref"] = semanticCandidateRef(t, "MCP", observed.SafeCandidates, step.name)
		}
		var acted semanticDaemonActResult
		mcpToolOK(t, ctx, client, "act", args, &acted)
		assertSemanticDaemonOutcome(t, "MCP", step.id, step.terminal, acted)
		if step.action == "select" && acted.Outcome.SelectedValue != "b" {
			t.Fatalf("MCP select selected_value=%q, want b", acted.Outcome.SelectedValue)
		}
		if i+1 < len(steps) {
			mcpToolOK(t, ctx, client, "observe", map[string]any{"session": session, "channels": []any{"ax", "dom"}}, &observed)
			assertTrustedObservation(t, "MCP action re-observe", observed)
		}
	}
}

func semanticActionArgs(session, actionID, action string, state perceptionPageState, extra map[string]any) map[string]any {
	args := map[string]any{
		"session": session, "action": action, "action_id": actionID,
		"snapshot_id": state.SnapshotID, "epoch": uint64(state.Epoch),
		"deadline_unix_ms": time.Now().Add(20 * time.Second).UnixMilli(),
	}
	for key, value := range extra {
		args[key] = value
	}
	return args
}

func semanticCandidateRef(t *testing.T, face string, candidates []map[string]any, name string) int64 {
	t.Helper()
	for _, candidate := range candidates {
		candidateName, _ := candidate["name"].(string)
		if !strings.Contains(strings.ToLower(candidateName), strings.ToLower(name)) {
			continue
		}
		switch ref := candidate["ref"].(type) {
		case float64:
			return int64(ref)
		case json.Number:
			parsed, err := ref.Int64()
			if err == nil {
				return parsed
			}
		}
	}
	t.Fatalf("%s observe 未返回名为 %q 的安全候选: %+v", face, name, candidates)
	return 0
}

func assertSemanticDaemonOutcome(t *testing.T, face, actionID, terminal string, got semanticDaemonActResult) {
	t.Helper()
	if got.Outcome.ActionID != actionID || got.Outcome.TerminalState != terminal || got.Outcome.CompletionState != terminal ||
		got.Outcome.SideEffectState != "complete" || got.Outcome.StabilityState != "stable" ||
		uint64(got.Outcome.ObservedEpoch) == 0 || got.PageState.SnapshotID == "" ||
		got.PageState.Epoch == 0 || got.Outcome.InputEventCount == 0 {
		t.Fatalf("%s semantic action outcome 不足以编程决策: %+v", face, got)
	}
	wantStage := "stable"
	if terminal == "asserted" {
		wantStage = "asserted"
		if got.Outcome.PostconditionState != "asserted" {
			t.Fatalf("%s action=%s postcondition=%q, want asserted", face, actionID, got.Outcome.PostconditionState)
		}
	}
	for _, stage := range got.Outcome.Stages {
		if stage.Phase == wantStage {
			return
		}
	}
	t.Fatalf("%s action=%s stages=%v, missing %s", face, actionID, got.Outcome.Stages, wantStage)
}

// cleanupDaemonSession 是失败路径的资源兜底：它在 startPraxisd 注册的 cleanup
// 之前执行，确保 daemon 尚可服务时先关闭 browser session，再停控制面进程。
func cleanupDaemonSession(t *testing.T, d *daemonProcess, session string) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	status, body, env, err := callTool(ctx, d.apiAddr, "close_session", map[string]any{"session": session})
	if err != nil || status != http.StatusOK || !env.OK {
		t.Errorf("失败路径 close_session 未完成: session=%s status=%d err=%v body=%s", session, status, err, body)
	}
}

func assertPerceptionRuntimeEvidence(t *testing.T, face string, evidence browserEvidence) (string, string) {
	t.Helper()
	uds := commandArg(evidence.Driver.Command, "--uds")
	profile := commandArg(evidence.Chrome.Command, "--user-data-dir")
	if uds == "" || profile == "" {
		t.Fatalf("%s 缺少 UDS/profile 进程证据: driver=%q chrome=%q", face, evidence.Driver.Command, evidence.Chrome.Command)
	}
	if !filepath.IsAbs(uds) || !filepath.IsAbs(profile) ||
		!strings.HasPrefix(filepath.Base(filepath.Dir(uds)), "praxis-drv-") || !strings.HasPrefix(filepath.Base(profile), "praxis-cdp-") {
		t.Fatalf("%s UDS/profile 必须是受管的 praxis 临时路径: uds=%q profile=%q", face, uds, profile)
	}
	for kind, path := range map[string]string{"UDS": uds, "profile": profile} {
		if _, err := os.Stat(path); err != nil {
			t.Fatalf("%s %s 运行时证据不存在 %q: %v", face, kind, path, err)
		}
	}
	return uds, profile
}

func assertPerceptionRuntimeCleanup(t *testing.T, face, uds, profile string) {
	t.Helper()
	for kind, path := range map[string]string{"UDS": uds, "profile": profile} {
		if _, err := os.Stat(path); !os.IsNotExist(err) {
			t.Fatalf("%s close_session 后 %s 未清理 %q: %v", face, kind, path, err)
		}
	}
}

func commandArg(command, name string) string {
	fields := strings.Fields(command)
	prefix := name + "="
	for i, field := range fields {
		if strings.HasPrefix(field, prefix) {
			return strings.TrimPrefix(field, prefix)
		}
		if field == name && i+1 < len(fields) {
			return fields[i+1]
		}
	}
	return ""
}

func extractionArgs(session string, state perceptionPageState) map[string]any {
	return map[string]any{
		"session": session, "result_type": "list", "scope": ".card",
		"snapshot_id": state.SnapshotID, "epoch": uint64(state.Epoch),
		"schema": map[string]any{
			"title": map[string]any{"locator": map[string]any{"kind": "css", "value": ".title"}, "type": "string", "required": true},
			"price": map[string]any{"locator": map[string]any{"kind": "css", "value": ".price"}, "type": "number", "regex": "([0-9.]+)", "required": true},
			"href":  map[string]any{"locator": map[string]any{"kind": "css", "value": "a"}, "type": "string", "attr": "href", "required": true},
		},
	}
}

func assertTrustedObservation(t *testing.T, face string, got perceptionObserveResult) {
	t.Helper()
	if !isReadyPageState(got.PageState.Status) || got.PageState.SnapshotID == "" || got.PageState.Epoch == 0 || got.PageState.Blocked ||
		got.DOMSummary == "" || len(got.SafeCandidates) == 0 || len(got.Diagnostics) != 0 || got.TokenCost != 0 {
		t.Fatalf("%s observe 不可信: %+v", face, got)
	}
}

func isReadyPageState(status string) bool {
	return status == "ready" || status == "PAGE_STATE_STATUS_READY"
}

func assertTrustedExtraction(t *testing.T, face string, observed perceptionPageState, got perceptionExtractResult) {
	t.Helper()
	if got.Status != "succeeded" || len(got.Data) != 2 || len(got.Provenance) != 6 || len(got.Diagnostics) != 0 || got.TokenCost != 0 ||
		got.PageState.SnapshotID != observed.SnapshotID || got.PageState.Epoch != observed.Epoch {
		t.Fatalf("%s extract 不可信: %+v", face, got)
	}
}

func mcpToolOK(t *testing.T, ctx context.Context, session *mcp.ClientSession, tool string, args map[string]any, out any) {
	t.Helper()
	res, err := session.CallTool(ctx, &mcp.CallToolParams{Name: tool, Arguments: args})
	if err != nil {
		t.Fatalf("MCP tool %s: %v", tool, err)
	}
	if len(res.Content) == 0 {
		t.Fatalf("MCP tool %s 返回空 content", tool)
	}
	text, ok := res.Content[0].(*mcp.TextContent)
	if !ok {
		t.Fatalf("MCP tool %s content=%T", tool, res.Content[0])
	}
	var envelope struct {
		OK     bool            `json:"ok"`
		Result json.RawMessage `json:"result"`
		Error  json.RawMessage `json:"error"`
	}
	if err := json.Unmarshal([]byte(text.Text), &envelope); err != nil || !envelope.OK {
		t.Fatalf("MCP tool %s 未成功: decode=%v payload=%s error=%s", tool, err, text.Text, envelope.Error)
	}
	if out != nil {
		if err := json.Unmarshal(envelope.Result, out); err != nil {
			t.Fatalf("MCP tool %s result decode: %v payload=%s", tool, err, envelope.Result)
		}
	}
}
