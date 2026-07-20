package actionexec

import (
	"context"
	"errors"
	"reflect"
	"sync"
	"testing"
	"time"

	browsernode "github.com/WW-AI-Lab/Agent-RPA/api/proto"
	"google.golang.org/grpc"
)

func TestExecutorRejectsUnsafePreconditionsBeforeInput(t *testing.T) {
	tests := []struct {
		name string
		edit func(*Request)
		want browsernode.ActionErrorCode
	}{
		{
			name: "stale epoch",
			edit: func(req *Request) { req.Precondition.PageState.Epoch++ },
			want: browsernode.ActionErrorCode_ACTION_ERROR_CODE_STALE_REF,
		},
		{
			name: "blocking modal",
			edit: func(req *Request) {
				req.Precondition.PageState.Blocked = true
				req.Precondition.PageState.Blockers = []*browsernode.PageBlocker{{Blocking: true}}
			},
			want: browsernode.ActionErrorCode_ACTION_ERROR_CODE_BLOCKED,
		},
		{
			name: "unknown ref",
			edit: func(req *Request) { req.Precondition.Candidate = nil },
			want: browsernode.ActionErrorCode_ACTION_ERROR_CODE_TARGET_NOT_ACTIONABLE,
		},
		{
			name: "occluded ref",
			edit: func(req *Request) { req.Precondition.Candidate.Occluded = boolPtr(true) },
			want: browsernode.ActionErrorCode_ACTION_ERROR_CODE_TARGET_NOT_ACTIONABLE,
		},
		{
			name: "policy denied",
			edit: func(req *Request) { req.Precondition.PolicyApproved = false },
			want: browsernode.ActionErrorCode_ACTION_ERROR_CODE_POLICY_DENIED,
		},
		{
			name: "trusted focus lost",
			edit: func(req *Request) {
				req.Intent.RequireFocus = true
				req.Precondition.FocusKnown = true
				req.Precondition.Focused = false
			},
			want: browsernode.ActionErrorCode_ACTION_ERROR_CODE_FOCUS_LOST,
		},
		{
			name: "deadline exceeded",
			edit: func(req *Request) { req.Intent.DeadlineUnixMs = 999 },
			want: browsernode.ActionErrorCode_ACTION_ERROR_CODE_DEADLINE_EXCEEDED,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			node := &probeNode{}
			exec := newTestExecutor(t, node, nil, nil)
			req := validClickRequest("unsafe-" + tt.name)
			tt.edit(req)

			out, err := exec.Execute(context.Background(), req)
			if err != nil {
				t.Fatalf("Execute error = %v", err)
			}
			if out.GetTerminalState() != browsernode.ActionTerminalState_ACTION_TERMINAL_STATE_REJECTED ||
				out.GetErrorCode() != tt.want ||
				out.GetSideEffectState() != browsernode.SideEffectState_SIDE_EFFECT_STATE_NONE ||
				out.GetInputEventCount() != 0 {
				t.Fatalf("unsafe outcome = %+v", out)
			}
			if got := node.inputCalls(); got != 0 {
				t.Fatalf("unsafe precondition 注入了 %d 次输入", got)
			}
		})
	}
}

func TestExecutorCancellationBeforeInput(t *testing.T) {
	node := &probeNode{}
	behaviorCalled := false
	exec := newTestExecutor(t, node, BehaviorFunc(func(context.Context, *Request) (*browsernode.BehaviorParams, error) {
		behaviorCalled = true
		return nil, nil
	}), nil)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	out, err := exec.Execute(ctx, validClickRequest("cancel-before-input"))
	if err != nil {
		t.Fatalf("Execute error = %v", err)
	}
	if out.GetTerminalState() != browsernode.ActionTerminalState_ACTION_TERMINAL_STATE_CANCELLED ||
		out.GetErrorCode() != browsernode.ActionErrorCode_ACTION_ERROR_CODE_CANCELLED ||
		out.GetSideEffectState() != browsernode.SideEffectState_SIDE_EFFECT_STATE_NONE || node.inputCalls() != 0 || behaviorCalled {
		t.Fatalf("cancel before input 未 fail closed: outcome=%+v calls=%d behavior=%v", out, node.inputCalls(), behaviorCalled)
	}
}

