package actionexec

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"time"

	browsernode "github.com/WW-AI-Lab/Agent-RPA/api/proto"
	"google.golang.org/grpc"
	"google.golang.org/protobuf/proto"
)

const (
	defaultWaitTimeout = 5 * time.Second
	defaultCacheSize   = 256
	waitPollInterval   = 50 * time.Millisecond
)

// BrowserNode 是安全语义动作编排所需的最小 BrowserNode 子集。接口保持在
// proto 契约层，不感知 CDP、Patchright 或任何具体 driver（I-1）。
type BrowserNode interface {
	Navigate(context.Context, *browsernode.NavigateRequest, ...grpc.CallOption) (*browsernode.NavigateResponse, error)
	HumanClick(context.Context, *browsernode.HumanClickRequest, ...grpc.CallOption) (*browsernode.HumanClickResponse, error)
	HumanType(context.Context, *browsernode.HumanTypeRequest, ...grpc.CallOption) (*browsernode.HumanTypeResponse, error)
	HumanScroll(context.Context, *browsernode.HumanScrollRequest, ...grpc.CallOption) (*browsernode.HumanScrollResponse, error)
	Assert(context.Context, *browsernode.AssertRequest, ...grpc.CallOption) (*browsernode.AssertResponse, error)
}

// BehaviorHook 只生成契约允许的行为约束，不得返回逐帧轨迹或固定时序。
// 探索与回放可把各自的 behavior synthesizer 适配到这个共享接缝。
type BehaviorHook interface {
	Synthesize(context.Context, *Request) (*browsernode.BehaviorParams, error)
}

// BehaviorFunc 便于调用方以函数适配已有 behavior synthesizer。
type BehaviorFunc func(context.Context, *Request) (*browsernode.BehaviorParams, error)

func (f BehaviorFunc) Synthesize(ctx context.Context, req *Request) (*browsernode.BehaviorParams, error) {
	return f(ctx, req)
}

// StabilityWaiter 对一次动作后的页面稳定性做确定性、有界探测。具体信号可由
// Snapshot/network/document-ready 组合提供；共享 executor 不依赖其 driver 实现。
type StabilityWaiter interface {
	Wait(context.Context, *WaitRequest) (*WaitResult, error)
}

// WaitFunc 便于测试与现有 wait policy 适配。
type WaitFunc func(context.Context, *WaitRequest) (*WaitResult, error)

func (f WaitFunc) Wait(ctx context.Context, req *WaitRequest) (*WaitResult, error) {
	return f(ctx, req)
}

// Precondition 是上层基于最新可信感知状态形成的输入前事实。PolicyApproved
// 必须显式为 true；零值按 fail closed 处理。FocusKnown=false 表示控制面
// 没有可信焦点事实，此时必须把最终焦点校验留给 BrowserNode 的输入前门禁，
// 不能把 Go bool 零值误当成“已确认失焦”。
type Precondition struct {
	PageState      *browsernode.PageState
	Candidate      *browsernode.AxNode
	PolicyApproved bool
	FocusKnown     bool
	Focused        bool
}

// Request 是一次不可变语义动作 attempt。ActionIntent.action_id 必须由调用方
// 提供；executor 绝不自动生成或以新 ID 重试非幂等输入。
type Request struct {
	Session      *browsernode.SessionHandle
	Page         *browsernode.PageRef
	Element      *browsernode.ElementRef
	Intent       *browsernode.ActionIntent
	Text         string
	SecretRef    string
	Precondition Precondition
}

// WaitRequest 携带 driver 已报告的阶段状态，供 waiter 在剩余 deadline 内判断
// navigation/stability；waiter 不得再次注入输入。
type WaitRequest struct {
	Session *browsernode.SessionHandle
	Page    *browsernode.PageRef
	Intent  *browsernode.ActionIntent
	Outcome *browsernode.ActionOutcome
}

// WaitResult 只承载确定性完成事实。Stable=false 且无 error 仍不是成功。
type WaitResult struct {
	Stable          bool
	NavigationState browsernode.ActionNavigationState
	ObservedEpoch   uint64
	PageState       *browsernode.PageState
}

// Config 为共享 executor 注入浏览器端口、行为合成与稳定探测接缝。
type Config struct {
	Node        BrowserNode
	Behavior    BehaviorHook
	Waiter      StabilityWaiter
	CacheSize   int
	Now         func() time.Time
	WaitTimeout time.Duration
}

// SemanticActionExecutor 串行编排安全门、行为合成、输入、稳定等待和断言。
// action_id cache 只负责控制面同进程的重复提交；driver 仍须执行最终
// epoch/ref 校验与 session-scoped 去重，以封住 TOCTOU 和响应丢失窗口。
type SemanticActionExecutor struct {
	node        BrowserNode
	behavior    BehaviorHook
	waiter      StabilityWaiter
	now         func() time.Time
	waitTimeout time.Duration
	cacheSize   int

	mu       sync.Mutex
	attempts map[string]*attempt
	order    []string
}

type attempt struct {
	done    chan struct{}
	outcome *browsernode.ActionOutcome
}

// New 创建共享 executor。Node 为必需依赖；Behavior 可省略（由 driver 使用
// profile/seed 默认值采样），Waiter 可省略但此时 driver 必须已报告 stable。
func New(cfg Config) (*SemanticActionExecutor, error) {
	if cfg.Node == nil {
		return nil, fmt.Errorf("actionexec: BrowserNode 不能为空")
	}
	if cfg.CacheSize <= 0 {
		cfg.CacheSize = defaultCacheSize
	}
	if cfg.Now == nil {
		cfg.Now = time.Now
	}
	if cfg.WaitTimeout <= 0 {
		cfg.WaitTimeout = defaultWaitTimeout
	}
	return &SemanticActionExecutor{
		node:        cfg.Node,
		behavior:    cfg.Behavior,
		waiter:      cfg.Waiter,
		now:         cfg.Now,
		waitTimeout: cfg.WaitTimeout,
		cacheSize:   cfg.CacheSize,
		attempts:    make(map[string]*attempt),
	}, nil
}

