package agenttools

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	browsernode "github.com/WW-AI-Lab/Agent-RPA/api/proto"
	"github.com/WW-AI-Lab/Agent-RPA/internal/orchestrator"
)

type semanticCaptureExplore struct {
	*pumpFakeExplore
	requests []orchestrator.ActRequest
	results  []*orchestrator.ActResult
	err      error
}

func (f *semanticCaptureExplore) Act(_ context.Context, _ string, req orchestrator.ActRequest) (*orchestrator.ActResult, error) {
	f.requests = append(f.requests, req)
	var result *orchestrator.ActResult
	if len(f.results) > 0 {
		result = f.results[0]
		f.results = f.results[1:]
	}
	return result, f.err
}

func TestActSchemaExposesSafeSemanticContract(t *testing.T) {
	reg, err := NewToolset(Deps{})
	if err != nil {
		t.Fatalf("NewToolset: %v", err)
	}
	var schema map[string]any
	for _, tool := range reg.Tools() {
		if tool.Name == "act" {
			schema = tool.InputSchema
		}
	}
	if schema == nil {
		t.Fatal("act schema 未注册")
	}
	raw, _ := json.Marshal(schema)
	contract := string(raw)
	for _, field := range []string{
		`"action_id"`, `"snapshot_id"`, `"epoch"`, `"deadline_unix_ms"`,
		`"wait_policy"`, `"postcondition"`, `"require_focus"`, `"importance"`,
		`"select"`, `"value"`, `"label"`, `"index"`,
		`"scroll"`, `"direction"`, `"distance"`, `"unit"`,
		`"container_ref"`, `"scroll_into_view_ref"`, `"reading_intent"`,
		`"option"`, `"delta"`,
	} {
		if !strings.Contains(contract, field) {
			t.Errorf("act schema 缺字段 %s: %s", field, contract)
		}
	}
	for _, forbidden := range []string{`"evidence"`, `"trajectory"`, `"timing"`, `"timestamp_ms"`} {
		if strings.Contains(contract, forbidden) {
			t.Errorf("act schema 暴露逐帧/证据字段 %s: %s", forbidden, contract)
		}
	}
}

func TestActToolPreservesSelectIntentAndOutcome(t *testing.T) {
	state := readyActionPageState()
	fake := &semanticCaptureExplore{
		pumpFakeExplore: &pumpFakeExplore{},
		results: []*orchestrator.ActResult{{
			StepID: "step-select", PageState: state,
			Outcome: &browsernode.ActionOutcome{
				ActionId: "action-select", TerminalState: browsernode.ActionTerminalState_ACTION_TERMINAL_STATE_ASSERTED,
				ExpectedEpoch: 7, ObservedEpoch: 8,
				SideEffectState:    browsernode.SideEffectState_SIDE_EFFECT_STATE_COMPLETE,
				NavigationState:    browsernode.ActionNavigationState_ACTION_NAVIGATION_STATE_COMPLETED,
				StabilityState:     browsernode.ActionStabilityState_ACTION_STABILITY_STATE_STABLE,
				PostconditionState: browsernode.ActionPostconditionState_ACTION_POSTCONDITION_STATE_ASSERTED,
				InputEventCount:    1, InputPath: browsernode.ActionInputPath_ACTION_INPUT_PATH_CDP_FALLBACK,
				SelectedValue: "enterprise", SelectInputEvents: 1, SelectChangeEvents: 1, PageState: state,
			},
		}},
	}
	reg, err := NewToolset(Deps{Explore: fake})
	if err != nil {
		t.Fatalf("NewToolset: %v", err)
	}
	payload, err := reg.Dispatch(context.Background(), &Call{Tool: "act", Args: map[string]any{
		"session": "run-7", "action": "select", "action_id": "action-select",
		"snapshot_id": "snap-7", "epoch": float64(7), "ref": float64(42),
		"select":           map[string]any{"value": "enterprise"},
		"deadline_unix_ms": float64(4_102_444_800_000),
		"wait_policy":      map[string]any{"until": "networkidle", "timeout_ms": float64(2500)},
		"postcondition":    map[string]any{"expression": `value("#plan") == "enterprise"`},
		"require_focus":    false, "importance": "high",
	}})
	if err != nil {
		t.Fatalf("act(select): %v", err)
	}
	if len(fake.requests) != 1 {
		t.Fatalf("Act 调用数 = %d, want 1", len(fake.requests))
	}
	req := fake.requests[0]
	if req.ActionID != "action-select" || req.ExpectedSnapshotID != "snap-7" || req.ExpectedEpoch != 7 ||
		req.Select.GetValue() != "enterprise" || req.WaitPolicy.GetUntil() != browsernode.WaitPolicy_UNTIL_NETWORKIDLE ||
		req.WaitPolicy.GetTimeoutMs() != 2500 || req.Postcondition.GetExpression() == "" || req.Importance != "high" {
		t.Fatalf("select 安全语义丢失: %+v", req)
	}
	if req.PolicyApproved == nil || !*req.PolicyApproved {
		t.Fatalf("新 inbound 未在安全门后显式批准策略: %+v", req.PolicyApproved)
	}
	out := payload.(actToolResult)
	if out.Outcome == nil || out.Outcome.TerminalState != "asserted" || out.Outcome.SelectedValue != "enterprise" ||
		out.Outcome.SelectInputEvents != 1 || out.Outcome.SelectChangeEvents != 1 || out.Outcome.ObservedEpoch != 8 {
		t.Fatalf("ActionOutcome 投影不完整: %+v", out.Outcome)
	}
	if out.PageState["snapshot_id"] != "snap-8" || out.PageState["status"] != "ready" {
		t.Fatalf("PageState 投影不完整: %+v", out.PageState)
	}
}

