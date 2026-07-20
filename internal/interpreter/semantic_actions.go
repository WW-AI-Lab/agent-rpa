package interpreter

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	browsernode "github.com/WW-AI-Lab/Agent-RPA/api/proto"
	"github.com/WW-AI-Lab/Agent-RPA/internal/actionexec"
	"github.com/WW-AI-Lab/Agent-RPA/pkg/skillpkg"
	"google.golang.org/protobuf/proto"
)

// ActionFailureClass 是 interpreter 交给既有 on_fail/self-heal 分流的稳定
// 分类。unknown_side_effect 单列，因为它绝不能触发自动重放非幂等输入。
type ActionFailureClass string

const (
	ActionFailureStale             ActionFailureClass = "stale"
	ActionFailureAction            ActionFailureClass = "action"
	ActionFailurePostcondition     ActionFailureClass = "postcondition"
	ActionFailureUnknownSideEffect ActionFailureClass = "unknown_side_effect"
)

// SemanticActionFailure 保留共享 executor 的结构化 outcome，不再依赖错误文本
// 猜测 stale、postcondition failure 或未知副作用。
type SemanticActionFailure struct {
	Class   ActionFailureClass
	Outcome *browsernode.ActionOutcome
	Err     error
}

func (f *SemanticActionFailure) Error() string {
	if f == nil || f.Outcome == nil {
		return "interpreter: 语义动作执行失败"
	}
	return fmt.Sprintf("interpreter: 语义动作 %q 失败（class=%s terminal=%s code=%s side_effect=%s）",
		f.Outcome.GetActionId(), f.Class, f.Outcome.GetTerminalState(), f.Outcome.GetErrorCode(), f.Outcome.GetSideEffectState())
}

func (f *SemanticActionFailure) Unwrap() error { return f.Err }

func classifySemanticOutcome(out *browsernode.ActionOutcome, execErr error) error {
	if actionexec.Successful(out) {
		return nil
	}
	class := ActionFailureAction
	if out == nil || out.GetDegraded() || out.GetSideEffectState() == browsernode.SideEffectState_SIDE_EFFECT_STATE_UNKNOWN {
		class = ActionFailureUnknownSideEffect
	} else {
		switch out.GetErrorCode() {
		case browsernode.ActionErrorCode_ACTION_ERROR_CODE_STALE_REF,
			browsernode.ActionErrorCode_ACTION_ERROR_CODE_EPOCH_CHANGED:
			class = ActionFailureStale
		case browsernode.ActionErrorCode_ACTION_ERROR_CODE_ASSERTION_FAILED:
			class = ActionFailurePostcondition
		}
		if out.GetPostconditionState() == browsernode.ActionPostconditionState_ACTION_POSTCONDITION_STATE_FAILED {
			class = ActionFailurePostcondition
		}
	}
	return &SemanticActionFailure{Class: class, Outcome: cloneOutcome(out), Err: execErr}
}

func cloneOutcome(in *browsernode.ActionOutcome) *browsernode.ActionOutcome {
	if in == nil {
		return nil
	}
	return proto.Clone(in).(*browsernode.ActionOutcome)
}

// newSharedActionExecutor 把现有 BehaviorSynthesizer 适配到共享 actionexec 的
// 纯采样 hook。若注入的旧实现不能只采样而会直接注入输入，则 fail closed，
// 避免绕开 executor 的安全门与 outcome 判定。
func newSharedActionExecutor(client browsernode.BrowserNodeClient, synth BehaviorSynthesizer) (SemanticActionExecutor, error) {
	hook := actionexec.BehaviorFunc(func(ctx context.Context, req *actionexec.Request) (*browsernode.BehaviorParams, error) {
		semantic, ok := synth.(SemanticBehaviorSynthesizer)
		if !ok {
			return nil, fmt.Errorf("interpreter: BehaviorSynthesizer 未实现安全纯采样接缝")
		}
		return semantic.Synthesize(ctx, Target{
			Session: req.Session,
			Page:    req.Page,
			Element: req.Element,
		}, actionFromExecutorRequest(req))
	})
	return actionexec.New(actionexec.Config{Node: client, Behavior: hook})
}