// Execute 执行一个且仅一个 action_id attempt。语义拒绝、取消和超时以
// ActionOutcome 返回；非 nil error 只表示 behavior/BrowserNode/wait/assert 的
// 基础设施故障，调用方仍必须保存并检查同时返回的 outcome。
func (e *SemanticActionExecutor) Execute(ctx context.Context, req *Request) (*browsernode.ActionOutcome, error) {
	if req == nil || req.Intent == nil || req.Intent.GetActionId() == "" {
		return rejectedOutcome(intentOf(req), 0, browsernode.ActionErrorCode_ACTION_ERROR_CODE_INVALID_INTENT, e.now()), nil
	}

	key := attemptKey(req)
	current, duplicate := e.begin(key)
	if duplicate {
		return e.duplicate(ctx, req.Intent, current), nil
	}

	var final *browsernode.ActionOutcome
	defer func() { e.finish(key, current, final) }()

	if out := e.validate(ctx, req); out != nil {
		final = out
		return final, nil
	}
	if req.Intent.GetKind() == browsernode.SemanticActionKind_SEMANTIC_ACTION_KIND_WAIT {
		final, err := e.executeWait(ctx, req)
		return final, err
	}

	var behavior *browsernode.BehaviorParams
	var err error
	if requiresBehavior(req.Intent.GetKind()) {
		behavior, err = e.synthesize(ctx, req)
	}
	if err != nil {
		final = preInputFailure(req.Intent, err, e.now())
		return final, err
	}
	// cancellation/deadline may arrive during behavior synthesis. The last
	// control-plane check immediately before the RPC keeps the zero-event gate.
	if out := e.validateContext(ctx, req.Intent); out != nil {
		final = out
		return final, nil
	}

	out, err := e.invoke(ctx, req, behavior)
	if err != nil {
		final = e.inputFailure(ctx, req.Intent, out, err)
		return final, err
	}
	final = NormalizeOutcome(out, req.Intent.GetActionId(), req.Intent.GetExpectedEpoch())
	ensurePreludeStages(final, e.now())
	// ActionTerminalState 没有 input_completed 终态：driver 把已完成输入交给
	// 控制面的 deterministic waiter 时 terminal 仍为 UNKNOWN。只在明确带有
	// input_completed 阶段和已知副作用时解除 NormalizeOutcome 的 legacy
	// degraded 标记；真正的旧空 response 仍保持 unknown/degraded。
	if final.GetDegraded() && hasCompletedInput(final) && final.GetSideEffectState() != browsernode.SideEffectState_SIDE_EFFECT_STATE_UNKNOWN {
		final.Degraded = false
	}
	if terminalFailure(final) || final.GetDegraded() {
		return final, nil
	}

	if !isStable(final) {
		final, err = e.wait(ctx, req, final)
		if err != nil {
			return final, err
		}
		if terminalFailure(final) || !isStable(final) {
			return final, nil
		}
	}

	final, err = e.assert(ctx, req, final)
	return final, err
}

func (e *SemanticActionExecutor) synthesize(ctx context.Context, req *Request) (*browsernode.BehaviorParams, error) {
	if e.behavior == nil {
		return nil, nil
	}
	return e.behavior.Synthesize(ctx, cloneRequest(req))
}

func (e *SemanticActionExecutor) invoke(ctx context.Context, req *Request, behavior *browsernode.BehaviorParams) (*browsernode.ActionOutcome, error) {
	intent := proto.Clone(req.Intent).(*browsernode.ActionIntent)
	switch intent.GetKind() {
	case browsernode.SemanticActionKind_SEMANTIC_ACTION_KIND_NAVIGATE:
		out := navigateStartedOutcome(intent, e.now())
		resp, err := e.node.Navigate(ctx, &browsernode.NavigateRequest{
			Session: clone(req.Session), Page: clone(req.Page), Url: intent.GetUrl(), WaitPolicy: clone(intent.GetWaitPolicy()),
		})
		if err != nil {
			return out, err
		}
		page := clone(req.Page)
		if resp != nil && resp.GetPage() != nil {
			page = clone(resp.GetPage())
		}
		if page == nil || page.GetId() == "" {
			out.TerminalState = browsernode.ActionTerminalState_ACTION_TERMINAL_STATE_FAILED
			out.ErrorCode = browsernode.ActionErrorCode_ACTION_ERROR_CODE_INVALID_INTENT
			out.Degraded = true
			return out, nil
		}
		out.Page = page
		out.TerminalState = browsernode.ActionTerminalState_ACTION_TERMINAL_STATE_STABLE
		out.NavigationState = browsernode.ActionNavigationState_ACTION_NAVIGATION_STATE_COMPLETED
		out.StabilityState = browsernode.ActionStabilityState_ACTION_STABILITY_STATE_STABLE
		out.SideEffectState = browsernode.SideEffectState_SIDE_EFFECT_STATE_COMPLETE
		if intent.GetPostcondition() == nil {
			out.PostconditionState = browsernode.ActionPostconditionState_ACTION_POSTCONDITION_STATE_NOT_REQUESTED
		} else {
			out.PostconditionState = browsernode.ActionPostconditionState_ACTION_POSTCONDITION_STATE_PENDING
		}
		ensureStage(out, browsernode.ActionPhase_ACTION_PHASE_STABLE, e.now())
		return out, nil
	case browsernode.SemanticActionKind_SEMANTIC_ACTION_KIND_CLICK,
		browsernode.SemanticActionKind_SEMANTIC_ACTION_KIND_SELECT:
		resp, err := e.node.HumanClick(ctx, &browsernode.HumanClickRequest{
			Session: clone(req.Session), Page: clone(req.Page), Element: clone(req.Element),
			Behavior: clone(behavior), Intent: intent,
		})
		if resp == nil {
			return nil, err
		}
		return resp.GetOutcome(), err
	case browsernode.SemanticActionKind_SEMANTIC_ACTION_KIND_TYPE:
		in := &browsernode.HumanTypeRequest{
			Session: clone(req.Session), Page: clone(req.Page), Element: clone(req.Element),
			Behavior: clone(behavior), Intent: intent,
		}
		if req.SecretRef != "" {
			in.TextSource = &browsernode.HumanTypeRequest_SecretRef{SecretRef: req.SecretRef}
		} else {
			in.TextSource = &browsernode.HumanTypeRequest_Text{Text: req.Text}
		}
		resp, err := e.node.HumanType(ctx, in)
		if resp == nil {
			return nil, err
		}
		return resp.GetOutcome(), err
	case browsernode.SemanticActionKind_SEMANTIC_ACTION_KIND_SCROLL:
		resp, err := e.node.HumanScroll(ctx, &browsernode.HumanScrollRequest{
			Session: clone(req.Session), Page: clone(req.Page), Target: clone(req.Element),
			Behavior: clone(behavior), Intent: intent,
		})
		if resp == nil {
			return nil, err
		}
		return resp.GetOutcome(), err
	default:
		return nil, fmt.Errorf("actionexec: 不支持的 action kind %s", intent.GetKind())
	}
}