func TestExecutorOrdersBehaviorInputWaitAssertAndSeparatesPostcondition(t *testing.T) {
	var events []string
	node := &probeNode{
		click: func(_ context.Context, in *browsernode.HumanClickRequest) (*browsernode.HumanClickResponse, error) {
			events = append(events, "input")
			if in.GetBehavior().GetHand() != "left" || in.GetIntent().GetActionId() != "postcondition-fail" {
				t.Fatalf("driver request 丢失 behavior/intent: %+v", in)
			}
			return &browsernode.HumanClickResponse{Outcome: inputCompleteOutcome(in.GetIntent(), true)}, nil
		},
		assert: func(context.Context, *browsernode.AssertRequest) (*browsernode.AssertResponse, error) {
			events = append(events, "assert")
			return &browsernode.AssertResponse{Ok: false}, nil
		},
	}
	behavior := BehaviorFunc(func(context.Context, *Request) (*browsernode.BehaviorParams, error) {
		events = append(events, "behavior")
		hand := "left"
		return &browsernode.BehaviorParams{Hand: &hand}, nil
	})
	waiter := WaitFunc(func(ctx context.Context, in *WaitRequest) (*WaitResult, error) {
		events = append(events, "wait")
		if _, ok := ctx.Deadline(); !ok {
			t.Fatal("wait 必须有边界")
		}
		if in.Outcome.GetTerminalState() == browsernode.ActionTerminalState_ACTION_TERMINAL_STATE_STABLE {
			t.Fatal("input complete 被提前提升为 stable")
		}
		return &WaitResult{Stable: true, NavigationState: browsernode.ActionNavigationState_ACTION_NAVIGATION_STATE_COMPLETED, ObservedEpoch: 8}, nil
	})
	exec := newTestExecutor(t, node, behavior, waiter)
	req := validClickRequest("postcondition-fail")
	req.Intent.Postcondition = &browsernode.Assertion{Expression: "#done visible"}

	out, err := exec.Execute(context.Background(), req)
	if err != nil {
		t.Fatalf("Execute error = %v", err)
	}
	if !reflect.DeepEqual(events, []string{"behavior", "input", "wait", "assert"}) {
		t.Fatalf("pipeline order = %v", events)
	}
	if out.GetTerminalState() != browsernode.ActionTerminalState_ACTION_TERMINAL_STATE_FAILED ||
		out.GetStabilityState() != browsernode.ActionStabilityState_ACTION_STABILITY_STATE_STABLE ||
		out.GetPostconditionState() != browsernode.ActionPostconditionState_ACTION_POSTCONDITION_STATE_FAILED ||
		out.GetErrorCode() != browsernode.ActionErrorCode_ACTION_ERROR_CODE_ASSERTION_FAILED ||
		out.GetSideEffectState() != browsernode.SideEffectState_SIDE_EFFECT_STATE_COMPLETE || Successful(out) {
		t.Fatalf("postcondition failure 被误报成功: %+v", out)
	}
}

func TestExecutorNavigationTimeoutIsUnknownSideEffect(t *testing.T) {
	node := &probeNode{click: func(_ context.Context, in *browsernode.HumanClickRequest) (*browsernode.HumanClickResponse, error) {
		return &browsernode.HumanClickResponse{Outcome: inputCompleteOutcome(in.GetIntent(), true)}, nil
	}}
	waiter := WaitFunc(func(ctx context.Context, _ *WaitRequest) (*WaitResult, error) {
		if _, ok := ctx.Deadline(); !ok {
			t.Fatal("navigation wait 未设置 deadline")
		}
		return &WaitResult{NavigationState: browsernode.ActionNavigationState_ACTION_NAVIGATION_STATE_STARTED}, context.DeadlineExceeded
	})
	exec := newTestExecutor(t, node, nil, waiter)
	req := validClickRequest("navigation-timeout")
	req.Intent.WaitPolicy = &browsernode.WaitPolicy{TimeoutMs: 25}

	out, err := exec.Execute(context.Background(), req)
	if err != nil {
		t.Fatalf("timeout 应归一化为 outcome, error = %v", err)
	}
	if out.GetTerminalState() != browsernode.ActionTerminalState_ACTION_TERMINAL_STATE_TIMEOUT ||
		out.GetNavigationState() != browsernode.ActionNavigationState_ACTION_NAVIGATION_STATE_STARTED ||
		out.GetStabilityState() != browsernode.ActionStabilityState_ACTION_STABILITY_STATE_TIMEOUT ||
		out.GetSideEffectState() != browsernode.SideEffectState_SIDE_EFFECT_STATE_UNKNOWN ||
		out.GetRetryable() {
		t.Fatalf("navigation timeout outcome = %+v", out)
	}
}

