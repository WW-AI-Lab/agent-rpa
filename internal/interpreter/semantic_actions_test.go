package interpreter

import (
	"context"
	"errors"
	"testing"

	browsernode "github.com/WW-AI-Lab/Agent-RPA/api/proto"
	"github.com/WW-AI-Lab/Agent-RPA/internal/actionexec"
	"github.com/WW-AI-Lab/Agent-RPA/pkg/skillpkg"
	"google.golang.org/protobuf/proto"
)

type semanticExecutorFunc func(context.Context, *actionexec.Request) (*browsernode.ActionOutcome, error)

func (f semanticExecutorFunc) Execute(ctx context.Context, req *actionexec.Request) (*browsernode.ActionOutcome, error) {
	return f(ctx, req)
}

func semanticSuccess(intent *browsernode.ActionIntent) *browsernode.ActionOutcome {
	out := &browsernode.ActionOutcome{
		ActionId: intent.GetActionId(), ExpectedEpoch: intent.GetExpectedEpoch(), ObservedEpoch: intent.GetExpectedEpoch(),
		TerminalState:      browsernode.ActionTerminalState_ACTION_TERMINAL_STATE_STABLE,
		SideEffectState:    browsernode.SideEffectState_SIDE_EFFECT_STATE_COMPLETE,
		StabilityState:     browsernode.ActionStabilityState_ACTION_STABILITY_STATE_STABLE,
		PostconditionState: browsernode.ActionPostconditionState_ACTION_POSTCONDITION_STATE_NOT_REQUESTED,
	}
	if intent.GetPostcondition() != nil {
		out.TerminalState = browsernode.ActionTerminalState_ACTION_TERMINAL_STATE_ASSERTED
		out.PostconditionState = browsernode.ActionPostconditionState_ACTION_POSTCONDITION_STATE_ASSERTED
	}
	return out
}

func semanticInteractPackage(node skillpkg.Node, inputs map[string]skillpkg.InputSpec) *skillpkg.SkillPackage {
	node.Next = skillpkg.NextDone
	node.TargetLocators = []skillpkg.Locator{{Kind: skillpkg.LocatorAX, Value: "role=control", Rank: 1}}
	return sliceBPkg("a1", map[string]skillpkg.Node{"a1": node}, inputs)
}

func TestSelectBindsValueLabelAndIndexIntoActionIntent(t *testing.T) {
	value := "${inputs.choice}"
	label := "${inputs.choice}"
	index := 3
	tests := []struct {
		name      string
		selectArg *skillpkg.SelectOption
		check     func(*testing.T, *browsernode.SelectOption)
	}{
		{name: "value", selectArg: &skillpkg.SelectOption{Value: &value}, check: func(t *testing.T, got *browsernode.SelectOption) {
			if got.GetValue() != "sku-42" {
				t.Fatalf("value=%q", got.GetValue())
			}
		}},
		{name: "label", selectArg: &skillpkg.SelectOption{Label: &label}, check: func(t *testing.T, got *browsernode.SelectOption) {
			if got.GetLabel() != "sku-42" {
				t.Fatalf("label=%q", got.GetLabel())
			}
		}},
		{name: "index", selectArg: &skillpkg.SelectOption{Index: &index}, check: func(t *testing.T, got *browsernode.SelectOption) {
			if got.GetIndex() != 3 {
				t.Fatalf("index=%d", got.GetIndex())
			}
		}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var captured *browsernode.ActionIntent
			exec := semanticExecutorFunc(func(_ context.Context, req *actionexec.Request) (*browsernode.ActionOutcome, error) {
				captured = proto.Clone(req.Intent).(*browsernode.ActionIntent)
				return semanticSuccess(req.Intent), nil
			})
			node := skillpkg.Node{Type: skillpkg.NodeSelect, Args: &skillpkg.NodeArgs{Select: tt.selectArg},
				Assertions: []skillpkg.Assertion{{Kind: skillpkg.AssertValueEquals, Expr: "sku-42", OnFail: skillpkg.OnFailFail}}}
			pkg := semanticInteractPackage(node, map[string]skillpkg.InputSpec{"choice": {Type: "string", Required: true}})
			res, err := runSliceB(t, NewInterpreter(nil, WithSemanticActionExecutor(exec)), newFakeClient(), pkg, map[string]any{"choice": "sku-42"})
			if err != nil {
				t.Fatalf("Run: %v", err)
			}
			if captured.GetKind() != browsernode.SemanticActionKind_SEMANTIC_ACTION_KIND_SELECT ||
				captured.GetExpectedSnapshotId() != "snapshot-test" || captured.GetExpectedEpoch() != 1 ||
				captured.GetPostcondition() == nil {
				t.Fatalf("select intent 不完整: %+v", captured)
			}
			tt.check(t, captured.GetSelect())
			if res.Journal[0].Status != NodeStatusOK || res.Journal[0].ActionOutcome.GetTerminalState() != browsernode.ActionTerminalState_ACTION_TERMINAL_STATE_ASSERTED {
				t.Fatalf("journal 未保存 asserted outcome: %+v", res.Journal[0])
			}
		})
	}
}