func (e *SemanticActionExecutor) wait(ctx context.Context, req *Request, out *browsernode.ActionOutcome) (*browsernode.ActionOutcome, error) {
	if e.waiter == nil {
		out.Degraded = true
		out.TerminalState = browsernode.ActionTerminalState_ACTION_TERMINAL_STATE_FAILED
		out.StabilityState = browsernode.ActionStabilityState_ACTION_STABILITY_STATE_UNKNOWN
		out.ErrorCode = browsernode.ActionErrorCode_ACTION_ERROR_CODE_UNKNOWN
		return out, fmt.Errorf("actionexec: driver 未报告 stable 且未配置 StabilityWaiter")
	}

	waitCtx, cancel := e.waitContext(ctx, req.Intent)
	defer cancel()
	out.StabilityState = browsernode.ActionStabilityState_ACTION_STABILITY_STATE_WAITING
	result, err := e.waiter.Wait(waitCtx, &WaitRequest{
		Session: clone(req.Session), Page: clone(req.Page), Intent: clone(req.Intent), Outcome: clone(out),
	})
	if result != nil {
		if result.NavigationState != browsernode.ActionNavigationState_ACTION_NAVIGATION_STATE_UNKNOWN {
			out.NavigationState = result.NavigationState
		}
		if result.ObservedEpoch != 0 {
			out.ObservedEpoch = result.ObservedEpoch
		}
		if result.PageState != nil {
			out.PageState = clone(result.PageState)
		}
	}
	if err != nil {
		if errors.Is(err, context.Canceled) || errors.Is(waitCtx.Err(), context.Canceled) {
			out.TerminalState = browsernode.ActionTerminalState_ACTION_TERMINAL_STATE_CANCELLED
			out.ErrorCode = browsernode.ActionErrorCode_ACTION_ERROR_CODE_CANCELLED
			out.Retryable = false
			return out, nil
		}
		if errors.Is(err, context.DeadlineExceeded) || errors.Is(waitCtx.Err(), context.DeadlineExceeded) {
			return timeoutAfterInput(out), nil
		}
		out.TerminalState = browsernode.ActionTerminalState_ACTION_TERMINAL_STATE_FAILED
		out.ErrorCode = browsernode.ActionErrorCode_ACTION_ERROR_CODE_UNKNOWN
		out.Retryable = false
		return out, err
	}
	if result == nil || !result.Stable {
		return timeoutAfterInput(out), nil
	}
	out.StabilityState = browsernode.ActionStabilityState_ACTION_STABILITY_STATE_STABLE
	out.TerminalState = browsernode.ActionTerminalState_ACTION_TERMINAL_STATE_STABLE
	out.ErrorCode = browsernode.ActionErrorCode_ACTION_ERROR_CODE_UNKNOWN
	if req.Intent.GetPostcondition() == nil {
		out.PostconditionState = browsernode.ActionPostconditionState_ACTION_POSTCONDITION_STATE_NOT_REQUESTED
	} else {
		out.PostconditionState = browsernode.ActionPostconditionState_ACTION_POSTCONDITION_STATE_PENDING
	}
	ensureStage(out, browsernode.ActionPhase_ACTION_PHASE_STABLE, e.now())
	return out, nil
}