func TestExecutorRPCFailureAfterDispatchDoesNotClaimNoSideEffect(t *testing.T) {
	node := &probeNode{click: func(context.Context, *browsernode.HumanClickRequest) (*browsernode.HumanClickResponse, error) {
		return nil, errors.New("response lost")
	}}
	exec := newTestExecutor(t, node, nil, nil)

	out, err := exec.Execute(context.Background(), validClickRequest("response-lost"))
	if err == nil {
		t.Fatal("response lost 应保留 transport error")
	}
	if out.GetTerminalState() != browsernode.ActionTerminalState_ACTION_TERMINAL_STATE_FAILED ||
		out.GetSideEffectState() != browsernode.SideEffectState_SIDE_EFFECT_STATE_UNKNOWN ||
		out.GetRetryable() {
		t.Fatalf("响应丢失时不应声称零副作用/可自动重试: %+v", out)
	}
}

func TestExecutorDuplicateActionIDReturnsCachedOutcomeWithoutInput(t *testing.T) {
	node := &probeNode{click: func(_ context.Context, in *browsernode.HumanClickRequest) (*browsernode.HumanClickResponse, error) {
		out := inputCompleteOutcome(in.GetIntent(), false)
		out.TerminalState = browsernode.ActionTerminalState_ACTION_TERMINAL_STATE_STABLE
		out.StabilityState = browsernode.ActionStabilityState_ACTION_STABILITY_STATE_STABLE
		out.PostconditionState = browsernode.ActionPostconditionState_ACTION_POSTCONDITION_STATE_NOT_REQUESTED
		return &browsernode.HumanClickResponse{Outcome: out}, nil
	}}
	exec := newTestExecutor(t, node, nil, nil)
	req := validClickRequest("same-id")

	first, err := exec.Execute(context.Background(), req)
	if err != nil || !Successful(first) {
		t.Fatalf("first attempt = %+v, err=%v", first, err)
	}
	second, err := exec.Execute(context.Background(), req)
	if err != nil {
		t.Fatalf("duplicate error = %v", err)
	}
	if !second.GetDuplicate() || second.GetErrorCode() != browsernode.ActionErrorCode_ACTION_ERROR_CODE_DUPLICATE ||
		second.GetTerminalState() != first.GetTerminalState() || node.inputCalls() != 1 {
		t.Fatalf("duplicate outcome=%+v input_calls=%d", second, node.inputCalls())
	}
	if second == first {
		t.Fatal("duplicate 必须返回 outcome 副本，不能暴露 cache 内对象")
	}
}

func TestExecutorRequiresCallerSuppliedActionID(t *testing.T) {
	node := &probeNode{}
	exec := newTestExecutor(t, node, nil, nil)
	req := validClickRequest("")
	out, err := exec.Execute(context.Background(), req)
	if err != nil {
		t.Fatalf("Execute error = %v", err)
	}
	if out.GetActionId() != "" || out.GetErrorCode() != browsernode.ActionErrorCode_ACTION_ERROR_CODE_INVALID_INTENT || node.inputCalls() != 0 {
		t.Fatalf("executor 不得自动生成 action_id: %+v calls=%d", out, node.inputCalls())
	}
}