func actionFromExecutorRequest(req *actionexec.Request) Action {
	act := Action{Semantic: req.Intent, Text: req.Text, SecretRef: req.SecretRef}
	if req.Intent != nil {
		act.Type = nodeTypeForKind(req.Intent.GetKind())
		act.Hint = &skillpkg.BehaviorHint{Importance: req.Intent.GetImportance()}
	}
	return act
}

func nodeTypeForKind(kind browsernode.SemanticActionKind) skillpkg.NodeType {
	switch kind {
	case browsernode.SemanticActionKind_SEMANTIC_ACTION_KIND_CLICK:
		return skillpkg.NodeClick
	case browsernode.SemanticActionKind_SEMANTIC_ACTION_KIND_TYPE:
		return skillpkg.NodeTypeText
	case browsernode.SemanticActionKind_SEMANTIC_ACTION_KIND_SELECT:
		return skillpkg.NodeSelect
	case browsernode.SemanticActionKind_SEMANTIC_ACTION_KIND_SCROLL:
		return skillpkg.NodeScroll
	default:
		return ""
	}
}

func semanticKindForNode(kind skillpkg.NodeType) browsernode.SemanticActionKind {
	switch kind {
	case skillpkg.NodeClick:
		return browsernode.SemanticActionKind_SEMANTIC_ACTION_KIND_CLICK
	case skillpkg.NodeTypeText:
		return browsernode.SemanticActionKind_SEMANTIC_ACTION_KIND_TYPE
	case skillpkg.NodeSelect:
		return browsernode.SemanticActionKind_SEMANTIC_ACTION_KIND_SELECT
	case skillpkg.NodeScroll:
		return browsernode.SemanticActionKind_SEMANTIC_ACTION_KIND_SCROLL
	default:
		return browsernode.SemanticActionKind_SEMANTIC_ACTION_KIND_UNKNOWN
	}
}

func (e *engine) nextActionID(nodeID string) string {
	e.attempts[nodeID]++
	sessionID, pageID := "unknown-session", "unknown-page"
	if e.session != nil && e.session.GetId() != "" {
		sessionID = e.session.GetId()
	}
	if e.page != nil && e.page.GetId() != "" {
		pageID = e.page.GetId()
	}
	return fmt.Sprintf("replay/%s/%s/%s/%d", sessionID, pageID, nodeID, e.attempts[nodeID])
}