func TestActToolPreservesScrollIntent(t *testing.T) {
	state := readyActionPageState()
	fake := &semanticCaptureExplore{
		pumpFakeExplore: &pumpFakeExplore{},
		results: []*orchestrator.ActResult{{
			StepID: "step-scroll", PageState: state,
			Outcome: &browsernode.ActionOutcome{
				ActionId: "action-scroll", TerminalState: browsernode.ActionTerminalState_ACTION_TERMINAL_STATE_STABLE,
				ExpectedEpoch: 7, ObservedEpoch: 8,
				SideEffectState:    browsernode.SideEffectState_SIDE_EFFECT_STATE_COMPLETE,
				NavigationState:    browsernode.ActionNavigationState_ACTION_NAVIGATION_STATE_NOT_STARTED,
				StabilityState:     browsernode.ActionStabilityState_ACTION_STABILITY_STATE_STABLE,
				PostconditionState: browsernode.ActionPostconditionState_ACTION_POSTCONDITION_STATE_NOT_REQUESTED,
				InputEventCount:    4, InputPath: browsernode.ActionInputPath_ACTION_INPUT_PATH_CDP_FALLBACK,
				ActualScrollDeltaY: 1200, ActualScrollPositionY: 1800,
				ActualScrollContainer: &browsernode.ElementRef{Id: 51}, PageState: state,
			},
		}},
	}
	reg, _ := NewToolset(Deps{Explore: fake})
	payload, err := reg.Dispatch(context.Background(), &Call{Tool: "act", Args: map[string]any{
		"session": "run-7", "action": "scroll", "action_id": "action-scroll",
		"snapshot_id": "snap-7", "epoch": float64(7),
		"scroll": map[string]any{
			"direction": "down", "distance": float64(1200), "unit": "css_pixel",
			"container_ref": float64(51), "scroll_into_view_ref": float64(52), "reading_intent": true,
		},
	}})
	if err != nil {
		t.Fatalf("act(scroll): %v", err)
	}
	req := fake.requests[0]
	if req.Scroll.GetDirection() != browsernode.ScrollDirection_SCROLL_DIRECTION_DOWN || req.Scroll.GetDistance() != 1200 ||
		req.Scroll.GetUnit() != browsernode.ScrollUnit_SCROLL_UNIT_CSS_PIXEL || req.Scroll.GetContainer().GetId() != 51 ||
		req.Scroll.GetContainer().GetSnapshotId() != "snap-7" || req.Scroll.GetScrollIntoViewTarget().GetId() != 52 ||
		!req.Scroll.GetReadingIntent() {
		t.Fatalf("scroll 安全语义丢失: %+v", req.Scroll)
	}
	out := payload.(actToolResult)
	if out.Outcome.ActualScrollDeltaY != 1200 || out.Outcome.ActualScrollContainer != 51 || out.Outcome.InputEventCount != 4 {
		t.Fatalf("scroll outcome 投影不完整: %+v", out.Outcome)
	}
}

