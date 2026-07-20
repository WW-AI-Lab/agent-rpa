package agenttools

// actionoutcome.go owns the agent-facing semantic action contract.  It keeps
// MCP/REST adapters from reimplementing proto enum mapping, and deliberately
// projects only semantic summaries: no input text, secretRef, raw evidence,
// per-frame trajectory, or timing samples cross this boundary.

import (
	"encoding/json"
	"fmt"
	"math"
	"regexp"
	"strings"

	browsernode "github.com/WW-AI-Lab/Agent-RPA/api/proto"
	"github.com/WW-AI-Lab/Agent-RPA/internal/recorder"
	"github.com/WW-AI-Lab/Agent-RPA/pkg/skillpkg"
)

var toolVaultRef = regexp.MustCompile(`^%vault:[^%\s]+%$`)

// CodeActionTargetNotActionable preserves the proto-aligned public spelling
// while envelope.go keeps the shorter Go identifier.
const CodeActionTargetNotActionable = CodeActionNotActionable

// ActionStageView is the safe, stable projection of one action state-machine
// transition. Timestamp samples are deliberately omitted.
type ActionStageView struct {
	Phase string `json:"phase"`
}

// ActionElementRefView identifies the scroll container actually used without
// exposing a selector or a guessed coordinate.
type ActionElementRefView struct {
	Ref        int64  `json:"ref"`
	SnapshotID string `json:"snapshot_id,omitempty"`
	Epoch      uint64 `json:"epoch,omitempty"`
}

// ActionOutcomeView is the single MCP/REST-safe projection of BrowserNode's
// ActionOutcome. CompletionState is the furthest reported state-machine phase;
// it is intentionally separate from TerminalState and business success.
type ActionOutcomeView struct {
	ActionID              string                `json:"action_id"`
	TerminalState         string                `json:"terminal_state"`
	CompletionState       string                `json:"completion_state"`
	Stages                []ActionStageView     `json:"stages,omitempty"`
	ExpectedEpoch         uint64                `json:"expected_epoch"`
	ObservedEpoch         uint64                `json:"observed_epoch"`
	SideEffectState       string                `json:"side_effect_state"`
	NavigationState       string                `json:"navigation_state"`
	StabilityState        string                `json:"stability_state"`
	PostconditionState    string                `json:"postcondition_state"`
	ErrorCode             string                `json:"error_code"`
	SemanticCode          Code                  `json:"semantic_code"`
	Retryable             bool                  `json:"retryable"`
	Duplicate             bool                  `json:"duplicate"`
	Degraded              bool                  `json:"degraded"`
	InputEventCount       uint32                `json:"input_event_count"`
	InputPath             string                `json:"input_path"`
	CharactersInput       uint32                `json:"characters_input,omitempty"`
	SelectedValue         string                `json:"selected_value,omitempty"`
	SelectInputEvents     uint32                `json:"select_input_events,omitempty"`
	SelectChangeEvents    uint32                `json:"select_change_events,omitempty"`
	ActualScrollDeltaX    float64               `json:"actual_scroll_delta_x,omitempty"`
	ActualScrollDeltaY    float64               `json:"actual_scroll_delta_y,omitempty"`
	ActualScrollPosX      float64               `json:"actual_scroll_position_x,omitempty"`
	ActualScrollPosY      float64               `json:"actual_scroll_position_y,omitempty"`
	ActualScrollContainer int64                 `json:"actual_scroll_container_ref,omitempty"`
	ActualContainerLease  *ActionElementRefView `json:"actual_scroll_container,omitempty"`
	PageState             map[string]any        `json:"page_state,omitempty"`
}

// ActionSemanticCode maps the wire enum to the stable public semantic code.
// Unknown stays explicit rather than being promoted to success.
func ActionSemanticCode(code browsernode.ActionErrorCode) Code {
	if code == browsernode.ActionErrorCode_ACTION_ERROR_CODE_UNKNOWN {
		return Code("ACTION_UNKNOWN")
	}
	return Code("ACTION_" + strings.TrimPrefix(code.String(), "ACTION_ERROR_CODE_"))
}