func (e *engine) buildSemanticAction(ctx context.Context, id string, n skillpkg.Node, ref *browsernode.ElementRef, snapshot *browsernode.MultimodalSnapshot) (Action, error) {
	e.postconditionAsserted[id] = false
	state := snapshot.GetPageState()
	intent := &browsernode.ActionIntent{
		ActionId:           e.nextActionID(id),
		Kind:               semanticKindForNode(n.Type),
		ExpectedSnapshotId: state.GetSnapshotId(),
		ExpectedEpoch:      state.GetEpoch(),
		RequireFocus:       n.Type == skillpkg.NodeTypeText || n.Type == skillpkg.NodeSelect,
	}
	if n.BehaviorHint != nil {
		intent.Importance = n.BehaviorHint.Importance
	}
	if n.Args != nil {
		if n.Args.RequireFocus != nil {
			intent.RequireFocus = *n.Args.RequireFocus
		}
		wp, err := navigateWaitPolicy(id, n.Args.WaitPolicy)
		if err != nil {
			return Action{}, err
		}
		if wp == nil && n.Args.TimeoutMS != nil && *n.Args.TimeoutMS > 0 {
			wp = &browsernode.WaitPolicy{}
		}
		if wp != nil && n.Args.TimeoutMS != nil && *n.Args.TimeoutMS > 0 {
			wp.TimeoutMs = uint32(*n.Args.TimeoutMS)
			intent.DeadlineUnixMs = e.ip.now().Add(time.Duration(*n.Args.TimeoutMS) * time.Millisecond).UnixMilli()
		}
		intent.WaitPolicy = wp
	}
	if as := e.nodeAssertions(id, n); len(as) > 0 {
		expr, err := e.bindString(id, as[0].Expr)
		if err != nil {
			return Action{}, err
		}
		intent.Postcondition = &browsernode.Assertion{Expression: assertPayload(as[0].Kind, expr)}
	}

	act := Action{Type: n.Type, Intent: n.Intent, Hint: n.BehaviorHint, Semantic: intent}
	switch n.Type {
	case skillpkg.NodeTypeText:
		if n.Args == nil || n.Args.Text == nil {
			return Action{}, fmt.Errorf("interpreter: 节点 %q（type）缺少 args.text", id)
		}
		if err := e.bindTypeText(id, *n.Args.Text, &act); err != nil {
			return Action{}, err
		}
	case skillpkg.NodeSelect:
		selectIntent, legacy, err := e.bindSelectIntent(id, n.Args)
		if err != nil {
			return Action{}, err
		}
		intent.Select = selectIntent
		act.Option = legacy
	case skillpkg.NodeScroll:
		scroll, err := e.bindScrollIntent(ctx, id, n.Args, ref, snapshot)
		if err != nil {
			return Action{}, err
		}
		intent.Scroll = scroll
	}
	return act, nil
}

func (e *engine) bindSelectIntent(id string, args *skillpkg.NodeArgs) (*browsernode.SelectOption, string, error) {
	if args == nil {
		return nil, "", fmt.Errorf("interpreter: 节点 %q（select）缺少 args.select", id)
	}
	if args.Select == nil {
		if args.Option == nil {
			return nil, "", fmt.Errorf("interpreter: 节点 %q（select）缺少 args.select", id)
		}
		value, err := e.bindString(id, *args.Option)
		if err != nil {
			return nil, "", err
		}
		return &browsernode.SelectOption{Selector: &browsernode.SelectOption_Value{Value: value}}, value, nil
	}

	count := 0
	if args.Select.Value != nil {
		count++
	}
	if args.Select.Label != nil {
		count++
	}
	if args.Select.Index != nil {
		count++
	}
	if count != 1 {
		return nil, "", fmt.Errorf("interpreter: 节点 %q（select）的 value/label/index 必须且只能出现一个", id)
	}
	if args.Select.Value != nil {
		value, err := e.bindString(id, *args.Select.Value)
		if err != nil {
			return nil, "", err
		}
		return &browsernode.SelectOption{Selector: &browsernode.SelectOption_Value{Value: value}}, value, nil
	}
	if args.Select.Label != nil {
		label, err := e.bindString(id, *args.Select.Label)
		if err != nil {
			return nil, "", err
		}
		return &browsernode.SelectOption{Selector: &browsernode.SelectOption_Label{Label: label}}, label, nil
	}
	if *args.Select.Index < 0 {
		return nil, "", fmt.Errorf("interpreter: 节点 %q（select）的 index 不能为负数", id)
	}
	return &browsernode.SelectOption{Selector: &browsernode.SelectOption_Index{Index: uint32(*args.Select.Index)}}, strconv.Itoa(*args.Select.Index), nil
}