func TestSelectMutualExclusionAndLegacyCompatibility(t *testing.T) {
	for _, selector := range []map[string]any{
		{"value": "x"}, {"label": "X"}, {"index": float64(0)},
	} {
		parsed, _, err := parseSelectOption(map[string]any{"select": selector})
		if err != nil || parsed == nil {
			t.Fatalf("selector=%v parse=%v err=%v", selector, parsed, err)
		}
	}
	if _, _, err := parseSelectOption(map[string]any{"select": map[string]any{"value": "x", "label": "X"}}); err == nil {
		t.Fatal("select value/label 同时提供应拒绝")
	}
	if _, _, err := parseSelectOption(map[string]any{"select": map[string]any{"value": "x"}, "option": "legacy"}); err == nil {
		t.Fatal("新 select 与 legacy option 同时提供应拒绝")
	}
	if parsed, legacy, err := parseSelectOption(map[string]any{"option": "legacy"}); err != nil || parsed.GetValue() != "legacy" || legacy != "legacy" {
		t.Fatalf("legacy option 应兼容，parsed=%v legacy=%q err=%v", parsed, legacy, err)
	}
}

func TestSemanticActParserRejectsIncompleteLeasesAndScrolls(t *testing.T) {
	for _, args := range []map[string]any{
		{"snapshot_id": "snap-1"},
		{"epoch": float64(1)},
		{"epoch": float64(0)},
		{"deadline_unix_ms": float64(0)},
		{"scroll": map[string]any{"direction": "down"}},
		{"scroll": map[string]any{"distance": float64(100)}},
		{"scroll": map[string]any{"container_ref": float64(7)}},
	} {
		if _, err := parseCompleteSemanticActArgs(args); err == nil {
			t.Fatalf("不完整安全语义应拒绝: %+v", args)
		}
	}
	parsed, err := parseCompleteSemanticActArgs(map[string]any{
		"snapshot_id": "snap-1", "epoch": float64(1),
		"scroll": map[string]any{"scroll_into_view_ref": float64(7)},
	})
	if err != nil || parsed.Scroll.GetScrollIntoViewTarget().GetId() != 7 {
		t.Fatalf("纯 scroll_into_view 应保留: parsed=%+v err=%v", parsed.Scroll, err)
	}
}

func TestActionOutcomeWithPageStatePreservesLatestLease(t *testing.T) {
	original := &browsernode.ActionOutcome{
		ActionId: "late-driver-reject", TerminalState: browsernode.ActionTerminalState_ACTION_TERMINAL_STATE_REJECTED,
		ErrorCode: browsernode.ActionErrorCode_ACTION_ERROR_CODE_STALE_REF,
	}
	state := readyActionPageState()
	got := actionOutcomeWithPageState(original, state)
	if got == original || got.GetPageState().GetSnapshotId() != state.GetSnapshotId() || got.GetObservedEpoch() != state.GetEpoch() {
		t.Fatalf("driver late reject 未补入最新可信 lease: %+v", got)
	}
	state.SnapshotId = "mutated"
	if got.GetPageState().GetSnapshotId() == "mutated" || original.GetPageState() != nil {
		t.Fatalf("补入 lease 必须深拷贝且不得修改原 outcome: got=%+v original=%+v", got, original)
	}
}