func TestExecutorPreservesTypeSelectAndScrollSemantics(t *testing.T) {
	t.Run("type text source", func(t *testing.T) {
		node := &probeNode{typeText: func(_ context.Context, in *browsernode.HumanTypeRequest) (*browsernode.HumanTypeResponse, error) {
			if in.GetText() != "hello" || in.GetIntent().GetKind() != browsernode.SemanticActionKind_SEMANTIC_ACTION_KIND_TYPE {
				t.Fatalf("type semantics = %+v", in)
			}
			return &browsernode.HumanTypeResponse{Outcome: stableOutcome(in.GetIntent())}, nil
		}}
		exec := newTestExecutor(t, node, nil, nil)
		req := validClickRequest("type")
		req.Intent.Kind = browsernode.SemanticActionKind_SEMANTIC_ACTION_KIND_TYPE
		req.Text = "hello"
		out, err := exec.Execute(context.Background(), req)
		if err != nil || !Successful(out) {
			t.Fatalf("type outcome=%+v err=%v", out, err)
		}
	})

	t.Run("select option remains first class", func(t *testing.T) {
		node := &probeNode{click: func(_ context.Context, in *browsernode.HumanClickRequest) (*browsernode.HumanClickResponse, error) {
			if in.GetIntent().GetKind() != browsernode.SemanticActionKind_SEMANTIC_ACTION_KIND_SELECT || in.GetIntent().GetSelect().GetValue() != "paid" {
				t.Fatalf("select semantics = %+v", in.GetIntent())
			}
			return &browsernode.HumanClickResponse{Outcome: stableOutcome(in.GetIntent())}, nil
		}}
		exec := newTestExecutor(t, node, nil, nil)
		req := validClickRequest("select")
		req.Intent.Kind = browsernode.SemanticActionKind_SEMANTIC_ACTION_KIND_SELECT
		req.Intent.Select = &browsernode.SelectOption{Selector: &browsernode.SelectOption_Value{Value: "paid"}}
		out, err := exec.Execute(context.Background(), req)
		if err != nil || !Successful(out) {
			t.Fatalf("select outcome=%+v err=%v", out, err)
		}
	})

	t.Run("viewport scroll needs no guessed element", func(t *testing.T) {
		node := &probeNode{scroll: func(_ context.Context, in *browsernode.HumanScrollRequest) (*browsernode.HumanScrollResponse, error) {
			scroll := in.GetIntent().GetScroll()
			if in.GetTarget() != nil || scroll.GetDirection() != browsernode.ScrollDirection_SCROLL_DIRECTION_DOWN ||
				scroll.GetDistance() != 480 || scroll.GetUnit() != browsernode.ScrollUnit_SCROLL_UNIT_CSS_PIXEL {
				t.Fatalf("scroll semantics = %+v", in)
			}
			return &browsernode.HumanScrollResponse{Outcome: stableOutcome(in.GetIntent())}, nil
		}}
		exec := newTestExecutor(t, node, nil, nil)
		req := validClickRequest("scroll")
		req.Element = nil
		req.Precondition.Candidate = nil
		req.Intent.Kind = browsernode.SemanticActionKind_SEMANTIC_ACTION_KIND_SCROLL
		req.Intent.Scroll = &browsernode.ScrollIntent{
			Direction: browsernode.ScrollDirection_SCROLL_DIRECTION_DOWN,
			Distance:  480,
			Unit:      browsernode.ScrollUnit_SCROLL_UNIT_CSS_PIXEL,
		}
		out, err := exec.Execute(context.Background(), req)
		if err != nil || !Successful(out) {
			t.Fatalf("scroll outcome=%+v err=%v", out, err)
		}
	})

	t.Run("scroll into view needs no distance tuple", func(t *testing.T) {
		node := &probeNode{scroll: func(_ context.Context, in *browsernode.HumanScrollRequest) (*browsernode.HumanScrollResponse, error) {
			scroll := in.GetIntent().GetScroll()
			if in.GetTarget().GetId() != 41 || scroll.GetScrollIntoViewTarget().GetId() != 41 ||
				scroll.GetDirection() != browsernode.ScrollDirection_SCROLL_DIRECTION_UNKNOWN || scroll.GetDistance() != 0 ||
				scroll.GetUnit() != browsernode.ScrollUnit_SCROLL_UNIT_UNKNOWN {
				t.Fatalf("scroll_into_view semantics = %+v", in)
			}
			return &browsernode.HumanScrollResponse{Outcome: stableOutcome(in.GetIntent())}, nil
		}}
		exec := newTestExecutor(t, node, nil, nil)
		req := validClickRequest("scroll-into-view")
		req.Intent.Kind = browsernode.SemanticActionKind_SEMANTIC_ACTION_KIND_SCROLL
		req.Intent.Scroll = &browsernode.ScrollIntent{
			ScrollIntoViewTarget: &browsernode.ElementRef{Id: req.Element.GetId()},
		}
		out, err := exec.Execute(context.Background(), req)
		if err != nil || !Successful(out) {
			t.Fatalf("scroll_into_view outcome=%+v err=%v", out, err)
		}
	})
}