func TestScrollBindsFullIntentWithoutFixedDistanceRewrite(t *testing.T) {
	distance := 1200.0
	container, into := "css:#list", "css:#row-42"
	fc := newFakeClient()
	fc.resolveFunc = resolveByValue(map[string]int64{"role=control": 1, "#list": 7, "#row-42": 42})
	var captured *actionexec.Request
	exec := semanticExecutorFunc(func(_ context.Context, req *actionexec.Request) (*browsernode.ActionOutcome, error) {
		captured = &actionexec.Request{Element: cloneElement(req.Element), Intent: proto.Clone(req.Intent).(*browsernode.ActionIntent)}
		return semanticSuccess(req.Intent), nil
	})
	pkg := semanticInteractPackage(skillpkg.Node{Type: skillpkg.NodeScroll, Args: &skillpkg.NodeArgs{Scroll: &skillpkg.ScrollIntent{
		Direction: "down", Distance: &distance, Unit: "css_pixel", Container: &container,
		ScrollIntoViewTarget: &into, ReadingIntent: true,
	}}}, nil)
	if _, err := runSliceB(t, NewInterpreter(nil, WithSemanticActionExecutor(exec)), fc, pkg, nil); err != nil {
		t.Fatalf("Run: %v", err)
	}
	scroll := captured.Intent.GetScroll()
	if captured.Element.GetId() != 42 || scroll.GetDirection() != browsernode.ScrollDirection_SCROLL_DIRECTION_DOWN ||
		scroll.GetDistance() != 1200 || scroll.GetUnit() != browsernode.ScrollUnit_SCROLL_UNIT_CSS_PIXEL ||
		scroll.GetContainer().GetId() != 7 || scroll.GetScrollIntoViewTarget().GetId() != 42 || !scroll.GetReadingIntent() {
		t.Fatalf("scroll intent 被压缩/改写: %+v", scroll)
	}
}

func TestActionTargetUsesUniquelyMatchedSnapshotCandidateWhenResolveAllocatesFreshRef(t *testing.T) {
	fc := newFakeClient()
	snap := trustedSnapshot(900)
	snap.Snapshot.AxTree[0].Role = "button"
	snap.Snapshot.AxTree[0].Name = "提交"
	fc.snapshotFunc = func(*browsernode.SnapshotRequest) (*browsernode.SnapshotResponse, error) { return snap, nil }
	fc.resolveFunc = func(*browsernode.ResolveRequest) (*browsernode.ResolveResponse, error) {
		// 模拟真实 driver：Resolve 为同一元素分配与 Snapshot 不同的新 ref。
		return &browsernode.ResolveResponse{Element: trustedElement(901)}, nil
	}
	var gotElement *browsernode.ElementRef
	var gotCandidate *browsernode.AxNode
	exec := semanticExecutorFunc(func(_ context.Context, req *actionexec.Request) (*browsernode.ActionOutcome, error) {
		gotElement = cloneElement(req.Element)
		gotCandidate = proto.Clone(req.Precondition.Candidate).(*browsernode.AxNode)
		return semanticSuccess(req.Intent), nil
	})
	pkg := sliceBPkg("a1", map[string]skillpkg.Node{"a1": {
		Type: skillpkg.NodeClick, Next: skillpkg.NextDone,
		TargetLocators: []skillpkg.Locator{{Kind: skillpkg.LocatorAX, Value: "role=button name=提交", Rank: 1}},
	}}, nil)
	if _, err := runSliceB(t, NewInterpreter(nil, WithSemanticActionExecutor(exec)), fc, pkg, nil); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if gotElement.GetId() != 900 || gotCandidate.GetRef().GetId() != 900 {
		t.Fatalf("未使用有安全证据的 snapshot candidate: element=%+v candidate=%+v", gotElement, gotCandidate)
	}
}