// ProjectActionOutcome is the exported projection shared by agenttools and
// transport adapters. It never returns the original proto or raw evidence.
func ProjectActionOutcome(out *browsernode.ActionOutcome) *ActionOutcomeView {
	if out == nil {
		return nil
	}
	stages := make([]ActionStageView, 0, len(out.GetStages()))
	completion := "unknown"
	maxPhase := browsernode.ActionPhase_ACTION_PHASE_UNKNOWN
	for _, stage := range out.GetStages() {
		if stage == nil {
			continue
		}
		phase := publicActionPhaseName(stage.GetPhase())
		stages = append(stages, ActionStageView{Phase: phase})
		if stage.GetPhase() > maxPhase {
			maxPhase = stage.GetPhase()
			completion = phase
		}
	}
	if maxPhase == browsernode.ActionPhase_ACTION_PHASE_UNKNOWN {
		completion = completionFromTerminal(out.GetTerminalState())
	}
	view := &ActionOutcomeView{
		ActionID: out.GetActionId(), TerminalState: publicActionTerminalName(out.GetTerminalState()),
		CompletionState: completion, Stages: stages,
		ExpectedEpoch: out.GetExpectedEpoch(), ObservedEpoch: out.GetObservedEpoch(),
		SideEffectState:    publicActionSideEffectName(out.GetSideEffectState()),
		NavigationState:    publicActionNavigationName(out.GetNavigationState()),
		StabilityState:     publicActionStabilityName(out.GetStabilityState()),
		PostconditionState: publicActionPostconditionName(out.GetPostconditionState()),
		ErrorCode:          publicActionErrorName(out.GetErrorCode()), SemanticCode: ActionSemanticCode(out.GetErrorCode()),
		Retryable: out.GetRetryable(), Duplicate: out.GetDuplicate(), Degraded: out.GetDegraded(),
		InputEventCount: out.GetInputEventCount(), InputPath: publicActionInputPathName(out.GetInputPath()),
		CharactersInput: out.GetCharactersInput(), SelectedValue: out.GetSelectedValue(),
		SelectInputEvents: out.GetSelectInputEvents(), SelectChangeEvents: out.GetSelectChangeEvents(),
		ActualScrollDeltaX: out.GetActualScrollDeltaX(), ActualScrollDeltaY: out.GetActualScrollDeltaY(),
		ActualScrollPosX: out.GetActualScrollPositionX(), ActualScrollPosY: out.GetActualScrollPositionY(),
	}
	if ref := out.GetActualScrollContainer(); ref != nil {
		view.ActualScrollContainer = ref.GetId()
		view.ActualContainerLease = &ActionElementRefView{Ref: ref.GetId(), SnapshotID: ref.GetSnapshotId(), Epoch: ref.GetEpoch()}
	}
	if out.GetPageState() != nil {
		view.PageState = actionPageStateProjection(out.GetPageState())
	}
	if out.GetDuplicate() {
		view.SemanticCode = Code("ACTION_DUPLICATE")
	}
	return view
}

// ActionToolError maps an unsuccessful outcome to the common ToolError
// envelope. A legacy empty response remains an unknown/degraded result payload
// so callers can inspect it; it is never promoted to stable/asserted.
func ActionToolError(sessionID string, out *browsernode.ActionOutcome) *ToolError {
	if out == nil || legacyDegradedView(out) {
		return nil
	}
	code, failed := semanticFailureCode(out)
	if !failed {
		return nil
	}
	view := ProjectActionOutcome(out)
	view.SemanticCode = code
	details := actionOutcomeDetail(view)
	epoch := out.GetObservedEpoch()
	snapshotID := ""
	if state := out.GetPageState(); state != nil {
		snapshotID = state.GetSnapshotId()
		if epoch == 0 {
			epoch = state.GetEpoch()
		}
	}
	return &ToolError{
		Code: code, Message: "动作未达到安全成功终态",
		RunID: sessionID, SessionID: sessionID,
		Reason:     strings.ToLower(strings.TrimPrefix(string(code), "ACTION_")),
		SnapshotID: snapshotID, Epoch: epoch,
		Details:            []map[string]any{details},
		ActionID:           view.ActionID,
		ExpectedEpoch:      view.ExpectedEpoch,
		ObservedEpoch:      view.ObservedEpoch,
		TerminalState:      view.TerminalState,
		SideEffectState:    view.SideEffectState,
		NavigationState:    view.NavigationState,
		StabilityState:     view.StabilityState,
		PostconditionState: view.PostconditionState,
		InputPath:          view.InputPath,
		InputEventCount:    view.InputEventCount,
		Retryable:          view.Retryable,
		Duplicate:          view.Duplicate,
		Degraded:           view.Degraded,
	}
}