func (e *SemanticActionExecutor) assert(ctx context.Context, req *Request, out *browsernode.ActionOutcome) (*browsernode.ActionOutcome, error) {
	post := req.Intent.GetPostcondition()
	if post == nil {
		out.TerminalState = browsernode.ActionTerminalState_ACTION_TERMINAL_STATE_STABLE
		out.PostconditionState = browsernode.ActionPostconditionState_ACTION_POSTCONDITION_STATE_NOT_REQUESTED
		return out, nil
	}

	assertCtx, cancel := e.waitContext(ctx, req.Intent)
	defer cancel()
	out.PostconditionState = browsernode.ActionPostconditionState_ACTION_POSTCONDITION_STATE_PENDING
	resp, err := e.node.Assert(assertCtx, &browsernode.AssertRequest{
		Session: clone(req.Session), Page: actionPage(req, out), Assertion: clone(post),
	})
	if err != nil {
		if errors.Is(err, context.Canceled) || errors.Is(assertCtx.Err(), context.Canceled) {
			out.TerminalState = browsernode.ActionTerminalState_ACTION_TERMINAL_STATE_CANCELLED
			out.ErrorCode = browsernode.ActionErrorCode_ACTION_ERROR_CODE_CANCELLED
			return out, nil
		}
		if errors.Is(err, context.DeadlineExceeded) || errors.Is(assertCtx.Err(), context.DeadlineExceeded) {
			out.TerminalState = browsernode.ActionTerminalState_ACTION_TERMINAL_STATE_TIMEOUT
			out.ErrorCode = browsernode.ActionErrorCode_ACTION_ERROR_CODE_TIMEOUT
			out.Retryable = false
			return out, nil
		}
		out.TerminalState = browsernode.ActionTerminalState_ACTION_TERMINAL_STATE_FAILED
		out.ErrorCode = browsernode.ActionErrorCode_ACTION_ERROR_CODE_UNKNOWN
		return out, err
	}
	if resp == nil || !resp.GetOk() {
		out.TerminalState = browsernode.ActionTerminalState_ACTION_TERMINAL_STATE_FAILED
		out.PostconditionState = browsernode.ActionPostconditionState_ACTION_POSTCONDITION_STATE_FAILED
		out.ErrorCode = browsernode.ActionErrorCode_ACTION_ERROR_CODE_ASSERTION_FAILED
		out.Retryable = true
		return out, nil
	}
	out.TerminalState = browsernode.ActionTerminalState_ACTION_TERMINAL_STATE_ASSERTED
	out.PostconditionState = browsernode.ActionPostconditionState_ACTION_POSTCONDITION_STATE_ASSERTED
	out.ErrorCode = browsernode.ActionErrorCode_ACTION_ERROR_CODE_UNKNOWN
	out.Retryable = false
	ensureStage(out, browsernode.ActionPhase_ACTION_PHASE_ASSERTED, e.now())
	return out, nil
}

func (e *SemanticActionExecutor) validate(ctx context.Context, req *Request) *browsernode.ActionOutcome {
	if out := e.validateContext(ctx, req.Intent); out != nil {
		return out
	}
	intent := req.Intent
	observedEpoch := uint64(0)
	if req.Precondition.PageState != nil {
		observedEpoch = req.Precondition.PageState.GetEpoch()
	}
	reject := func(code browsernode.ActionErrorCode) *browsernode.ActionOutcome {
		out := rejectedOutcome(intent, observedEpoch, code, e.now())
		// 拒绝结果也携带只读页面事实，供 Agent 比较 expected lease 后决定
		// 重观察或停止；不得只给 epoch 而丢失 snapshot identity。
		out.PageState = clone(req.Precondition.PageState)
		return out
	}
	if req.Session == nil || req.Session.GetId() == "" {
		return reject(browsernode.ActionErrorCode_ACTION_ERROR_CODE_INVALID_INTENT)
	}
	if !validActionInput(req) {
		return reject(browsernode.ActionErrorCode_ACTION_ERROR_CODE_INVALID_INTENT)
	}
	if !req.Precondition.PolicyApproved {
		return reject(browsernode.ActionErrorCode_ACTION_ERROR_CODE_POLICY_DENIED)
	}
	// 初次导航是建立 PageRef 与可信 lease 的动作，因此允许 page/PageState/
	// expected lease 缺失；session、policy、deadline 与 URL 仍在输入前强制校验。
	if intent.GetKind() == browsernode.SemanticActionKind_SEMANTIC_ACTION_KIND_NAVIGATE {
		return nil
	}
	if req.Page == nil || req.Page.GetId() == "" || intent.GetExpectedSnapshotId() == "" || intent.GetExpectedEpoch() == 0 {
		return reject(browsernode.ActionErrorCode_ACTION_ERROR_CODE_INVALID_INTENT)
	}
	state := req.Precondition.PageState
	if state == nil || state.GetSnapshotId() != intent.GetExpectedSnapshotId() || state.GetEpoch() != intent.GetExpectedEpoch() {
		return reject(browsernode.ActionErrorCode_ACTION_ERROR_CODE_STALE_REF)
	}
	if state.GetBlocked() || state.GetStatus() == browsernode.PageStateStatus_PAGE_STATE_STATUS_BLOCKED || hasBlockingBlocker(state) {
		return reject(browsernode.ActionErrorCode_ACTION_ERROR_CODE_BLOCKED)
	}
	if state.GetStatus() != browsernode.PageStateStatus_PAGE_STATE_STATUS_READY {
		return reject(browsernode.ActionErrorCode_ACTION_ERROR_CODE_TARGET_NOT_ACTIONABLE)
	}
	if intent.GetRequireFocus() && req.Precondition.FocusKnown && !req.Precondition.Focused {
		return reject(browsernode.ActionErrorCode_ACTION_ERROR_CODE_FOCUS_LOST)
	}
	if requiresCandidate(req) && !actionableCandidate(req.Element, req.Precondition.Candidate, intent) {
		return reject(browsernode.ActionErrorCode_ACTION_ERROR_CODE_TARGET_NOT_ACTIONABLE)
	}
	return nil
}

func (e *SemanticActionExecutor) validateContext(ctx context.Context, intent *browsernode.ActionIntent) *browsernode.ActionOutcome {
	now := e.now()
	if err := ctx.Err(); err != nil {
		return cancelledBeforeInput(intent, now)
	}
	if deadline := intent.GetDeadlineUnixMs(); deadline > 0 && now.UnixMilli() >= deadline {
		return rejectedOutcome(intent, intent.GetExpectedEpoch(), browsernode.ActionErrorCode_ACTION_ERROR_CODE_DEADLINE_EXCEEDED, now)
	}
	return nil
}