func (e *engine) bindScrollIntent(ctx context.Context, id string, args *skillpkg.NodeArgs, primary *browsernode.ElementRef, snapshot *browsernode.MultimodalSnapshot) (*browsernode.ScrollIntent, error) {
	if args == nil {
		return nil, fmt.Errorf("interpreter: 节点 %q（scroll）缺少 args.scroll", id)
	}
	if args.Scroll == nil {
		if args.Delta == nil || *args.Delta == 0 {
			return nil, fmt.Errorf("interpreter: 节点 %q（scroll）的 legacy delta 必须非零", id)
		}
		direction := browsernode.ScrollDirection_SCROLL_DIRECTION_DOWN
		distance := *args.Delta
		if distance < 0 {
			direction = browsernode.ScrollDirection_SCROLL_DIRECTION_UP
			distance = -distance
		}
		return &browsernode.ScrollIntent{
			Direction: direction,
			Distance:  float64(distance),
			Unit:      browsernode.ScrollUnit_SCROLL_UNIT_CSS_PIXEL,
			Container: cloneElement(primary),
		}, nil
	}

	scroll := &browsernode.ScrollIntent{
		Direction:     scrollDirection(args.Scroll.Direction),
		Unit:          scrollUnit(args.Scroll.Unit),
		ReadingIntent: args.Scroll.ReadingIntent,
	}
	if args.Scroll.Distance != nil {
		if *args.Scroll.Distance <= 0 {
			return nil, fmt.Errorf("interpreter: 节点 %q（scroll）的 distance 必须为正数", id)
		}
		scroll.Distance = *args.Scroll.Distance
	}
	if args.Scroll.Unit == "" && args.Scroll.Distance != nil {
		scroll.Unit = browsernode.ScrollUnit_SCROLL_UNIT_CSS_PIXEL
	}
	if args.Scroll.Container != nil {
		ref, err := e.resolveSemanticElement(ctx, id, *args.Scroll.Container, snapshot)
		if err != nil {
			return nil, err
		}
		scroll.Container = ref
	}
	if args.Scroll.ScrollIntoViewTarget != nil {
		ref, err := e.resolveSemanticElement(ctx, id, *args.Scroll.ScrollIntoViewTarget, snapshot)
		if err != nil {
			return nil, err
		}
		scroll.ScrollIntoViewTarget = ref
	}
	if scroll.Distance == 0 && scroll.ScrollIntoViewTarget == nil {
		return nil, fmt.Errorf("interpreter: 节点 %q（scroll）必须声明 distance 或 scroll_into_view_target", id)
	}
	if scroll.Distance > 0 && scroll.Direction == browsernode.ScrollDirection_SCROLL_DIRECTION_UNKNOWN {
		return nil, fmt.Errorf("interpreter: 节点 %q（scroll）的 distance 需要合法 direction", id)
	}
	if scroll.Distance == 0 && args.Scroll.Direction != "" && scroll.Direction == browsernode.ScrollDirection_SCROLL_DIRECTION_UNKNOWN {
		return nil, fmt.Errorf("interpreter: 节点 %q（scroll）的 direction %q 非法", id, args.Scroll.Direction)
	}
	return scroll, nil
}

func scrollDirection(v string) browsernode.ScrollDirection {
	switch strings.ToLower(v) {
	case "up":
		return browsernode.ScrollDirection_SCROLL_DIRECTION_UP
	case "down":
		return browsernode.ScrollDirection_SCROLL_DIRECTION_DOWN
	case "left":
		return browsernode.ScrollDirection_SCROLL_DIRECTION_LEFT
	case "right":
		return browsernode.ScrollDirection_SCROLL_DIRECTION_RIGHT
	default:
		return browsernode.ScrollDirection_SCROLL_DIRECTION_UNKNOWN
	}
}

func scrollUnit(v string) browsernode.ScrollUnit {
	switch strings.ToLower(v) {
	case "css_pixel", "css_px", "px":
		return browsernode.ScrollUnit_SCROLL_UNIT_CSS_PIXEL
	case "viewport":
		return browsernode.ScrollUnit_SCROLL_UNIT_VIEWPORT
	case "page":
		return browsernode.ScrollUnit_SCROLL_UNIT_PAGE
	default:
		return browsernode.ScrollUnit_SCROLL_UNIT_UNKNOWN
	}
}