func semanticFailureCode(out *browsernode.ActionOutcome) (Code, bool) {
	if successfulProjectedOutcome(out) {
		return "", false
	}
	if out.GetDuplicate() || out.GetErrorCode() == browsernode.ActionErrorCode_ACTION_ERROR_CODE_DUPLICATE {
		return Code("ACTION_DUPLICATE"), true
	}
	if out.GetErrorCode() != browsernode.ActionErrorCode_ACTION_ERROR_CODE_UNKNOWN {
		return ActionSemanticCode(out.GetErrorCode()), true
	}
	switch out.GetTerminalState() {
	case browsernode.ActionTerminalState_ACTION_TERMINAL_STATE_REJECTED:
		return Code("ACTION_REJECTED"), true
	case browsernode.ActionTerminalState_ACTION_TERMINAL_STATE_CANCELLED:
		return Code("ACTION_CANCELLED"), true
	case browsernode.ActionTerminalState_ACTION_TERMINAL_STATE_TIMEOUT:
		return Code("ACTION_TIMEOUT"), true
	case browsernode.ActionTerminalState_ACTION_TERMINAL_STATE_FAILED:
		if out.GetPostconditionState() == browsernode.ActionPostconditionState_ACTION_POSTCONDITION_STATE_FAILED {
			return Code("ACTION_ASSERTION_FAILED"), true
		}
		return Code("ACTION_FAILED"), true
	case browsernode.ActionTerminalState_ACTION_TERMINAL_STATE_STABLE,
		browsernode.ActionTerminalState_ACTION_TERMINAL_STATE_ASSERTED:
		// 终态名称本身不构成成功；稳定性和 postcondition 必须形成
		// successfulProjectedOutcome 所定义的完整组合。
		return Code("ACTION_INCOMPLETE"), true
	default:
		return Code("ACTION_INCOMPLETE"), true
	}
}

func successfulProjectedOutcome(out *browsernode.ActionOutcome) bool {
	if out == nil || out.GetDegraded() {
		return false
	}
	switch out.GetTerminalState() {
	case browsernode.ActionTerminalState_ACTION_TERMINAL_STATE_STABLE:
		return out.GetStabilityState() == browsernode.ActionStabilityState_ACTION_STABILITY_STATE_STABLE &&
			out.GetPostconditionState() == browsernode.ActionPostconditionState_ACTION_POSTCONDITION_STATE_NOT_REQUESTED
	case browsernode.ActionTerminalState_ACTION_TERMINAL_STATE_ASSERTED:
		return out.GetStabilityState() == browsernode.ActionStabilityState_ACTION_STABILITY_STATE_STABLE &&
			out.GetPostconditionState() == browsernode.ActionPostconditionState_ACTION_POSTCONDITION_STATE_ASSERTED
	default:
		return false
	}
}

func legacyDegradedView(out *browsernode.ActionOutcome) bool {
	return out.GetDegraded() && out.GetTerminalState() == browsernode.ActionTerminalState_ACTION_TERMINAL_STATE_UNKNOWN &&
		out.GetErrorCode() == browsernode.ActionErrorCode_ACTION_ERROR_CODE_UNKNOWN && len(out.GetStages()) == 0
}

func actionOutcomeDetail(view *ActionOutcomeView) map[string]any {
	if view == nil {
		return nil
	}
	raw, _ := json.Marshal(view)
	detail := map[string]any{}
	_ = json.Unmarshal(raw, &detail)
	return detail
}

// actionPageStateProjection 只返回下一次安全决策所需的结构状态。URL、title、
// document identity 与 blocker reason 都可能反射刚输入的内容或页面 evidence；
// 需要这些事实时必须重新 observe，不能经 action outcome 偷渡。
func actionPageStateProjection(state *browsernode.PageState) map[string]any {
	if state == nil {
		return map[string]any{"status": "unknown", "blocked": true}
	}
	out := map[string]any{
		"status":      pageStateStatusName(state.GetStatus()),
		"snapshot_id": state.GetSnapshotId(),
		"epoch":       state.GetEpoch(),
		"blocked":     state.GetBlocked(),
	}
	blockers := make([]map[string]any, 0, len(state.GetBlockers()))
	for _, blocker := range state.GetBlockers() {
		if blocker == nil {
			continue
		}
		blockers = append(blockers, map[string]any{
			"kind":     publicEnumName(blocker.GetKind().String(), "BLOCKER_KIND_"),
			"blocking": blocker.GetBlocking(),
		})
	}
	if len(blockers) > 0 {
		out["blockers"] = blockers
	}
	return out
}