func (e *SemanticActionExecutor) inputFailure(ctx context.Context, intent *browsernode.ActionIntent, partial *browsernode.ActionOutcome, err error) *browsernode.ActionOutcome {
	out := NormalizeOutcome(partial, intent.GetActionId(), intent.GetExpectedEpoch())
	inputMayHaveStarted := partial == nil || out.GetInputEventCount() > 0 || hasInputStage(out)
	if inputMayHaveStarted && out.GetSideEffectState() == browsernode.SideEffectState_SIDE_EFFECT_STATE_NONE {
		out.SideEffectState = browsernode.SideEffectState_SIDE_EFFECT_STATE_UNKNOWN
	}
	if errors.Is(err, context.Canceled) || errors.Is(ctx.Err(), context.Canceled) {
		out.TerminalState = browsernode.ActionTerminalState_ACTION_TERMINAL_STATE_CANCELLED
		out.ErrorCode = browsernode.ActionErrorCode_ACTION_ERROR_CODE_CANCELLED
	} else if errors.Is(err, context.DeadlineExceeded) || errors.Is(ctx.Err(), context.DeadlineExceeded) {
		out.TerminalState = browsernode.ActionTerminalState_ACTION_TERMINAL_STATE_TIMEOUT
		out.ErrorCode = browsernode.ActionErrorCode_ACTION_ERROR_CODE_TIMEOUT
		out.StabilityState = browsernode.ActionStabilityState_ACTION_STABILITY_STATE_TIMEOUT
	} else {
		out.TerminalState = browsernode.ActionTerminalState_ACTION_TERMINAL_STATE_FAILED
		out.ErrorCode = browsernode.ActionErrorCode_ACTION_ERROR_CODE_UNKNOWN
	}
	out.Retryable = false
	return out
}

func (e *SemanticActionExecutor) waitContext(parent context.Context, intent *browsernode.ActionIntent) (context.Context, context.CancelFunc) {
	timeout := e.waitTimeout
	if wp := intent.GetWaitPolicy(); wp != nil && wp.GetTimeoutMs() > 0 {
		timeout = time.Duration(wp.GetTimeoutMs()) * time.Millisecond
	}
	if unixMS := intent.GetDeadlineUnixMs(); unixMS > 0 {
		remaining := time.UnixMilli(unixMS).Sub(e.now())
		if remaining < timeout {
			timeout = remaining
		}
	}
	if timeout <= 0 {
		ctx, cancel := context.WithCancel(parent)
		cancel()
		return ctx, func() {}
	}
	return context.WithTimeout(parent, timeout)
}

func (e *SemanticActionExecutor) begin(key string) (*attempt, bool) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if existing := e.attempts[key]; existing != nil {
		return existing, true
	}
	a := &attempt{done: make(chan struct{})}
	e.attempts[key] = a
	e.order = append(e.order, key)
	return a, false
}

func (e *SemanticActionExecutor) finish(key string, a *attempt, out *browsernode.ActionOutcome) {
	e.mu.Lock()
	defer e.mu.Unlock()
	a.outcome = clone(out)
	close(a.done)
	for len(e.order) > e.cacheSize {
		oldest := e.order[0]
		old := e.attempts[oldest]
		select {
		case <-old.done:
			delete(e.attempts, oldest)
			e.order = e.order[1:]
		default:
			// Never evict an in-flight attempt: doing so could permit duplicate input.
			return
		}
	}
}

func (e *SemanticActionExecutor) duplicate(ctx context.Context, intent *browsernode.ActionIntent, a *attempt) *browsernode.ActionOutcome {
	select {
	case <-a.done:
		e.mu.Lock()
		out := clone(a.outcome)
		e.mu.Unlock()
		if out == nil {
			out = legacyDegradedOutcome(intent.GetActionId(), intent.GetExpectedEpoch())
		}
		out.Duplicate = true
		out.ErrorCode = browsernode.ActionErrorCode_ACTION_ERROR_CODE_DUPLICATE
		out.Retryable = false
		return out
	case <-ctx.Done():
		out := cancelledBeforeInput(intent, e.now())
		out.Duplicate = true
		return out
	}
}

func attemptKey(req *Request) string {
	// action_id 的幂等域是 session。特别是初次 navigate 会把 page 从空值
	// 更新为新 PageRef；若 page 参与 key，同一 attempt 在响应丢失后重发会
	// 因 page 变化绕过去重并再次导航。
	return req.Session.GetId() + "\x00" + req.Intent.GetActionId()
}