func TestExecutorRejectsEmptyOrAmbiguousScrollIntent(t *testing.T) {
	tests := []struct {
		name   string
		scroll *browsernode.ScrollIntent
	}{
		{name: "empty", scroll: &browsernode.ScrollIntent{}},
		{name: "direction only", scroll: &browsernode.ScrollIntent{Direction: browsernode.ScrollDirection_SCROLL_DIRECTION_DOWN}},
		{name: "zero distance tuple", scroll: &browsernode.ScrollIntent{
			Direction: browsernode.ScrollDirection_SCROLL_DIRECTION_DOWN,
			Unit:      browsernode.ScrollUnit_SCROLL_UNIT_CSS_PIXEL,
		}},
		{name: "empty scroll into view ref", scroll: &browsernode.ScrollIntent{
			ScrollIntoViewTarget: &browsernode.ElementRef{},
		}},
		{name: "mismatched scroll into view ref", scroll: &browsernode.ScrollIntent{
			ScrollIntoViewTarget: &browsernode.ElementRef{Id: 99},
		}},
		{name: "valid target with partial distance tuple", scroll: &browsernode.ScrollIntent{
			Direction:            browsernode.ScrollDirection_SCROLL_DIRECTION_DOWN,
			ScrollIntoViewTarget: &browsernode.ElementRef{Id: 41},
		}},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			node := &probeNode{}
			exec := newTestExecutor(t, node, nil, nil)
			req := validClickRequest("invalid-scroll-" + tt.name)
			req.Intent.Kind = browsernode.SemanticActionKind_SEMANTIC_ACTION_KIND_SCROLL
			req.Intent.Scroll = tt.scroll

			out, err := exec.Execute(context.Background(), req)
			if err != nil {
				t.Fatalf("Execute error = %v", err)
			}
			if out.GetErrorCode() != browsernode.ActionErrorCode_ACTION_ERROR_CODE_INVALID_INTENT ||
				out.GetSideEffectState() != browsernode.SideEffectState_SIDE_EFFECT_STATE_NONE || node.inputCalls() != 0 {
				t.Fatalf("ambiguous scroll 未在输入前拒绝: outcome=%+v calls=%d", out, node.inputCalls())
			}
		})
	}
}