func TestScrollIntoViewOnlyPreservesTargetWithoutInventingDistance(t *testing.T) {
	into := "css:#offscreen"
	fc := newFakeClient()
	fc.resolveFunc = resolveByValue(map[string]int64{"role=control": 1, "#offscreen": 42})
	var scroll *browsernode.ScrollIntent
	exec := semanticExecutorFunc(func(_ context.Context, req *actionexec.Request) (*browsernode.ActionOutcome, error) {
		scroll = proto.Clone(req.Intent.GetScroll()).(*browsernode.ScrollIntent)
		return semanticSuccess(req.Intent), nil
	})
	pkg := semanticInteractPackage(skillpkg.Node{Type: skillpkg.NodeScroll, Args: &skillpkg.NodeArgs{Scroll: &skillpkg.ScrollIntent{
		ScrollIntoViewTarget: &into,
	}}}, nil)
	if _, err := runSliceB(t, NewInterpreter(nil, WithSemanticActionExecutor(exec)), fc, pkg, nil); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if scroll.GetScrollIntoViewTarget().GetId() != 42 || scroll.GetDistance() != 0 ||
		scroll.GetDirection() != browsernode.ScrollDirection_SCROLL_DIRECTION_UNKNOWN ||
		scroll.GetUnit() != browsernode.ScrollUnit_SCROLL_UNIT_UNKNOWN {
		t.Fatalf("scroll_into_view-only 被猜测式补写: %+v", scroll)
	}
}

func TestInputCompletedDoesNotAdvanceActionGraph(t *testing.T) {
	calls := 0
	exec := semanticExecutorFunc(func(_ context.Context, req *actionexec.Request) (*browsernode.ActionOutcome, error) {
		calls++
		return &browsernode.ActionOutcome{
			ActionId: req.Intent.GetActionId(), TerminalState: browsernode.ActionTerminalState_ACTION_TERMINAL_STATE_UNKNOWN,
			SideEffectState:    browsernode.SideEffectState_SIDE_EFFECT_STATE_COMPLETE,
			StabilityState:     browsernode.ActionStabilityState_ACTION_STABILITY_STATE_WAITING,
			PostconditionState: browsernode.ActionPostconditionState_ACTION_POSTCONDITION_STATE_PENDING,
		}, nil
	})
	locators := []skillpkg.Locator{{Kind: skillpkg.LocatorAX, Value: "role=control", Rank: 1}}
	pkg := sliceBPkg("a1", map[string]skillpkg.Node{
		"a1": {Type: skillpkg.NodeClick, Next: "a2", TargetLocators: locators},
		"a2": {Type: skillpkg.NodeClick, Next: skillpkg.NextDone, TargetLocators: locators},
	}, nil)
	res, err := runSliceB(t, NewInterpreter(nil, WithSemanticActionExecutor(exec)), newFakeClient(), pkg, nil)
	if err == nil || calls != 1 || len(res.Journal) != 1 || res.Journal[0].Status != NodeStatusFailed {
		t.Fatalf("input complete 被错误推进: calls=%d result=%+v err=%v", calls, res, err)
	}
}