func (e *SemanticActionExecutor) executeWait(ctx context.Context, req *Request) (*browsernode.ActionOutcome, error) {
	intent := req.Intent
	out := &browsernode.ActionOutcome{
		ActionId: intent.GetActionId(), ExpectedEpoch: intent.GetExpectedEpoch(), ObservedEpoch: req.Precondition.PageState.GetEpoch(),
		SideEffectState:    browsernode.SideEffectState_SIDE_EFFECT_STATE_NONE,
		NavigationState:    browsernode.ActionNavigationState_ACTION_NAVIGATION_STATE_NOT_STARTED,
		StabilityState:     browsernode.ActionStabilityState_ACTION_STABILITY_STATE_WAITING,
		PostconditionState: browsernode.ActionPostconditionState_ACTION_POSTCONDITION_STATE_PENDING,
		PageState:          clone(req.Precondition.PageState),
		Stages: []*browsernode.ActionStage{
			{Phase: browsernode.ActionPhase_ACTION_PHASE_ACCEPTED, TimestampMs: e.now().UnixMilli()},
			{Phase: browsernode.ActionPhase_ACTION_PHASE_PRECONDITION_VALIDATED, TimestampMs: e.now().UnixMilli()},
		},
	}
	waitCtx, cancel := e.waitContext(ctx, intent)
	defer cancel()

	for {
		resp, err := e.node.Assert(waitCtx, &browsernode.AssertRequest{
			Session: clone(req.Session), Page: clone(req.Page), Assertion: clone(intent.GetPostcondition()),
		})
		if err != nil {
			if errors.Is(err, context.Canceled) || errors.Is(waitCtx.Err(), context.Canceled) {
				out.TerminalState = browsernode.ActionTerminalState_ACTION_TERMINAL_STATE_CANCELLED
				out.ErrorCode = browsernode.ActionErrorCode_ACTION_ERROR_CODE_CANCELLED
				out.Retryable = false
				return out, nil
			}
			if errors.Is(err, context.DeadlineExceeded) || errors.Is(waitCtx.Err(), context.DeadlineExceeded) {
				return waitTimeoutOutcome(out), nil
			}
			out.TerminalState = browsernode.ActionTerminalState_ACTION_TERMINAL_STATE_FAILED
			out.ErrorCode = browsernode.ActionErrorCode_ACTION_ERROR_CODE_UNKNOWN
			out.Retryable = false
			return out, err
		}
		if resp != nil && resp.GetOk() {
			out.TerminalState = browsernode.ActionTerminalState_ACTION_TERMINAL_STATE_ASSERTED
			out.StabilityState = browsernode.ActionStabilityState_ACTION_STABILITY_STATE_STABLE
			out.PostconditionState = browsernode.ActionPostconditionState_ACTION_POSTCONDITION_STATE_ASSERTED
			ensureStage(out, browsernode.ActionPhase_ACTION_PHASE_STABLE, e.now())
			ensureStage(out, browsernode.ActionPhase_ACTION_PHASE_ASSERTED, e.now())
			return out, nil
		}

		timer := time.NewTimer(waitPollInterval)
		select {
		case <-waitCtx.Done():
			timer.Stop()
			if errors.Is(waitCtx.Err(), context.Canceled) {
				out.TerminalState = browsernode.ActionTerminalState_ACTION_TERMINAL_STATE_CANCELLED
				out.ErrorCode = browsernode.ActionErrorCode_ACTION_ERROR_CODE_CANCELLED
				return out, nil
			}
			return waitTimeoutOutcome(out), nil
		case <-timer.C:
		}
	}
}

func navigateStartedOutcome(intent *browsernode.ActionIntent, now time.Time) *browsernode.ActionOutcome {
	return &browsernode.ActionOutcome{
		ActionId: intent.GetActionId(), ExpectedEpoch: intent.GetExpectedEpoch(),
		TerminalState:      browsernode.ActionTerminalState_ACTION_TERMINAL_STATE_UNKNOWN,
		SideEffectState:    browsernode.SideEffectState_SIDE_EFFECT_STATE_UNKNOWN,
		NavigationState:    browsernode.ActionNavigationState_ACTION_NAVIGATION_STATE_STARTED,
		StabilityState:     browsernode.ActionStabilityState_ACTION_STABILITY_STATE_WAITING,
		PostconditionState: browsernode.ActionPostconditionState_ACTION_POSTCONDITION_STATE_NOT_REQUESTED,
		Stages:             []*browsernode.ActionStage{{Phase: browsernode.ActionPhase_ACTION_PHASE_NAVIGATION_STARTED, TimestampMs: now.UnixMilli()}},
	}
}

func waitTimeoutOutcome(out *browsernode.ActionOutcome) *browsernode.ActionOutcome {
	out.TerminalState = browsernode.ActionTerminalState_ACTION_TERMINAL_STATE_TIMEOUT
	out.StabilityState = browsernode.ActionStabilityState_ACTION_STABILITY_STATE_TIMEOUT
	out.PostconditionState = browsernode.ActionPostconditionState_ACTION_POSTCONDITION_STATE_FAILED
	out.ErrorCode = browsernode.ActionErrorCode_ACTION_ERROR_CODE_TIMEOUT
	out.Retryable = true
	return out
}

func actionPage(req *Request, out *browsernode.ActionOutcome) *browsernode.PageRef {
	if out != nil && out.GetPage() != nil {
		return clone(out.GetPage())
	}
	return clone(req.Page)
}

func rejectedOutcome(intent *browsernode.ActionIntent, observedEpoch uint64, code browsernode.ActionErrorCode, now time.Time) *browsernode.ActionOutcome {
	if intent == nil {
		intent = &browsernode.ActionIntent{}
	}
	return &browsernode.ActionOutcome{
		ActionId:           intent.GetActionId(),
		TerminalState:      browsernode.ActionTerminalState_ACTION_TERMINAL_STATE_REJECTED,
		Stages:             []*browsernode.ActionStage{{Phase: browsernode.ActionPhase_ACTION_PHASE_ACCEPTED, TimestampMs: now.UnixMilli()}},
		ExpectedEpoch:      intent.GetExpectedEpoch(),
		ObservedEpoch:      observedEpoch,
		SideEffectState:    browsernode.SideEffectState_SIDE_EFFECT_STATE_NONE,
		NavigationState:    browsernode.ActionNavigationState_ACTION_NAVIGATION_STATE_NOT_STARTED,
		StabilityState:     browsernode.ActionStabilityState_ACTION_STABILITY_STATE_NOT_WAITED,
		PostconditionState: browsernode.ActionPostconditionState_ACTION_POSTCONDITION_STATE_NOT_REQUESTED,
		ErrorCode:          code,
		Retryable:          code == browsernode.ActionErrorCode_ACTION_ERROR_CODE_STALE_REF || code == browsernode.ActionErrorCode_ACTION_ERROR_CODE_TARGET_NOT_ACTIONABLE,
	}
}