func TestExecutorNavigateAllowsInitialPageAndLeaseToBeAbsent(t *testing.T) {
	var gotNavigate *browsernode.NavigateRequest
	node := &probeNode{
		navigate: func(_ context.Context, in *browsernode.NavigateRequest) (*browsernode.NavigateResponse, error) {
			gotNavigate = in
			return &browsernode.NavigateResponse{Page: &browsernode.PageRef{Id: "page-created"}}, nil
		},
		assert: func(_ context.Context, in *browsernode.AssertRequest) (*browsernode.AssertResponse, error) {
			if in.GetPage().GetId() != "page-created" {
				t.Fatalf("navigate postcondition 未绑定新 page: %+v", in.GetPage())
			}
			return &browsernode.AssertResponse{Ok: true}, nil
		},
	}
	behavior := BehaviorFunc(func(context.Context, *Request) (*browsernode.BehaviorParams, error) {
		t.Fatal("navigate 不应调用行为合成")
		return nil, nil
	})
	exec := newTestExecutor(t, node, behavior, nil)
	req := &Request{
		Session: &browsernode.SessionHandle{Id: "session-1"},
		Intent: &browsernode.ActionIntent{
			ActionId: "initial-navigate", Kind: browsernode.SemanticActionKind_SEMANTIC_ACTION_KIND_NAVIGATE,
			Url: "https://example.test/start", WaitPolicy: &browsernode.WaitPolicy{Until: browsernode.WaitPolicy_UNTIL_LOAD},
			Postcondition: &browsernode.Assertion{Expression: "url_matches:start"},
		},
		Precondition: Precondition{PolicyApproved: true},
	}

	out, err := exec.Execute(context.Background(), req)
	if err != nil || !Successful(out) {
		t.Fatalf("initial navigate outcome=%+v err=%v", out, err)
	}
	if gotNavigate == nil || gotNavigate.GetPage() != nil || gotNavigate.GetUrl() != req.Intent.GetUrl() ||
		gotNavigate.GetWaitPolicy().GetUntil() != browsernode.WaitPolicy_UNTIL_LOAD {
		t.Fatalf("navigate request = %+v", gotNavigate)
	}
	if out.GetPage().GetId() != "page-created" || out.GetNavigationState() != browsernode.ActionNavigationState_ACTION_NAVIGATION_STATE_COMPLETED ||
		out.GetSideEffectState() != browsernode.SideEffectState_SIDE_EFFECT_STATE_COMPLETE ||
		out.GetTerminalState() != browsernode.ActionTerminalState_ACTION_TERMINAL_STATE_ASSERTED {
		t.Fatalf("navigate structured outcome = %+v", out)
	}
}

func TestExecutorNavigateStillChecksPolicyBeforeRPC(t *testing.T) {
	node := &probeNode{navigate: func(context.Context, *browsernode.NavigateRequest) (*browsernode.NavigateResponse, error) {
		t.Fatal("policy denied navigate 触达 BrowserNode")
		return nil, nil
	}}
	exec := newTestExecutor(t, node, nil, nil)
	out, err := exec.Execute(context.Background(), &Request{
		Session: &browsernode.SessionHandle{Id: "session-1"},
		Intent:  &browsernode.ActionIntent{ActionId: "denied-navigate", Kind: browsernode.SemanticActionKind_SEMANTIC_ACTION_KIND_NAVIGATE, Url: "https://example.test/"},
	})
	if err != nil || out.GetErrorCode() != browsernode.ActionErrorCode_ACTION_ERROR_CODE_POLICY_DENIED ||
		out.GetSideEffectState() != browsernode.SideEffectState_SIDE_EFFECT_STATE_NONE {
		t.Fatalf("policy denied navigate outcome=%+v err=%v", out, err)
	}
}

func TestExecutorWaitPollsBoundConditionOnLatestLease(t *testing.T) {
	assertions := 0
	node := &probeNode{assert: func(_ context.Context, in *browsernode.AssertRequest) (*browsernode.AssertResponse, error) {
		assertions++
		if in.GetPage().GetId() != "page-1" || in.GetAssertion().GetExpression() != "element_visible:#ready" {
			t.Fatalf("wait assertion 未绑定 page/condition: %+v", in)
		}
		return &browsernode.AssertResponse{Ok: assertions >= 2}, nil
	}}
	behavior := BehaviorFunc(func(context.Context, *Request) (*browsernode.BehaviorParams, error) {
		t.Fatal("wait 不应调用行为合成")
		return nil, nil
	})
	exec := newTestExecutor(t, node, behavior, nil)
	req := validClickRequest("wait-ready")
	req.Element = nil
	req.Precondition.Candidate = nil
	req.Intent.Kind = browsernode.SemanticActionKind_SEMANTIC_ACTION_KIND_WAIT
	req.Intent.WaitPolicy = &browsernode.WaitPolicy{TimeoutMs: 300}
	req.Intent.Postcondition = &browsernode.Assertion{Expression: "element_visible:#ready"}

	out, err := exec.Execute(context.Background(), req)
	if err != nil || !Successful(out) {
		t.Fatalf("wait outcome=%+v err=%v", out, err)
	}
	if assertions != 2 || out.GetSideEffectState() != browsernode.SideEffectState_SIDE_EFFECT_STATE_NONE ||
		out.GetObservedEpoch() != req.Precondition.PageState.GetEpoch() || out.GetPageState().GetSnapshotId() != "snapshot-7" {
		t.Fatalf("wait lease/outcome assertions=%d outcome=%+v", assertions, out)
	}
}