func (e *engine) resolveSemanticElement(ctx context.Context, id, raw string, snapshot *browsernode.MultimodalSnapshot) (*browsernode.ElementRef, error) {
	value, err := e.bindString(id, raw)
	if err != nil {
		return nil, err
	}
	modality := browsernode.LocatorModality_LOCATOR_MODALITY_SEMANTIC
	for prefix, mapped := range map[string]browsernode.LocatorModality{
		"ax:":    browsernode.LocatorModality_LOCATOR_MODALITY_SEMANTIC,
		"css:":   browsernode.LocatorModality_LOCATOR_MODALITY_CSS,
		"xpath:": browsernode.LocatorModality_LOCATOR_MODALITY_XPATH,
		"attr:":  browsernode.LocatorModality_LOCATOR_MODALITY_ATTRIBUTE,
	} {
		if strings.HasPrefix(value, prefix) {
			modality = mapped
			value = strings.TrimPrefix(value, prefix)
			break
		}
	}
	resolvedValue := value
	resp, err := e.client.Resolve(ctx, &browsernode.ResolveRequest{
		Session: e.session,
		Page:    e.page,
		Locator: &browsernode.LocatorBundle{Candidates: []*browsernode.Locator{{Modality: modality, Value: value, Confidence: 1}}},
	})
	if err != nil || resp.GetElement() == nil {
		return nil, fmt.Errorf("interpreter: 节点 %q 的语义滚动目标 %q 无法解析: %w", id, raw, errors.Join(err, ErrLocatorsMiss))
	}
	for _, candidate := range snapshot.GetAxTree() {
		if candidate.GetRef().GetId() == resp.GetElement().GetId() {
			return cloneElement(candidate.GetRef()), nil
		}
	}
	if modality == browsernode.LocatorModality_LOCATOR_MODALITY_SEMANTIC {
		matches := matchAXCandidates(snapshot.GetAxTree(), skillpkg.LocatorAX, resolvedValue)
		if len(matches) == 1 {
			return cloneElement(matches[0].GetRef()), nil
		}
	}
	return nil, fmt.Errorf("interpreter: 节点 %q 的语义滚动目标 %q 无法唯一关联可信 AX 候选: %w", id, raw, ErrLocatorsMiss)
}

func actionTargetRef(primary *browsernode.ElementRef, intent *browsernode.ActionIntent) *browsernode.ElementRef {
	if scroll := intent.GetScroll(); scroll != nil {
		if scroll.GetScrollIntoViewTarget() != nil {
			return scroll.GetScrollIntoViewTarget()
		}
		if scroll.GetContainer() != nil {
			return scroll.GetContainer()
		}
	}
	return primary
}

func cloneElement(in *browsernode.ElementRef) *browsernode.ElementRef {
	if in == nil {
		return nil
	}
	return proto.Clone(in).(*browsernode.ElementRef)
}

func (e *engine) captureActionPrecondition(ctx context.Context) (*browsernode.MultimodalSnapshot, error) {
	resp, err := e.client.Snapshot(ctx, &browsernode.SnapshotRequest{
		Session:  e.session,
		Page:     e.page,
		Channels: []browsernode.SnapshotChannel{browsernode.SnapshotChannel_SNAPSHOT_CHANNEL_AX_TREE},
	})
	if err != nil {
		return nil, err
	}
	if resp.GetSnapshot() == nil || resp.GetSnapshot().GetPageState() == nil {
		return nil, fmt.Errorf("interpreter: 安全语义动作缺少可信 PageState，拒绝输入")
	}
	return resp.GetSnapshot(), nil
}

func candidateForRef(snapshot *browsernode.MultimodalSnapshot, ref *browsernode.ElementRef) *browsernode.AxNode {
	if snapshot == nil || ref == nil {
		return nil
	}
	for _, candidate := range snapshot.GetAxTree() {
		if candidate.GetRef().GetId() == ref.GetId() {
			return candidate
		}
	}
	return nil
}