func TestStaleFailureCanHealWithNewAttemptButUnknownSideEffectStops(t *testing.T) {
	t.Run("stale none can heal", func(t *testing.T) {
		var actionIDs []string
		exec := semanticExecutorFunc(func(_ context.Context, req *actionexec.Request) (*browsernode.ActionOutcome, error) {
			actionIDs = append(actionIDs, req.Intent.GetActionId())
			if len(actionIDs) == 1 {
				return &browsernode.ActionOutcome{ActionId: req.Intent.GetActionId(),
					TerminalState:   browsernode.ActionTerminalState_ACTION_TERMINAL_STATE_REJECTED,
					SideEffectState: browsernode.SideEffectState_SIDE_EFFECT_STATE_NONE,
					ErrorCode:       browsernode.ActionErrorCode_ACTION_ERROR_CODE_STALE_REF}, nil
			}
			return semanticSuccess(req.Intent), nil
		})
		hook := &recordingHook{fix: &HealFix{Locators: []skillpkg.Locator{{Kind: skillpkg.LocatorAX, Value: "role=control", Rank: 1}}}}
		node := skillpkg.Node{Type: skillpkg.NodeClick,
			Assertions: []skillpkg.Assertion{{Kind: skillpkg.AssertElementAppears, Expr: "#ok", OnFail: skillpkg.OnFailHeal}}}
		res, err := runSliceB(t, NewInterpreter(nil, WithSemanticActionExecutor(exec), WithSelfHealHook(hook)), newFakeClient(), semanticInteractPackage(node, nil), nil)
		if err != nil || len(hook.reqs) != 1 || len(actionIDs) != 2 || actionIDs[0] == actionIDs[1] || res.Journal[0].Status != NodeStatusHealed {
			t.Fatalf("stale self-heal 分流异常: ids=%v hook=%d result=%+v err=%v", actionIDs, len(hook.reqs), res, err)
		}
	})

	t.Run("unknown side effect stops", func(t *testing.T) {
		calls := 0
		exec := semanticExecutorFunc(func(_ context.Context, req *actionexec.Request) (*browsernode.ActionOutcome, error) {
			calls++
			return &browsernode.ActionOutcome{ActionId: req.Intent.GetActionId(),
				TerminalState:   browsernode.ActionTerminalState_ACTION_TERMINAL_STATE_TIMEOUT,
				SideEffectState: browsernode.SideEffectState_SIDE_EFFECT_STATE_UNKNOWN,
				ErrorCode:       browsernode.ActionErrorCode_ACTION_ERROR_CODE_TIMEOUT}, nil
		})
		hook := &recordingHook{fix: &HealFix{Locators: []skillpkg.Locator{{Kind: skillpkg.LocatorAX, Value: "role=control", Rank: 1}}}}
		node := skillpkg.Node{Type: skillpkg.NodeClick,
			Assertions: []skillpkg.Assertion{{Kind: skillpkg.AssertElementAppears, Expr: "#ok", OnFail: skillpkg.OnFailHeal}}}
		res, err := runSliceB(t, NewInterpreter(nil, WithSemanticActionExecutor(exec), WithSelfHealHook(hook)), newFakeClient(), semanticInteractPackage(node, nil), nil)
		var ne *NodeError
		if !errors.As(err, &ne) || calls != 1 || len(hook.reqs) != 0 || res.Journal[0].ActionOutcome.GetSideEffectState() != browsernode.SideEffectState_SIDE_EFFECT_STATE_UNKNOWN {
			t.Fatalf("unknown side effect 被自动重试/未记录: calls=%d hook=%d result=%+v err=%v", calls, len(hook.reqs), res, err)
		}
	})
}

func TestPostconditionFailureReachesHealHookButDoesNotRepeatInput(t *testing.T) {
	calls := 0
	exec := semanticExecutorFunc(func(_ context.Context, req *actionexec.Request) (*browsernode.ActionOutcome, error) {
		calls++
		return &browsernode.ActionOutcome{ActionId: req.Intent.GetActionId(),
			TerminalState:      browsernode.ActionTerminalState_ACTION_TERMINAL_STATE_FAILED,
			SideEffectState:    browsernode.SideEffectState_SIDE_EFFECT_STATE_COMPLETE,
			StabilityState:     browsernode.ActionStabilityState_ACTION_STABILITY_STATE_STABLE,
			PostconditionState: browsernode.ActionPostconditionState_ACTION_POSTCONDITION_STATE_FAILED,
			ErrorCode:          browsernode.ActionErrorCode_ACTION_ERROR_CODE_ASSERTION_FAILED}, nil
	})
	hook := &recordingHook{fix: &HealFix{Assertion: &skillpkg.Assertion{Kind: skillpkg.AssertElementAppears, Expr: "#fixed", OnFail: skillpkg.OnFailHeal}}}
	node := skillpkg.Node{Type: skillpkg.NodeClick,
		Assertions: []skillpkg.Assertion{{Kind: skillpkg.AssertElementAppears, Expr: "#ok", OnFail: skillpkg.OnFailHeal}}}
	_, err := runSliceB(t, NewInterpreter(nil, WithSemanticActionExecutor(exec), WithSelfHealHook(hook)), newFakeClient(), semanticInteractPackage(node, nil), nil)
	var ne *NodeError
	if !errors.As(err, &ne) || calls != 1 || len(hook.reqs) != 1 || hook.reqs[0].FailedAssertion == nil {
		t.Fatalf("postcondition failure 分流/重复输入异常: calls=%d hook=%+v err=%v", calls, hook.reqs, err)
	}
}