func TestExecutorWaitTimeoutHasNoInputSideEffect(t *testing.T) {
	node := &probeNode{assert: func(context.Context, *browsernode.AssertRequest) (*browsernode.AssertResponse, error) {
		return &browsernode.AssertResponse{Ok: false}, nil
	}}
	exec := newTestExecutor(t, node, nil, nil)
	req := validClickRequest("wait-timeout")
	req.Element = nil
	req.Precondition.Candidate = nil
	req.Intent.Kind = browsernode.SemanticActionKind_SEMANTIC_ACTION_KIND_WAIT
	req.Intent.WaitPolicy = &browsernode.WaitPolicy{TimeoutMs: 10}
	req.Intent.Postcondition = &browsernode.Assertion{Expression: "never"}

	out, err := exec.Execute(context.Background(), req)
	if err != nil || out.GetTerminalState() != browsernode.ActionTerminalState_ACTION_TERMINAL_STATE_TIMEOUT ||
		out.GetErrorCode() != browsernode.ActionErrorCode_ACTION_ERROR_CODE_TIMEOUT ||
		out.GetSideEffectState() != browsernode.SideEffectState_SIDE_EFFECT_STATE_NONE || node.inputCalls() != 0 {
		t.Fatalf("wait timeout outcome=%+v err=%v input_calls=%d", out, err, node.inputCalls())
	}
}

type probeNode struct {
	mu       sync.Mutex
	inputs   int
	navigate func(context.Context, *browsernode.NavigateRequest) (*browsernode.NavigateResponse, error)
	click    func(context.Context, *browsernode.HumanClickRequest) (*browsernode.HumanClickResponse, error)
	typeText func(context.Context, *browsernode.HumanTypeRequest) (*browsernode.HumanTypeResponse, error)
	scroll   func(context.Context, *browsernode.HumanScrollRequest) (*browsernode.HumanScrollResponse, error)
	assert   func(context.Context, *browsernode.AssertRequest) (*browsernode.AssertResponse, error)
}

func (p *probeNode) Navigate(ctx context.Context, req *browsernode.NavigateRequest, _ ...grpc.CallOption) (*browsernode.NavigateResponse, error) {
	if p.navigate != nil {
		return p.navigate(ctx, req)
	}
	return &browsernode.NavigateResponse{Page: &browsernode.PageRef{Id: "page-1"}}, nil
}

func (p *probeNode) HumanClick(ctx context.Context, req *browsernode.HumanClickRequest, _ ...grpc.CallOption) (*browsernode.HumanClickResponse, error) {
	p.recordInput()
	if p.click != nil {
		return p.click(ctx, req)
	}
	return &browsernode.HumanClickResponse{}, nil
}

func (p *probeNode) HumanType(ctx context.Context, req *browsernode.HumanTypeRequest, _ ...grpc.CallOption) (*browsernode.HumanTypeResponse, error) {
	p.recordInput()
	if p.typeText != nil {
		return p.typeText(ctx, req)
	}
	return &browsernode.HumanTypeResponse{}, nil
}

func (p *probeNode) HumanScroll(ctx context.Context, req *browsernode.HumanScrollRequest, _ ...grpc.CallOption) (*browsernode.HumanScrollResponse, error) {
	p.recordInput()
	if p.scroll != nil {
		return p.scroll(ctx, req)
	}
	return &browsernode.HumanScrollResponse{}, nil
}