func TestActionOutcomeMapperStableCodesAndDetails(t *testing.T) {
	cases := []struct {
		name      string
		code      browsernode.ActionErrorCode
		terminal  browsernode.ActionTerminalState
		post      browsernode.ActionPostconditionState
		duplicate bool
		want      Code
	}{
		{"stale", browsernode.ActionErrorCode_ACTION_ERROR_CODE_STALE_REF, browsernode.ActionTerminalState_ACTION_TERMINAL_STATE_REJECTED, browsernode.ActionPostconditionState_ACTION_POSTCONDITION_STATE_UNKNOWN, false, CodeActionStaleRef},
		{"blocked", browsernode.ActionErrorCode_ACTION_ERROR_CODE_BLOCKED, browsernode.ActionTerminalState_ACTION_TERMINAL_STATE_REJECTED, browsernode.ActionPostconditionState_ACTION_POSTCONDITION_STATE_UNKNOWN, false, CodeActionBlocked},
		{"not-actionable", browsernode.ActionErrorCode_ACTION_ERROR_CODE_TARGET_NOT_ACTIONABLE, browsernode.ActionTerminalState_ACTION_TERMINAL_STATE_REJECTED, browsernode.ActionPostconditionState_ACTION_POSTCONDITION_STATE_UNKNOWN, false, CodeActionNotActionable},
		{"focus-lost", browsernode.ActionErrorCode_ACTION_ERROR_CODE_FOCUS_LOST, browsernode.ActionTerminalState_ACTION_TERMINAL_STATE_FAILED, browsernode.ActionPostconditionState_ACTION_POSTCONDITION_STATE_UNKNOWN, false, CodeActionFocusLost},
		{"cancelled", browsernode.ActionErrorCode_ACTION_ERROR_CODE_CANCELLED, browsernode.ActionTerminalState_ACTION_TERMINAL_STATE_CANCELLED, browsernode.ActionPostconditionState_ACTION_POSTCONDITION_STATE_UNKNOWN, false, CodeActionCancelled},
		{"timeout", browsernode.ActionErrorCode_ACTION_ERROR_CODE_TIMEOUT, browsernode.ActionTerminalState_ACTION_TERMINAL_STATE_TIMEOUT, browsernode.ActionPostconditionState_ACTION_POSTCONDITION_STATE_UNKNOWN, false, CodeActionTimeout},
		{"assertion", browsernode.ActionErrorCode_ACTION_ERROR_CODE_ASSERTION_FAILED, browsernode.ActionTerminalState_ACTION_TERMINAL_STATE_FAILED, browsernode.ActionPostconditionState_ACTION_POSTCONDITION_STATE_FAILED, false, CodeActionAssertionFailed},
		{"duplicate", browsernode.ActionErrorCode_ACTION_ERROR_CODE_DUPLICATE, browsernode.ActionTerminalState_ACTION_TERMINAL_STATE_FAILED, browsernode.ActionPostconditionState_ACTION_POSTCONDITION_STATE_UNKNOWN, true, CodeActionDuplicate},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			outcome := &browsernode.ActionOutcome{
				ActionId: "action-7", TerminalState: tc.terminal, ErrorCode: tc.code, Duplicate: tc.duplicate,
				ExpectedEpoch: 7, ObservedEpoch: 8, SideEffectState: browsernode.SideEffectState_SIDE_EFFECT_STATE_NONE,
				PostconditionState: tc.post, Retryable: true, PageState: readyActionPageState(),
			}
			got := ActionToolError("run-7", outcome)
			if got == nil || got.Code != tc.want || got.SessionID != "run-7" || got.Epoch != 8 || len(got.Details) != 1 {
				t.Fatalf("mapper = %+v, want code=%s", got, tc.want)
			}
			if got.Details[0]["action_id"] != "action-7" || got.Details[0]["side_effect_state"] != "none" ||
				got.Details[0]["observed_epoch"] != float64(8) || got.Details[0]["retryable"] != true ||
				got.ActionID != "action-7" || got.ExpectedEpoch != 7 || got.ObservedEpoch != 8 ||
				got.SideEffectState != "none" || !got.Retryable {
				t.Fatalf("mapper details 不完整: %+v", got.Details)
			}
		})
	}
	stableDuplicate := &browsernode.ActionOutcome{
		ActionId: "action-ok", Duplicate: true, ErrorCode: browsernode.ActionErrorCode_ACTION_ERROR_CODE_DUPLICATE,
		TerminalState:      browsernode.ActionTerminalState_ACTION_TERMINAL_STATE_STABLE,
		StabilityState:     browsernode.ActionStabilityState_ACTION_STABILITY_STATE_STABLE,
		PostconditionState: browsernode.ActionPostconditionState_ACTION_POSTCONDITION_STATE_NOT_REQUESTED,
	}
	if got := ActionToolError("run-7", stableDuplicate); got != nil {
		t.Fatalf("stable duplicate 查询不得改写为错误: %+v", got)
	}
	malformedStable := &browsernode.ActionOutcome{
		ActionId: "action-incomplete", TerminalState: browsernode.ActionTerminalState_ACTION_TERMINAL_STATE_STABLE,
		StabilityState: browsernode.ActionStabilityState_ACTION_STABILITY_STATE_WAITING,
	}
	if got := ActionToolError("run-7", malformedStable); got == nil || got.Code != Code("ACTION_INCOMPLETE") {
		t.Fatalf("仅有 stable 名称不得晋升成功: %+v", got)
	}
}