type completeSemanticActArgs struct {
	ActionID       string
	SnapshotID     string
	Epoch          uint64
	DeadlineUnixMS int64
	WaitPolicy     *browsernode.WaitPolicy
	Postcondition  *browsernode.Assertion
	RequireFocus   bool
	Focused        bool
	PolicyApproved bool
	Importance     string
	Select         *browsernode.SelectOption
	Scroll         *browsernode.ScrollIntent
	LegacyOption   string
	LegacyDelta    int64
}

func semanticActionInputSchema() map[string]any {
	selectObject := map[string]any{
		"type": "object", "additionalProperties": false,
		"properties": map[string]any{
			"value": map[string]any{"type": "string"},
			"label": map[string]any{"type": "string"},
			"index": map[string]any{"type": "integer", "minimum": 0},
		},
		"oneOf": []any{
			map[string]any{"required": []any{"value"}},
			map[string]any{"required": []any{"label"}},
			map[string]any{"required": []any{"index"}},
		},
	}
	scrollObject := map[string]any{
		"type": "object", "additionalProperties": false,
		"properties": map[string]any{
			"direction":            map[string]any{"type": "string", "enum": []any{"up", "down", "left", "right"}},
			"distance":             map[string]any{"type": "number", "exclusiveMinimum": 0},
			"unit":                 map[string]any{"type": "string", "enum": []any{"css_pixel", "viewport", "page"}},
			"container":            map[string]any{"type": "integer", "minimum": 1},
			"container_ref":        map[string]any{"type": "integer", "minimum": 1, "description": "container 的兼容别名"},
			"scroll_into_view":     map[string]any{"type": "integer", "minimum": 1},
			"scroll_into_view_ref": map[string]any{"type": "integer", "minimum": 1, "description": "scroll_into_view 的兼容别名"},
			"reading_intent":       map[string]any{"type": "boolean"},
		},
	}
	waitObject := map[string]any{
		"type": "object", "additionalProperties": false,
		"properties": map[string]any{
			"until":      map[string]any{"type": "string", "enum": []any{"load", "domcontentloaded", "networkidle"}},
			"timeout_ms": map[string]any{"type": "integer", "minimum": 1},
		},
	}
	postconditionObject := map[string]any{
		"type": "object", "additionalProperties": false,
		"properties": map[string]any{"expression": map[string]any{"type": "string"}},
		"required":   []any{"expression"},
	}
	return objectSchema(map[string]any{
		"session":          map[string]any{"type": "string"},
		"action":           map[string]any{"type": "string", "enum": []any{"navigate", "click", "type", "select", "scroll", "wait"}},
		"action_id":        map[string]any{"type": "string", "description": "调用方生成的 attempt id；重复提交不得重复注入"},
		"snapshot_id":      map[string]any{"type": "string", "description": "observe 返回的不可变快照标识，须与 epoch 同时提供"},
		"epoch":            map[string]any{"type": "integer", "minimum": 1},
		"intent":           map[string]any{"type": "string"},
		"ref":              map[string]any{"type": "integer", "minimum": 1},
		"text":             map[string]any{"type": "string"},
		"secret_ref":       map[string]any{"type": "string", "description": "机密输入的 %vault:<path>% 引用"},
		"url":              map[string]any{"type": "string"},
		"select":           selectObject,
		"option":           map[string]any{"oneOf": []any{map[string]any{"type": "string"}, selectObject}, "description": "select 选项；字符串仅为 legacy value 兼容"},
		"scroll":           scrollObject,
		"deadline_unix_ms": map[string]any{"type": "integer", "minimum": 1},
		"deadline":         map[string]any{"type": "integer", "minimum": 1, "description": "deadline_unix_ms 的兼容别名"},
		"wait_policy":      waitObject,
		"postcondition":    postconditionObject,
		"require_focus":    map[string]any{"type": "boolean"},
		"importance":       map[string]any{"type": "string"},
		// Legacy fields remain discoverable during the additive migration.
		"delta":      map[string]any{"type": "integer"},
		"condition":  map[string]any{"type": "string"},
		"timeout_ms": map[string]any{"type": "integer", "minimum": 1},
	}, "session", "action")
}