func cancelledBeforeInput(intent *browsernode.ActionIntent, now time.Time) *browsernode.ActionOutcome {
	out := rejectedOutcome(intent, intent.GetExpectedEpoch(), browsernode.ActionErrorCode_ACTION_ERROR_CODE_CANCELLED, now)
	out.TerminalState = browsernode.ActionTerminalState_ACTION_TERMINAL_STATE_CANCELLED
	out.Retryable = false
	return out
}

func preInputFailure(intent *browsernode.ActionIntent, err error, now time.Time) *browsernode.ActionOutcome {
	if errors.Is(err, context.Canceled) {
		return cancelledBeforeInput(intent, now)
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return rejectedOutcome(intent, intent.GetExpectedEpoch(), browsernode.ActionErrorCode_ACTION_ERROR_CODE_DEADLINE_EXCEEDED, now)
	}
	out := rejectedOutcome(intent, intent.GetExpectedEpoch(), browsernode.ActionErrorCode_ACTION_ERROR_CODE_INVALID_INTENT, now)
	out.TerminalState = browsernode.ActionTerminalState_ACTION_TERMINAL_STATE_FAILED
	return out
}

func timeoutAfterInput(out *browsernode.ActionOutcome) *browsernode.ActionOutcome {
	out.TerminalState = browsernode.ActionTerminalState_ACTION_TERMINAL_STATE_TIMEOUT
	out.StabilityState = browsernode.ActionStabilityState_ACTION_STABILITY_STATE_TIMEOUT
	out.ErrorCode = browsernode.ActionErrorCode_ACTION_ERROR_CODE_TIMEOUT
	out.Retryable = false
	if out.GetNavigationState() == browsernode.ActionNavigationState_ACTION_NAVIGATION_STATE_STARTED {
		out.SideEffectState = browsernode.SideEffectState_SIDE_EFFECT_STATE_UNKNOWN
	}
	return out
}

func actionableCandidate(element *browsernode.ElementRef, candidate *browsernode.AxNode, intent *browsernode.ActionIntent) bool {
	if element == nil || element.GetId() == 0 || candidate == nil || candidate.GetRef() == nil {
		return false
	}
	ref := candidate.GetRef()
	if ref.GetId() != element.GetId() || ref.GetSnapshotId() != intent.GetExpectedSnapshotId() || ref.GetEpoch() != intent.GetExpectedEpoch() ||
		element.GetSnapshotId() != intent.GetExpectedSnapshotId() || element.GetEpoch() != intent.GetExpectedEpoch() {
		return false
	}
	box := candidate.GetBox()
	if box == nil || box.GetWidth() <= 0 || box.GetHeight() <= 0 ||
		candidate.Visible == nil || !candidate.GetVisible() ||
		candidate.Occluded == nil || candidate.GetOccluded() ||
		candidate.InViewport == nil || !candidate.GetInViewport() ||
		candidate.Disabled == nil || candidate.GetDisabled() ||
		candidate.Actionable == nil || !candidate.GetActionable() ||
		candidate.GetCandidateSafety() != browsernode.CandidateSafety_CANDIDATE_SAFETY_SAFE {
		return false
	}
	return true
}

func requiresCandidate(req *Request) bool {
	switch req.Intent.GetKind() {
	case browsernode.SemanticActionKind_SEMANTIC_ACTION_KIND_NAVIGATE,
		browsernode.SemanticActionKind_SEMANTIC_ACTION_KIND_WAIT:
		return false
	case browsernode.SemanticActionKind_SEMANTIC_ACTION_KIND_SCROLL:
		scroll := req.Intent.GetScroll()
		return req.Element != nil || scroll.GetContainer() != nil || scroll.GetScrollIntoViewTarget() != nil
	default:
		return true
	}
}

func validActionInput(req *Request) bool {
	switch req.Intent.GetKind() {
	case browsernode.SemanticActionKind_SEMANTIC_ACTION_KIND_NAVIGATE:
		return req.Intent.GetUrl() != "" && req.Intent.GetSelect() == nil && req.Intent.GetScroll() == nil && req.Text == "" && req.SecretRef == ""
	case browsernode.SemanticActionKind_SEMANTIC_ACTION_KIND_WAIT:
		return req.Intent.GetUrl() == "" && req.Intent.GetPostcondition().GetExpression() != "" &&
			req.Intent.GetSelect() == nil && req.Intent.GetScroll() == nil && req.Text == "" && req.SecretRef == "" && req.Element == nil
	case browsernode.SemanticActionKind_SEMANTIC_ACTION_KIND_CLICK:
		return req.Intent.GetSelect() == nil && req.Intent.GetScroll() == nil
	case browsernode.SemanticActionKind_SEMANTIC_ACTION_KIND_TYPE:
		return (req.Text == "") != (req.SecretRef == "") && req.Intent.GetSelect() == nil && req.Intent.GetScroll() == nil
	case browsernode.SemanticActionKind_SEMANTIC_ACTION_KIND_SELECT:
		return req.Intent.GetSelect() != nil && req.Intent.GetSelect().Selector != nil && req.Intent.GetScroll() == nil
	case browsernode.SemanticActionKind_SEMANTIC_ACTION_KIND_SCROLL:
		return validScrollInput(req)
	default:
		return false
	}
}