func (p *probeNode) Assert(ctx context.Context, req *browsernode.AssertRequest, _ ...grpc.CallOption) (*browsernode.AssertResponse, error) {
	if p.assert != nil {
		return p.assert(ctx, req)
	}
	return &browsernode.AssertResponse{Ok: true}, nil
}

func (p *probeNode) recordInput() {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.inputs++
}

func (p *probeNode) inputCalls() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.inputs
}

func newTestExecutor(t *testing.T, node BrowserNode, behavior BehaviorHook, waiter StabilityWaiter) *SemanticActionExecutor {
	t.Helper()
	exec, err := New(Config{
		Node: node, Behavior: behavior, Waiter: waiter,
		Now: func() time.Time { return time.UnixMilli(1_000) }, WaitTimeout: time.Second,
	})
	if err != nil {
		t.Fatal(err)
	}
	return exec
}

func validClickRequest(actionID string) *Request {
	ref := &browsernode.ElementRef{Id: 41, SnapshotId: "snapshot-7", Epoch: 7}
	return &Request{
		Session: &browsernode.SessionHandle{Id: "session-1"},
		Page:    &browsernode.PageRef{Id: "page-1"},
		Element: ref,
		Intent: &browsernode.ActionIntent{
			ActionId: actionID, Kind: browsernode.SemanticActionKind_SEMANTIC_ACTION_KIND_CLICK,
			ExpectedSnapshotId: "snapshot-7", ExpectedEpoch: 7,
		},
		Precondition: Precondition{
			PageState: &browsernode.PageState{Status: browsernode.PageStateStatus_PAGE_STATE_STATUS_READY, SnapshotId: "snapshot-7", Epoch: 7},
			Candidate: &browsernode.AxNode{
				Ref: ref, Box: &browsernode.BoundingBox{X: 10, Y: 10, Width: 50, Height: 20},
				Visible: boolPtr(true), Occluded: boolPtr(false), InViewport: boolPtr(true),
				Disabled: boolPtr(false), Actionable: boolPtr(true), CandidateSafety: browsernode.CandidateSafety_CANDIDATE_SAFETY_SAFE,
			},
			PolicyApproved: true,
			Focused:        true,
		},
	}
}

func inputCompleteOutcome(intent *browsernode.ActionIntent, navigationStarted bool) *browsernode.ActionOutcome {
	navigation := browsernode.ActionNavigationState_ACTION_NAVIGATION_STATE_NOT_STARTED
	if navigationStarted {
		navigation = browsernode.ActionNavigationState_ACTION_NAVIGATION_STATE_STARTED
	}
	return &browsernode.ActionOutcome{
		ActionId: intent.GetActionId(), ExpectedEpoch: intent.GetExpectedEpoch(), ObservedEpoch: intent.GetExpectedEpoch(),
		Stages: []*browsernode.ActionStage{
			{Phase: browsernode.ActionPhase_ACTION_PHASE_INPUT_STARTED, TimestampMs: 1_001},
			{Phase: browsernode.ActionPhase_ACTION_PHASE_INPUT_COMPLETED, TimestampMs: 1_002},
		},
		SideEffectState:    browsernode.SideEffectState_SIDE_EFFECT_STATE_COMPLETE,
		NavigationState:    navigation,
		StabilityState:     browsernode.ActionStabilityState_ACTION_STABILITY_STATE_WAITING,
		PostconditionState: browsernode.ActionPostconditionState_ACTION_POSTCONDITION_STATE_PENDING,
		InputEventCount:    1,
	}
}

func stableOutcome(intent *browsernode.ActionIntent) *browsernode.ActionOutcome {
	out := inputCompleteOutcome(intent, false)
	out.TerminalState = browsernode.ActionTerminalState_ACTION_TERMINAL_STATE_STABLE
	out.StabilityState = browsernode.ActionStabilityState_ACTION_STABILITY_STATE_STABLE
	out.PostconditionState = browsernode.ActionPostconditionState_ACTION_POSTCONDITION_STATE_NOT_REQUESTED
	return out
}

func boolPtr(v bool) *bool { return &v }