func parseCompleteSemanticActArgs(args map[string]any) (completeSemanticActArgs, error) {
	out := completeSemanticActArgs{PolicyApproved: true}
	var err error
	if out.ActionID, err = argString(args, "action_id"); err != nil {
		return out, err
	}
	if out.SnapshotID, err = argString(args, "snapshot_id"); err != nil {
		return out, err
	}
	epoch, present, err := completeStrictInt64(args, "epoch")
	if err != nil {
		return out, err
	}
	if present && epoch <= 0 {
		return out, badArg("epoch", "必须是正整数")
	}
	out.Epoch = uint64(epoch)
	if (out.SnapshotID == "") != !present {
		return out, badArg("snapshot_id", "必须与非零 epoch 同时提供")
	}
	deadline, deadlinePresent, err := completeStrictInt64(args, "deadline_unix_ms")
	if err != nil {
		return out, err
	}
	alias, aliasPresent, err := completeStrictInt64(args, "deadline")
	if err != nil {
		return out, err
	}
	if deadlinePresent && aliasPresent {
		return out, badArg("deadline", "不能与 deadline_unix_ms 同时提供")
	}
	if aliasPresent {
		deadline = alias
	}
	if (deadlinePresent || aliasPresent) && deadline <= 0 {
		return out, badArg("deadline_unix_ms", "必须是正整数")
	}
	out.DeadlineUnixMS = deadline
	if out.Importance, err = argString(args, "importance"); err != nil {
		return out, err
	}
	if out.RequireFocus, _, err = completeOptionalBool(args, "require_focus"); err != nil {
		return out, err
	}
	// Focused is a runtime observation, not a caller assertion. New inbound
	// callers also cannot self-approve: primitives.go passes the explicit true
	// only after its action allowlist and I-5 gates have succeeded.
	out.Focused = false
	out.PolicyApproved = true
	if out.WaitPolicy, err = parseCompleteWaitPolicy(args); err != nil {
		return out, err
	}
	if out.Postcondition, err = parseCompletePostcondition(args); err != nil {
		return out, err
	}
	if out.Select, out.LegacyOption, err = parseSelectOption(args); err != nil {
		return out, err
	}
	if out.Scroll, out.LegacyDelta, err = parseScrollIntent(args, out.SnapshotID, out.Epoch); err != nil {
		return out, err
	}
	return out, nil
}

func parseSelectOption(args map[string]any) (*browsernode.SelectOption, string, error) {
	selectValue, hasSelect := args["select"]
	optionValue, hasOption := args["option"]
	if hasSelect && selectValue != nil && hasOption && optionValue != nil {
		return nil, "", badArg("select", "不能与 option 同时提供")
	}
	value := selectValue
	param := "select"
	if value == nil && hasOption {
		value, param = optionValue, "option"
	}
	if value == nil {
		return nil, "", nil
	}
	if legacy, ok := value.(string); ok {
		if legacy == "" {
			return nil, "", badArg(param, "不能为空")
		}
		return &browsernode.SelectOption{Selector: &browsernode.SelectOption_Value{Value: legacy}}, legacy, nil
	}
	m, ok := value.(map[string]any)
	if !ok {
		return nil, "", badArg(param, "必须是 value/label/index 对象")
	}
	count := 0
	var result *browsernode.SelectOption
	if raw, exists := m["value"]; exists {
		count++
		s, ok := raw.(string)
		if !ok || s == "" {
			return nil, "", badArg(param+".value", "必须是非空字符串")
		}
		result = &browsernode.SelectOption{Selector: &browsernode.SelectOption_Value{Value: s}}
	}
	if raw, exists := m["label"]; exists {
		count++
		s, ok := raw.(string)
		if !ok || s == "" {
			return nil, "", badArg(param+".label", "必须是非空字符串")
		}
		result = &browsernode.SelectOption{Selector: &browsernode.SelectOption_Label{Label: s}}
	}
	if _, exists := m["index"]; exists {
		count++
		index, _, err := completeStrictInt64(m, "index")
		if err != nil || index < 0 || index > int64(^uint32(0)) {
			return nil, "", badArg(param+".index", "必须是 uint32 范围内的整数")
		}
		result = &browsernode.SelectOption{Selector: &browsernode.SelectOption_Index{Index: uint32(index)}}
	}
	if count != 1 || len(m) != 1 {
		return nil, "", badArg(param, "必须且只能提供 value、label、index 之一")
	}
	return result, "", nil
}