func requiresBehavior(kind browsernode.SemanticActionKind) bool {
	switch kind {
	case browsernode.SemanticActionKind_SEMANTIC_ACTION_KIND_CLICK,
		browsernode.SemanticActionKind_SEMANTIC_ACTION_KIND_TYPE,
		browsernode.SemanticActionKind_SEMANTIC_ACTION_KIND_SELECT,
		browsernode.SemanticActionKind_SEMANTIC_ACTION_KIND_SCROLL:
		return true
	default:
		return false
	}
}

func validScrollInput(req *Request) bool {
	scroll := req.Intent.GetScroll()
	if scroll == nil {
		return false
	}

	// 距离滚动的三个字段是一个原子语义组；只填写其中一部分（包括零距离）
	// 会让 driver 猜测方向或单位，因此即使同时带 scroll_into_view 也拒绝。
	hasDistanceFields := scroll.GetDirection() != browsernode.ScrollDirection_SCROLL_DIRECTION_UNKNOWN ||
		scroll.GetDistance() != 0 || scroll.GetUnit() != browsernode.ScrollUnit_SCROLL_UNIT_UNKNOWN
	distanceValid := scroll.GetDirection() != browsernode.ScrollDirection_SCROLL_DIRECTION_UNKNOWN &&
		scroll.GetDistance() > 0 && scroll.GetUnit() != browsernode.ScrollUnit_SCROLL_UNIT_UNKNOWN
	if hasDistanceFields && !distanceValid {
		return false
	}

	// scroll_into_view 是与距离滚动并列的一等 intent，可以不带 distance/unit。
	// proto target 必须已解析为有效 ref，并与 HumanScrollRequest.target 一致；
	// snapshot/epoch/actionability 继续由通用 candidate gate 验证。
	target := scroll.GetScrollIntoViewTarget()
	targetValid := target != nil && target.GetId() != 0 && req.Element != nil && target.GetId() == req.Element.GetId()
	if target != nil && !targetValid {
		return false
	}
	if container := scroll.GetContainer(); container != nil && container.GetId() == 0 {
		return false
	}
	return distanceValid || targetValid
}

func hasBlockingBlocker(state *browsernode.PageState) bool {
	for _, blocker := range state.GetBlockers() {
		if blocker.GetBlocking() {
			return true
		}
	}
	return false
}

func hasInputStage(out *browsernode.ActionOutcome) bool {
	for _, stage := range out.GetStages() {
		if stage.GetPhase() == browsernode.ActionPhase_ACTION_PHASE_INPUT_STARTED || stage.GetPhase() == browsernode.ActionPhase_ACTION_PHASE_INPUT_COMPLETED {
			return true
		}
	}
	return false
}

func hasCompletedInput(out *browsernode.ActionOutcome) bool {
	for _, stage := range out.GetStages() {
		if stage.GetPhase() == browsernode.ActionPhase_ACTION_PHASE_INPUT_COMPLETED {
			return true
		}
	}
	return false
}

func terminalFailure(out *browsernode.ActionOutcome) bool {
	switch out.GetTerminalState() {
	case browsernode.ActionTerminalState_ACTION_TERMINAL_STATE_REJECTED,
		browsernode.ActionTerminalState_ACTION_TERMINAL_STATE_CANCELLED,
		browsernode.ActionTerminalState_ACTION_TERMINAL_STATE_TIMEOUT,
		browsernode.ActionTerminalState_ACTION_TERMINAL_STATE_FAILED:
		return true
	default:
		return false
	}
}

func isStable(out *browsernode.ActionOutcome) bool {
	return out.GetStabilityState() == browsernode.ActionStabilityState_ACTION_STABILITY_STATE_STABLE
}

func ensureStage(out *browsernode.ActionOutcome, phase browsernode.ActionPhase, now time.Time) {
	for _, stage := range out.GetStages() {
		if stage.GetPhase() == phase {
			return
		}
	}
	out.Stages = append(out.Stages, &browsernode.ActionStage{Phase: phase, TimestampMs: now.UnixMilli()})
}

func ensurePreludeStages(out *browsernode.ActionOutcome, now time.Time) {
	hasAccepted := false
	hasValidated := false
	for _, stage := range out.GetStages() {
		switch stage.GetPhase() {
		case browsernode.ActionPhase_ACTION_PHASE_ACCEPTED:
			hasAccepted = true
		case browsernode.ActionPhase_ACTION_PHASE_PRECONDITION_VALIDATED:
			hasValidated = true
		}
	}
	prelude := make([]*browsernode.ActionStage, 0, 2)
	if !hasAccepted {
		prelude = append(prelude, &browsernode.ActionStage{Phase: browsernode.ActionPhase_ACTION_PHASE_ACCEPTED, TimestampMs: now.UnixMilli()})
	}
	if !hasValidated {
		prelude = append(prelude, &browsernode.ActionStage{Phase: browsernode.ActionPhase_ACTION_PHASE_PRECONDITION_VALIDATED, TimestampMs: now.UnixMilli()})
	}
	if len(prelude) > 0 {
		out.Stages = append(prelude, out.Stages...)
	}
}

func intentOf(req *Request) *browsernode.ActionIntent {
	if req == nil {
		return nil
	}
	return req.Intent
}

func clone[T proto.Message](in T) T {
	if any(in) == nil {
		var zero T
		return zero
	}
	return proto.Clone(in).(T)
}

func cloneRequest(in *Request) *Request {
	if in == nil {
		return nil
	}
	out := *in
	out.Session = clone(in.Session)
	out.Page = clone(in.Page)
	out.Element = clone(in.Element)
	out.Intent = clone(in.Intent)
	out.Precondition.PageState = clone(in.Precondition.PageState)
	out.Precondition.Candidate = clone(in.Precondition.Candidate)
	return &out
}