func TestActPayloadRedactsInputSecretEvidenceAndTiming(t *testing.T) {
	state := readyActionPageState()
	state.Url = "https://example.test/?q=input-plaintext-must-not-return"
	state.Title = "raw-evidence-must-not-serialize"
	state.PrimaryReason = "raw-evidence-must-not-serialize"
	state.Blockers = []*browsernode.PageBlocker{{
		Kind: browsernode.BlockerKind_BLOCKER_KIND_GLOBAL_MODAL, Blocking: true,
		Reason: "raw-evidence-must-not-serialize",
	}}
	result := func(id string) *orchestrator.ActResult {
		return &orchestrator.ActResult{StepID: "step-" + id, DomSummary: "raw-evidence-must-not-serialize",
			AxTree: []orchestrator.AxNodeView{{Ref: 1, Name: "raw-evidence-must-not-serialize"}}, PageState: state,
			Outcome: &browsernode.ActionOutcome{
				ActionId: id, TerminalState: browsernode.ActionTerminalState_ACTION_TERMINAL_STATE_STABLE,
				Stages:        []*browsernode.ActionStage{{Phase: browsernode.ActionPhase_ACTION_PHASE_STABLE, TimestampMs: 4_102_444_800_000}},
				ExpectedEpoch: 7, ObservedEpoch: 8,
				SideEffectState:    browsernode.SideEffectState_SIDE_EFFECT_STATE_COMPLETE,
				StabilityState:     browsernode.ActionStabilityState_ACTION_STABILITY_STATE_STABLE,
				PostconditionState: browsernode.ActionPostconditionState_ACTION_POSTCONDITION_STATE_NOT_REQUESTED,
				PageState:          state,
			}}
	}
	fake := &semanticCaptureExplore{pumpFakeExplore: &pumpFakeExplore{}, results: []*orchestrator.ActResult{result("plain"), result("secret")}}
	reg, _ := NewToolset(Deps{Explore: fake})
	plainPayload, err := reg.Dispatch(context.Background(), &Call{Tool: "act", Args: map[string]any{
		"session": "run-7", "action": "type", "text": "input-plaintext-must-not-return",
	}})
	if err != nil {
		t.Fatalf("plain act: %v", err)
	}
	secretPayload, err := reg.Dispatch(context.Background(), &Call{Tool: "act", Args: map[string]any{
		"session": "run-7", "action": "type", "secret_ref": "%vault:private.login%",
	}})
	if err != nil {
		t.Fatalf("secret act: %v", err)
	}
	raw, _ := json.Marshal([]any{plainPayload, secretPayload})
	serialized := string(raw)
	for _, forbidden := range []string{
		"input-plaintext-must-not-return", "private.login", "raw-evidence-must-not-serialize",
		"timestamp_ms", "trajectory", "timing",
	} {
		if strings.Contains(serialized, forbidden) {
			t.Fatalf("act payload 泄漏 %q: %s", forbidden, serialized)
		}
	}
	if len(fake.requests) != 2 || fake.requests[1].SecretRef != "%vault:private.login%" || fake.requests[1].Text != "" {
		t.Fatalf("secretRef 未保持占位专用通道: %+v", fake.requests)
	}

	_, err = reg.Dispatch(context.Background(), &Call{Tool: "act", Args: map[string]any{
		"session": "run-7", "action": "type", "text": "x", "secret_ref": "%vault:private.login%",
	}})
	toolErr, ok := err.(*ToolError)
	if !ok || toolErr.Code != CodeSecretRejected || strings.Contains(err.Error(), "private.login") {
		t.Fatalf("双通道机密应无值回显地拒绝: %v", err)
	}
}

func readyActionPageState() *browsernode.PageState {
	return &browsernode.PageState{
		Status:     browsernode.PageStateStatus_PAGE_STATE_STATUS_READY,
		SnapshotId: "snap-8", Epoch: 8, Url: "https://example.test/", Title: "Ready",
	}
}