func parseScrollIntent(args map[string]any, snapshotID string, epoch uint64) (*browsernode.ScrollIntent, int64, error) {
	delta, deltaPresent, err := completeStrictInt64(args, "delta")
	if err != nil {
		return nil, 0, err
	}
	raw, hasScroll := args["scroll"]
	if hasScroll && raw != nil && deltaPresent {
		return nil, 0, badArg("scroll", "不能与 legacy delta 同时提供")
	}
	if raw == nil {
		return nil, delta, nil
	}
	m, ok := raw.(map[string]any)
	if !ok {
		return nil, 0, badArg("scroll", "必须是对象")
	}
	if len(m) == 0 {
		return nil, 0, badArg("scroll", "不能为空对象")
	}
	out := &browsernode.ScrollIntent{}
	if direction, err := stringField(m, "direction"); err != nil {
		return nil, 0, badArg("scroll.direction", "%v", err)
	} else {
		switch direction {
		case "":
		case "up":
			out.Direction = browsernode.ScrollDirection_SCROLL_DIRECTION_UP
		case "down":
			out.Direction = browsernode.ScrollDirection_SCROLL_DIRECTION_DOWN
		case "left":
			out.Direction = browsernode.ScrollDirection_SCROLL_DIRECTION_LEFT
		case "right":
			out.Direction = browsernode.ScrollDirection_SCROLL_DIRECTION_RIGHT
		default:
			return nil, 0, badArg("scroll.direction", "必须是 up/down/left/right")
		}
	}
	if distance, present, err := optionalFloat64(m, "distance"); err != nil {
		return nil, 0, badArg("scroll.distance", "必须是数字")
	} else if present {
		if distance <= 0 {
			return nil, 0, badArg("scroll.distance", "必须大于 0")
		}
		out.Distance = distance
	}
	if unit, err := stringField(m, "unit"); err != nil {
		return nil, 0, badArg("scroll.unit", "%v", err)
	} else {
		switch unit {
		case "":
		case "css_pixel":
			out.Unit = browsernode.ScrollUnit_SCROLL_UNIT_CSS_PIXEL
		case "viewport":
			out.Unit = browsernode.ScrollUnit_SCROLL_UNIT_VIEWPORT
		case "page":
			out.Unit = browsernode.ScrollUnit_SCROLL_UNIT_PAGE
		default:
			return nil, 0, badArg("scroll.unit", "必须是 css_pixel/viewport/page")
		}
	}
	containerKey, err := exclusiveScrollAlias(m, "container", "container_ref")
	if err != nil {
		return nil, 0, err
	}
	if ref, present, err := completeStrictInt64(m, containerKey); err != nil || (present && ref <= 0) {
		return nil, 0, badArg("scroll.container", "必须是正整数 ref")
	} else if present {
		out.Container = &browsernode.ElementRef{Id: ref, SnapshotId: snapshotID, Epoch: epoch}
	}
	targetKey, err := exclusiveScrollAlias(m, "scroll_into_view", "scroll_into_view_ref")
	if err != nil {
		return nil, 0, err
	}
	if ref, present, err := completeStrictInt64(m, targetKey); err != nil || (present && ref <= 0) {
		return nil, 0, badArg("scroll.scroll_into_view", "必须是正整数 ref")
	} else if present {
		out.ScrollIntoViewTarget = &browsernode.ElementRef{Id: ref, SnapshotId: snapshotID, Epoch: epoch}
	}
	if reading, present, err := completeOptionalBool(m, "reading_intent"); err != nil {
		return nil, 0, badArg("scroll.reading_intent", "必须是布尔值")
	} else if present {
		out.ReadingIntent = reading
	}
	for key := range m {
		switch key {
		case "direction", "distance", "unit", "container", "container_ref", "scroll_into_view", "scroll_into_view_ref", "reading_intent":
		default:
			return nil, 0, badArg("scroll."+key, "不是支持的 scroll 字段")
		}
	}
	hasDirection := out.GetDirection() != browsernode.ScrollDirection_SCROLL_DIRECTION_UNKNOWN
	hasDistance := out.GetDistance() > 0
	if hasDirection != hasDistance {
		return nil, 0, badArg("scroll", "direction 与 distance 必须同时提供")
	}
	if !hasDirection && out.GetScrollIntoViewTarget() == nil {
		return nil, 0, badArg("scroll", "必须提供 direction+distance 或 scroll_into_view")
	}
	return out, 0, nil
}

func exclusiveScrollAlias(args map[string]any, canonical, alias string) (string, error) {
	_, hasCanonical := args[canonical]
	_, hasAlias := args[alias]
	if hasCanonical && hasAlias {
		return "", badArg("scroll."+canonical, "不能与 %s 同时提供", alias)
	}
	if hasAlias {
		return alias, nil
	}
	return canonical, nil
}

func parseCompleteWaitPolicy(args map[string]any) (*browsernode.WaitPolicy, error) {
	raw, ok := args["wait_policy"]
	if !ok || raw == nil {
		return nil, nil
	}
	m, ok := raw.(map[string]any)
	if !ok {
		return nil, badArg("wait_policy", "必须是对象")
	}
	out := &browsernode.WaitPolicy{}
	until, err := stringField(m, "until")
	if err != nil {
		return nil, badArg("wait_policy.until", "必须是字符串")
	}
	switch until {
	case "":
	case "load":
		out.Until = browsernode.WaitPolicy_UNTIL_LOAD
	case "domcontentloaded":
		out.Until = browsernode.WaitPolicy_UNTIL_DOMCONTENTLOADED
	case "networkidle":
		out.Until = browsernode.WaitPolicy_UNTIL_NETWORKIDLE
	default:
		return nil, badArg("wait_policy.until", "必须是 load/domcontentloaded/networkidle")
	}
	if timeout, present, err := completeStrictInt64(m, "timeout_ms"); err != nil || (present && (timeout <= 0 || timeout > int64(^uint32(0)))) {
		return nil, badArg("wait_policy.timeout_ms", "必须是 uint32 范围内的正整数")
	} else if present {
		out.TimeoutMs = uint32(timeout)
	}
	for key := range m {
		if key != "until" && key != "timeout_ms" {
			return nil, badArg("wait_policy."+key, "不是支持的 wait policy 字段")
		}
	}
	if out.GetUntil() == browsernode.WaitPolicy_UNTIL_UNSPECIFIED && out.GetTimeoutMs() == 0 {
		return nil, badArg("wait_policy", "不能为空对象")
	}
	return out, nil
}

func parseCompletePostcondition(args map[string]any) (*browsernode.Assertion, error) {
	raw, ok := args["postcondition"]
	if !ok || raw == nil {
		return nil, nil
	}
	m, ok := raw.(map[string]any)
	if !ok {
		return nil, badArg("postcondition", "必须是 {expression} 对象")
	}
	expression, err := stringField(m, "expression")
	if err != nil || expression == "" {
		return nil, badArg("postcondition.expression", "必须是非空字符串")
	}
	if len(m) != 1 {
		return nil, badArg("postcondition", "只支持 expression 字段")
	}
	return &browsernode.Assertion{Expression: expression}, nil
}

func validateCompleteActInboundSecrets(action recorder.ActionType, text, secretRef string) error {
	if action != recorder.ActionTypeText && (text != "" || secretRef != "") {
		return badArg("text", "只适用于 type 动作")
	}
	if text != "" && secretRef != "" {
		return &ToolError{Code: CodeSecretRejected, Message: "text 与 secret_ref 只能二选一", Param: "text"}
	}
	if strings.Contains(text, "%vault:") {
		return &ToolError{Code: CodeSecretRejected, Message: "机密引用必须通过 secret_ref 传入", Param: "text"}
	}
	if _, hit := skillpkg.ScanStringForSecret(text); hit {
		return &ToolError{Code: CodeSecretRejected, Message: "text 疑似携带明文机密，机密只能通过 secret_ref 传入", Param: "text"}
	}
	if secretRef != "" && !toolVaultRef.MatchString(secretRef) {
		return badArg("secret_ref", "必须是合法 Vault 占位")
	}
	return nil
}

func completeStrictInt64(args map[string]any, key string) (int64, bool, error) {
	raw, ok := args[key]
	if !ok || raw == nil {
		return 0, false, nil
	}
	var value float64
	switch n := raw.(type) {
	case float64:
		value = n
	case float32:
		value = float64(n)
	case int:
		return int64(n), true, nil
	case int64:
		return n, true, nil
	case int32:
		return int64(n), true, nil
	case uint:
		if uint64(n) > math.MaxInt64 {
			return 0, true, badArg(key, "超出 int64 范围")
		}
		return int64(n), true, nil
	case uint64:
		if n > math.MaxInt64 {
			return 0, true, badArg(key, "超出 int64 范围")
		}
		return int64(n), true, nil
	case json.Number:
		i, err := n.Int64()
		if err != nil {
			return 0, true, badArg(key, "必须是整数")
		}
		return i, true, nil
	default:
		return 0, true, badArg(key, "必须是整数")
	}
	if math.IsNaN(value) || math.IsInf(value, 0) || math.Trunc(value) != value || value > math.MaxInt64 || value < math.MinInt64 {
		return 0, true, badArg(key, "必须是 int64 范围内的整数")
	}
	return int64(value), true, nil
}

func optionalFloat64(args map[string]any, key string) (float64, bool, error) {
	raw, ok := args[key]
	if !ok || raw == nil {
		return 0, false, nil
	}
	switch n := raw.(type) {
	case float64:
		return n, true, nil
	case float32:
		return float64(n), true, nil
	case int:
		return float64(n), true, nil
	case int64:
		return float64(n), true, nil
	case json.Number:
		v, err := n.Float64()
		return v, true, err
	default:
		return 0, true, fmt.Errorf("not numeric")
	}
}

func completeOptionalBool(args map[string]any, key string) (bool, bool, error) {
	raw, ok := args[key]
	if !ok || raw == nil {
		return false, false, nil
	}
	value, ok := raw.(bool)
	if !ok {
		return false, true, badArg(key, "必须是布尔值")
	}
	return value, true, nil
}

func stringField(args map[string]any, key string) (string, error) {
	raw, ok := args[key]
	if !ok || raw == nil {
		return "", nil
	}
	value, ok := raw.(string)
	if !ok {
		return "", fmt.Errorf("必须是字符串")
	}
	return value, nil
}

func publicActionPhaseName(v browsernode.ActionPhase) string {
	return publicEnumName(v.String(), "ACTION_PHASE_")
}
func publicActionTerminalName(v browsernode.ActionTerminalState) string {
	return publicEnumName(v.String(), "ACTION_TERMINAL_STATE_")
}
func publicActionSideEffectName(v browsernode.SideEffectState) string {
	return publicEnumName(v.String(), "SIDE_EFFECT_STATE_")
}
func publicActionNavigationName(v browsernode.ActionNavigationState) string {
	return publicEnumName(v.String(), "ACTION_NAVIGATION_STATE_")
}
func publicActionStabilityName(v browsernode.ActionStabilityState) string {
	return publicEnumName(v.String(), "ACTION_STABILITY_STATE_")
}
func publicActionPostconditionName(v browsernode.ActionPostconditionState) string {
	return publicEnumName(v.String(), "ACTION_POSTCONDITION_STATE_")
}
func publicActionErrorName(v browsernode.ActionErrorCode) string {
	return publicEnumName(v.String(), "ACTION_ERROR_CODE_")
}
func publicActionInputPathName(v browsernode.ActionInputPath) string {
	return publicEnumName(v.String(), "ACTION_INPUT_PATH_")
}

func publicEnumName(value, prefix string) string {
	return strings.ToLower(strings.TrimPrefix(value, prefix))
}

func completionFromTerminal(state browsernode.ActionTerminalState) string {
	switch state {
	case browsernode.ActionTerminalState_ACTION_TERMINAL_STATE_STABLE:
		return "stable"
	case browsernode.ActionTerminalState_ACTION_TERMINAL_STATE_ASSERTED:
		return "asserted"
	case browsernode.ActionTerminalState_ACTION_TERMINAL_STATE_REJECTED:
		return "rejected"
	case browsernode.ActionTerminalState_ACTION_TERMINAL_STATE_CANCELLED:
		return "cancelled"
	case browsernode.ActionTerminalState_ACTION_TERMINAL_STATE_TIMEOUT:
		return "timeout"
	case browsernode.ActionTerminalState_ACTION_TERMINAL_STATE_FAILED:
		return "failed"
	default:
		return "unknown"
	}
}
