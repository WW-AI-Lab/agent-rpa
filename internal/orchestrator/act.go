// act.go 实现 act 原语（explore-record-crystallize 任务 2.3）：单步拟人动作
// 白名单映射到 BrowserNode 拟人原语，成功后即时录制（recorder spec：边探索边
// 即时录制），失败不录制。
//
// I-5 边界：机密只经 secret_ref（proto oneof 的 HumanTypeRequest_SecretRef
// 分支）过边界；明文 text 字段出现 %vault:...% 一律拒绝；错误信息不回显
// 调用方文本，杜绝明文入日志。
package orchestrator

import (
	"context"
	"fmt"
	"math"
	"regexp"
	"sort"
	"strconv"
	"strings"

	browsernode "github.com/WW-AI-Lab/Agent-RPA/api/proto"
	"github.com/WW-AI-Lab/Agent-RPA/internal/actionexec"
	"github.com/WW-AI-Lab/Agent-RPA/internal/recorder"
	"github.com/WW-AI-Lab/Agent-RPA/internal/sensing"
	"github.com/WW-AI-Lab/Agent-RPA/pkg/skillpkg"
	"google.golang.org/protobuf/proto"
)

// actWhitelist 是 act 可执行的语义动作集合：recorder 白名单去掉 extract
// （抽取是独立原语，不走 act）。不在集合内的动作拒绝且不触碰浏览器。
var actWhitelist = map[recorder.ActionType]bool{
	recorder.ActionNavigate: true,
	recorder.ActionClick:    true,
	recorder.ActionTypeText: true,
	recorder.ActionSelect:   true,
	recorder.ActionScroll:   true,
	recorder.ActionWait:     true,
}

// vaultRefFull 与 recorder/skillpkg 的 vaultRef 定义一致（各自未导出，本地镜像）。
var vaultRefFull = regexp.MustCompile(`^%vault:[^%\s]+%$`)

// ActRequest 是单步拟人动作请求。Text 与 SecretRef 二选一；缺省输入来源标注
// 由底座按规则推导（见 resolveInput），Agent 也可显式给 Input 覆盖。
type ActRequest struct {
	// StepID 缺省时由 Run 自增生成。
	StepID   string
	ActionID string
	Action   recorder.ActionType
	Intent   string

	// ExpectedSnapshotID/Epoch 是 Agent 作出决策时看到的 lease。兼容旧调用方：
	// 两者均为空时绑定 Run 最近一次可信 PageState；只填一项则由 executor
	// 作为 invalid/stale intent 失败关闭。
	ExpectedSnapshotID string
	ExpectedEpoch      uint64
	DeadlineUnixMS     int64
	WaitPolicy         *browsernode.WaitPolicy
	Postcondition      *browsernode.Assertion
	RequireFocus       bool
	// FocusKnown/Focused 只允许承载控制面已有的可信焦点事实。普通 Agent
	// inbound 没有该事实，FocusKnown=false 时由 driver 在首个输入前复核。
	FocusKnown bool
	Focused    bool
	Importance string
	// PolicyApproved 为 nil 时沿用旧 Explore act 已通过入口准入的兼容语义；
	// 新 inbound 必须显式传值，false 会在首个输入事件前拒绝。
	PolicyApproved *bool

	// TargetRef 是 observe 返回的 AX 元素句柄（click/type/select/scroll）。
	TargetRef int64

	// Text 是明文输入；SecretRef 是 %vault:...% 机密引用。二选一。
	Text      string
	SecretRef string

	URL       string // navigate
	Delta     int    // legacy scroll CSS-pixel distance
	Option    string // legacy select value
	Condition string // wait 的断言条件
	TimeoutMS int    // wait 失败边界；<=0 用缺省

	// Select/Scroll 是新的完整语义；Option/Delta 仅保留 additive 迁移兼容。
	Select *browsernode.SelectOption
	Scroll *browsernode.ScrollIntent

	// LocatorHints 是 Agent 从 DOM 摘要推得的额外定位器候选（css/xpath/attr）。
	LocatorHints []recorder.LocatorCandidate
	// Input 显式输入来源标注；nil 时按缺省规则推导。
	Input *recorder.InputBinding
	// AssertionHint 是 click 的"元素出现"断言表达提示；缺省用首个定位器值。
	AssertionHint string
}

// ActResult 是页面新状态摘要：契约无 URL 通道，以 act 后快照的 AX 摘要 +
// DOM 摘要 + 页面指纹代之，供 Agent 校验动作效果。
type ActResult struct {
	StepID          string
	AxTree          []AxNodeView
	DomSummary      string
	PageFingerprint string
	PageState       *browsernode.PageState
	Outcome         *browsernode.ActionOutcome
}

// Act 执行单步拟人动作并即时录制。校验（白名单/机密边界）先于任何浏览器
// 调用；执行失败的步不产生录制条目。
func (s *ExploreService) Act(ctx context.Context, runID string, req ActRequest) (*ActResult, error) {
	if req.Action == recorder.ActionExtract {
		return nil, fmt.Errorf("orchestrator: extract 是独立原语，不经 act 执行")
	}
	if !actWhitelist[req.Action] {
		return nil, fmt.Errorf("orchestrator: 动作 %q 不在拟人原语白名单内，拒绝执行", req.Action)
	}
	if err := validateActSecrets(req); err != nil {
		return nil, err
	}

	run, err := s.get(runID)
	if err != nil {
		return nil, err
	}
	run.mu.Lock()
	defer run.mu.Unlock()
	if run.state != RunActive {
		return nil, fmt.Errorf("orchestrator: run %s 处于 %s 状态，不能 act", runID, run.state)
	}

	stepID := req.StepID
	if stepID == "" {
		stepID = run.nextStepID()
	}
	actionID := req.ActionID
	if actionID == "" {
		// step_id 在 Run 内唯一；以 run_id 形成命名空间后，同一请求的显式
		// step_id 可稳定重建相同 action_id，且不同 Run 不碰撞。
		actionID = run.id + "/" + stepID
	}

	// 定位器候选取执行前的 observe 缓存：TargetRef 的语义（role/name）以
	// Agent 决策时看到的快照为准，而非动作后的新页面。
	var target *recorder.AxInfo
	if info, ok := run.axCache[req.TargetRef]; ok {
		target = &info
	}

	outcome, err := run.executeSemantic(ctx, req, actionID)
	if err != nil {
		return &ActResult{StepID: stepID, Outcome: outcome, PageState: clonePageState(run.latestPageState)}, err
	}
	// rejected/cancelled/timeout/failed/degraded 都不是可结晶的安全成功；
	// duplicate 是同一 attempt 的查询结果，也不得重复写一条技能步骤。
	if !actionexec.Successful(outcome) || outcome.GetDuplicate() {
		result := &ActResult{StepID: stepID, Outcome: outcome, PageState: clonePageState(run.latestPageState)}
		// wait 的历史 API 把超时作为失败 error 暴露；保留该兼容信号，同时
		// 仍返回结构化 outcome，调用方无需从 error 文本猜测副作用状态。
		if req.Action == recorder.ActionWait && outcome.GetTerminalState() == browsernode.ActionTerminalState_ACTION_TERMINAL_STATE_TIMEOUT {
			return result, fmt.Errorf("orchestrator: wait 超时（%s）", outcome.GetErrorCode())
		}
		return result, nil
	}
	if req.Action == recorder.ActionNavigate && outcome.GetPage() != nil {
		// Navigate 是唯一可以创建/切换 PageRef 的 act；必须在后续 snapshot
		// 前更新 Run page，保证新页面状态和录制证据来自实际目标 tab。
		run.page = cloneMessage(outcome.GetPage())
	}

	entry := recorder.Entry{
		StepID:   stepID,
		Action:   req.Action,
		Intent:   req.Intent,
		Input:    resolveInput(req, run.intentParams),
		Semantic: semanticRecord(run, req),
	}
	if recorder.InteractiveActions[req.Action] {
		entry.Locators, entry.InsufficientLocators = recorder.CollectLocators(target, req.LocatorHints)
	}
	entry.Assertions = assertionCandidates(req, entry)

	// act 后采一次快照：页面新状态摘要返回给 Agent 校验，同时算页面指纹进
	// 录制（结晶期缓存键与漂移检测原料）。
	snapshotReq, snapshotResp, err := run.snapshotResponse(ctx, defaultObserveChannels, nil)
	if err != nil {
		return &ActResult{StepID: stepID, Outcome: outcome, PageState: clonePageState(run.latestPageState)}, fmt.Errorf("orchestrator: act 后采集页面状态失败: %w", err)
	}
	snap := snapshotResp.GetSnapshot()
	evaluation := sensing.EvaluateSnapshot(snapshotReq, snapshotResp, sensing.EvaluationOptions{})
	run.rememberPageState(evaluation.PageState)
	run.rememberActionCandidates(evaluation.SafeCandidates)
	views := axViews(snap.GetAxTree())
	run.rememberAx(axViews(evaluation.SafeCandidates))
	entry.PageFingerprint = recorder.PageFingerprint(axInfos(views))
	outcome.PageState = clonePageState(evaluation.PageState)
	outcome.ObservedEpoch = evaluation.PageState.GetEpoch()

	if err := run.trace.Append(entry); err != nil {
		return nil, fmt.Errorf("orchestrator: 录制条目追加失败: %w", err)
	}

	return &ActResult{
		StepID:          stepID,
		AxTree:          views,
		DomSummary:      snap.GetDomSummary(),
		PageFingerprint: entry.PageFingerprint,
		PageState:       clonePageState(evaluation.PageState),
		Outcome:         outcome,
	}, nil
}

func semanticAction(action recorder.ActionType) bool {
	switch action {
	case recorder.ActionNavigate, recorder.ActionClick, recorder.ActionTypeText,
		recorder.ActionSelect, recorder.ActionScroll, recorder.ActionWait:
		return true
	default:
		return false
	}
}

// executeSemantic 从 Run 最近一次可信感知状态构造不可变 attempt。调用方提供
// 的 expected lease 若存在则原样保留，让共享 executor 能识别 stale；目标
// ElementRef 总是从当前 safe candidate 缓存防御性复制，绝不手造坐标。
func (r *exploreRun) executeSemantic(ctx context.Context, req ActRequest, actionID string) (*browsernode.ActionOutcome, error) {
	// wait 不允许脱离页面事实盲轮询。若这是会话的首个页面动作且尚无 lease，
	// 先确定性采集一次当前 page，再把该最新 lease 交给共享 executor。
	if req.Action == recorder.ActionWait && r.latestPageState == nil && r.page != nil {
		snapshotReq, snapshotResp, err := r.snapshotResponse(ctx, defaultObserveChannels, nil)
		if err != nil {
			return nil, fmt.Errorf("orchestrator: wait 绑定最新 PageState 失败: %w", err)
		}
		evaluation := sensing.EvaluateSnapshot(snapshotReq, snapshotResp, sensing.EvaluationOptions{})
		r.rememberPageState(evaluation.PageState)
		r.rememberActionCandidates(evaluation.SafeCandidates)
		r.rememberAx(axViews(evaluation.SafeCandidates))
	}
	state := clonePageState(r.latestPageState)
	expectedSnapshotID, expectedEpoch := req.ExpectedSnapshotID, req.ExpectedEpoch
	if expectedSnapshotID == "" && expectedEpoch == 0 && state != nil {
		expectedSnapshotID, expectedEpoch = state.GetSnapshotId(), state.GetEpoch()
	}

	waitPolicy := cloneMessage(req.WaitPolicy)
	postcondition := cloneMessage(req.Postcondition)
	if req.Action == recorder.ActionWait {
		if postcondition == nil && req.Condition != "" {
			postcondition = &browsernode.Assertion{Expression: req.Condition}
		}
		if waitPolicy == nil {
			waitPolicy = &browsernode.WaitPolicy{}
		}
		if waitPolicy.GetTimeoutMs() == 0 && req.TimeoutMS > 0 {
			waitPolicy.TimeoutMs = uint32(req.TimeoutMS)
		}
	}

	intent := &browsernode.ActionIntent{
		ActionId:           actionID,
		Kind:               semanticActionKind(req.Action),
		ExpectedSnapshotId: expectedSnapshotID,
		ExpectedEpoch:      expectedEpoch,
		DeadlineUnixMs:     req.DeadlineUnixMS,
		WaitPolicy:         waitPolicy,
		Postcondition:      postcondition,
		Select:             normalizedSelect(req),
		RequireFocus:       req.RequireFocus,
		Importance:         req.Importance,
		Url:                req.URL,
	}

	var element *browsernode.ElementRef
	var candidate *browsernode.AxNode
	if req.Action == recorder.ActionScroll {
		intent.Scroll, element, candidate = r.normalizedScroll(req, expectedSnapshotID, expectedEpoch)
	} else if req.Action == recorder.ActionClick || req.Action == recorder.ActionTypeText || req.Action == recorder.ActionSelect {
		element, candidate = r.boundCandidate(req.TargetRef, expectedSnapshotID, expectedEpoch)
	}

	policyApproved := true // nil preserves the pre-change Explore API compatibility.
	if req.PolicyApproved != nil {
		policyApproved = *req.PolicyApproved
	}
	return r.actions.Execute(ctx, &actionexec.Request{
		Session:   cloneMessage(r.session),
		Page:      cloneMessage(r.page),
		Element:   element,
		Intent:    intent,
		Text:      req.Text,
		SecretRef: req.SecretRef,
		Precondition: actionexec.Precondition{
			PageState:      state,
			Candidate:      candidate,
			PolicyApproved: policyApproved,
			FocusKnown:     req.FocusKnown,
			Focused:        req.Focused,
		},
	})
}

func semanticActionKind(action recorder.ActionType) browsernode.SemanticActionKind {
	switch action {
	case recorder.ActionNavigate:
		return browsernode.SemanticActionKind_SEMANTIC_ACTION_KIND_NAVIGATE
	case recorder.ActionClick:
		return browsernode.SemanticActionKind_SEMANTIC_ACTION_KIND_CLICK
	case recorder.ActionTypeText:
		return browsernode.SemanticActionKind_SEMANTIC_ACTION_KIND_TYPE
	case recorder.ActionSelect:
		return browsernode.SemanticActionKind_SEMANTIC_ACTION_KIND_SELECT
	case recorder.ActionScroll:
		return browsernode.SemanticActionKind_SEMANTIC_ACTION_KIND_SCROLL
	case recorder.ActionWait:
		return browsernode.SemanticActionKind_SEMANTIC_ACTION_KIND_WAIT
	default:
		return browsernode.SemanticActionKind_SEMANTIC_ACTION_KIND_UNKNOWN
	}
}

func normalizedSelect(req ActRequest) *browsernode.SelectOption {
	if req.Select != nil {
		return cloneMessage(req.Select)
	}
	if req.Option == "" {
		return nil
	}
	return &browsernode.SelectOption{Selector: &browsernode.SelectOption_Value{Value: req.Option}}
}

func (r *exploreRun) normalizedScroll(req ActRequest, expectedSnapshotID string, expectedEpoch uint64) (*browsernode.ScrollIntent, *browsernode.ElementRef, *browsernode.AxNode) {
	scroll := cloneMessage(req.Scroll)
	if scroll == nil {
		scroll = &browsernode.ScrollIntent{}
	}
	if req.Delta != 0 && scroll.GetDistance() == 0 {
		scroll.Distance = math.Abs(float64(req.Delta))
		scroll.Unit = browsernode.ScrollUnit_SCROLL_UNIT_CSS_PIXEL
		if req.Delta < 0 {
			scroll.Direction = browsernode.ScrollDirection_SCROLL_DIRECTION_UP
		} else {
			scroll.Direction = browsernode.ScrollDirection_SCROLL_DIRECTION_DOWN
		}
	}
	if req.TargetRef != 0 && scroll.GetScrollIntoViewTarget() == nil && scroll.GetContainer() == nil {
		scroll.ScrollIntoViewTarget = &browsernode.ElementRef{Id: req.TargetRef}
	}
	if container := scroll.GetContainer(); container != nil {
		scroll.Container, _ = r.boundCandidate(container.GetId(), expectedSnapshotID, expectedEpoch)
	}
	if target := scroll.GetScrollIntoViewTarget(); target != nil {
		scroll.ScrollIntoViewTarget, _ = r.boundCandidate(target.GetId(), expectedSnapshotID, expectedEpoch)
	}

	if target := scroll.GetScrollIntoViewTarget(); target != nil {
		return scroll, target, cloneAxNode(r.actionCandidates[target.GetId()])
	}
	if container := scroll.GetContainer(); container != nil {
		return scroll, container, cloneAxNode(r.actionCandidates[container.GetId()])
	}
	if req.TargetRef != 0 {
		element, candidate := r.boundCandidate(req.TargetRef, expectedSnapshotID, expectedEpoch)
		return scroll, element, candidate
	}
	return scroll, nil, nil
}

func (r *exploreRun) boundCandidate(ref int64, expectedSnapshotID string, expectedEpoch uint64) (*browsernode.ElementRef, *browsernode.AxNode) {
	if candidate := r.actionCandidates[ref]; candidate != nil && candidate.GetRef() != nil {
		return cloneMessage(candidate.GetRef()), cloneAxNode(candidate)
	}
	if ref == 0 {
		return nil, nil
	}
	// 仅保留句柄和调用方 lease 供 executor 形成结构化拒绝；没有候选事实时
	// 绝不把该 ref 当作 actionable，也不触发 BrowserNode 输入 RPC。
	return &browsernode.ElementRef{Id: ref, SnapshotId: expectedSnapshotID, Epoch: expectedEpoch}, nil
}

func semanticRecord(r *exploreRun, req ActRequest) *recorder.ActionSemantic {
	record := &recorder.ActionSemantic{
		RequireFocus: req.RequireFocus,
		Importance:   req.Importance,
	}
	if wait := req.WaitPolicy; wait != nil {
		record.WaitPolicy = waitPolicyName(wait.GetUntil())
		if wait.GetTimeoutMs() > 0 {
			timeout := int(wait.GetTimeoutMs())
			record.TimeoutMS = &timeout
		}
	} else if req.Action == recorder.ActionWait && req.TimeoutMS > 0 {
		timeout := req.TimeoutMS
		record.TimeoutMS = &timeout
	}
	if post := req.Postcondition; semanticAction(req.Action) && post != nil && post.GetExpression() != "" {
		record.Postcondition = &recorder.AssertionCandidate{Kind: skillpkg.AssertCustom, Expr: post.GetExpression()}
	} else if req.Action == recorder.ActionWait && req.Condition != "" {
		record.Postcondition = &recorder.AssertionCandidate{Kind: skillpkg.AssertCustom, Expr: req.Condition}
	}
	if selectOption := normalizedSelect(req); req.Action == recorder.ActionSelect && selectOption != nil {
		record.Select = selectSemantic(selectOption)
	}
	if req.Action == recorder.ActionScroll {
		scroll, _, _ := r.normalizedScroll(req, "", 0)
		record.Scroll = &recorder.ScrollSemantic{
			Direction:            scrollDirectionName(scroll.GetDirection()),
			Unit:                 scrollUnitName(scroll.GetUnit()),
			ReadingIntent:        scroll.GetReadingIntent(),
			Container:            r.semanticLocator(scroll.GetContainer().GetId()),
			ScrollIntoViewTarget: r.semanticLocator(scroll.GetScrollIntoViewTarget().GetId()),
		}
		if scroll.GetDistance() > 0 {
			distance := scroll.GetDistance()
			record.Scroll.Distance = &distance
		}
	}
	return record
}

func selectSemantic(option *browsernode.SelectOption) *recorder.SelectSemantic {
	out := &recorder.SelectSemantic{}
	switch selector := option.GetSelector().(type) {
	case *browsernode.SelectOption_Value:
		value := selector.Value
		out.Value = &value
	case *browsernode.SelectOption_Label:
		label := selector.Label
		out.Label = &label
	case *browsernode.SelectOption_Index:
		index := int(selector.Index)
		out.Index = &index
	}
	return out
}

func (r *exploreRun) semanticLocator(ref int64) string {
	info, ok := r.axCache[ref]
	if !ok {
		return ""
	}
	parts := make([]string, 0, 2)
	if info.Role != "" {
		parts = append(parts, "role="+info.Role)
	}
	if info.Name != "" {
		parts = append(parts, "name="+info.Name)
	}
	return strings.Join(parts, " ")
}

func waitPolicyName(until browsernode.WaitPolicy_Until) string {
	switch until {
	case browsernode.WaitPolicy_UNTIL_LOAD:
		return "load"
	case browsernode.WaitPolicy_UNTIL_DOMCONTENTLOADED:
		return "domcontentloaded"
	case browsernode.WaitPolicy_UNTIL_NETWORKIDLE:
		return "networkidle"
	default:
		return ""
	}
}

func scrollDirectionName(direction browsernode.ScrollDirection) string {
	switch direction {
	case browsernode.ScrollDirection_SCROLL_DIRECTION_UP:
		return "up"
	case browsernode.ScrollDirection_SCROLL_DIRECTION_DOWN:
		return "down"
	case browsernode.ScrollDirection_SCROLL_DIRECTION_LEFT:
		return "left"
	case browsernode.ScrollDirection_SCROLL_DIRECTION_RIGHT:
		return "right"
	default:
		return ""
	}
}

func scrollUnitName(unit browsernode.ScrollUnit) string {
	switch unit {
	case browsernode.ScrollUnit_SCROLL_UNIT_CSS_PIXEL:
		return "css_pixel"
	case browsernode.ScrollUnit_SCROLL_UNIT_VIEWPORT:
		return "viewport"
	case browsernode.ScrollUnit_SCROLL_UNIT_PAGE:
		return "page"
	default:
		return ""
	}
}

func cloneMessage[T proto.Message](in T) T {
	if any(in) == nil {
		var zero T
		return zero
	}
	return proto.Clone(in).(T)
}

// validateActSecrets 在执行前钉死机密边界（I-5），避免"已执行但录制被
// recorder 拒收"的半状态。错误信息刻意不含 req.Text / req.Input 的值。
func validateActSecrets(req ActRequest) error {
	if req.Text != "" && req.SecretRef != "" {
		return fmt.Errorf("orchestrator: text 与 secret_ref 只能二选一")
	}
	if strings.Contains(req.Text, "%vault:") {
		return fmt.Errorf("orchestrator: 明文 text 字段不得携带 %%vault:...%% 占位，机密请改用 secret_ref 传入")
	}
	if req.SecretRef != "" {
		if req.Action != recorder.ActionTypeText {
			return fmt.Errorf("orchestrator: secret_ref 只支持 type 动作（当前 %q）", req.Action)
		}
		if !vaultRefFull.MatchString(req.SecretRef) {
			return fmt.Errorf("orchestrator: secret_ref 必须是 %%vault:<path>%% 占位")
		}
		if req.Input != nil && req.Input.Source != recorder.SourceSecret {
			return fmt.Errorf("orchestrator: 携带 secret_ref 的动作，输入来源标注必须是 secret（当前 %q）", req.Input.Source)
		}
	}
	return nil
}

// resolveInput 推导输入来源标注（recorder spec：标注输入来源以支撑参数化）。
// Agent 显式给 Input 时优先（默会知识在 Agent 侧）；缺省规则：secret_ref→
// secret；值命中意图参数→intent_param（param_hint 填参数名）；否则 constant。
func resolveInput(req ActRequest, intentParams map[string]string) *recorder.InputBinding {
	if req.Input != nil {
		return req.Input
	}
	if req.SecretRef != "" {
		return &recorder.InputBinding{Source: recorder.SourceSecret, Value: req.SecretRef}
	}
	value := primaryInputValue(req)
	if value == "" {
		return nil
	}
	if name, ok := matchIntentParam(value, intentParams); ok {
		return &recorder.InputBinding{Source: recorder.SourceIntentParam, Value: value, ParamHint: name}
	}
	return &recorder.InputBinding{Source: recorder.SourceConstant, Value: value}
}

// primaryInputValue 提取动作的主输入值（缺省来源标注的比对对象）。
func primaryInputValue(req ActRequest) string {
	switch req.Action {
	case recorder.ActionTypeText:
		return req.Text
	case recorder.ActionNavigate:
		return req.URL
	case recorder.ActionSelect:
		if option := normalizedSelect(req); option != nil {
			switch selector := option.GetSelector().(type) {
			case *browsernode.SelectOption_Value:
				return selector.Value
			case *browsernode.SelectOption_Label:
				return selector.Label
			case *browsernode.SelectOption_Index:
				return strconv.FormatUint(uint64(selector.Index), 10)
			}
		}
	case recorder.ActionScroll:
		if req.Delta != 0 {
			return strconv.Itoa(req.Delta)
		}
		if req.Scroll != nil && req.Scroll.GetDistance() != 0 {
			return strconv.FormatFloat(req.Scroll.GetDistance(), 'f', -1, 64)
		}
	}
	return ""
}

// matchIntentParam 检查值是否命中某个意图参数；命中多个时取字典序最小的
// 参数名，保证标注确定性（同输入同标注）。
func matchIntentParam(value string, params map[string]string) (string, bool) {
	var names []string
	for name, v := range params {
		if v == value {
			names = append(names, name)
		}
	}
	if len(names) == 0 {
		return "", false
	}
	sort.Strings(names)
	return names[0], true
}

// assertionCandidates 按动作类型采集断言候选：navigate→url_matches，
// click→element_appears（提示优先，缺省用首个定位器值），type/select→
// value_equals，wait→custom（条件表达式本身即判据，结晶期据此固化 wait
// 节点的 args.condition）。机密输入的断言表达只见 %vault:...% 占位（I-5），
// 真实比对由回放期经 Vault 解引用完成。
func assertionCandidates(req ActRequest, entry recorder.Entry) []recorder.AssertionCandidate {
	switch req.Action {
	case recorder.ActionNavigate:
		return []recorder.AssertionCandidate{recorder.URLAssertion(req.URL)}
	case recorder.ActionWait:
		expr := req.Condition
		if req.Postcondition != nil && req.Postcondition.GetExpression() != "" {
			expr = req.Postcondition.GetExpression()
		}
		return []recorder.AssertionCandidate{{Kind: skillpkg.AssertCustom, Expr: expr}}
	case recorder.ActionClick:
		expr := req.AssertionHint
		if expr == "" && len(entry.Locators) > 0 {
			expr = entry.Locators[0].Value
		}
		if expr == "" {
			return nil
		}
		return []recorder.AssertionCandidate{recorder.ElementAppearsAssertion(expr)}
	case recorder.ActionTypeText, recorder.ActionSelect:
		if entry.Input == nil || entry.Input.Value == "" {
			return nil
		}
		return []recorder.AssertionCandidate{recorder.ValueEqualsAssertion(entry.Input.Value)}
	}
	return nil
}

// axInfos 把 observe 视图换算为 recorder 的采集输入类型。
func axInfos(views []AxNodeView) []recorder.AxInfo {
	out := make([]recorder.AxInfo, 0, len(views))
	for _, v := range views {
		out = append(out, recorder.AxInfo{Ref: v.Ref, Role: v.Role, Name: v.Name})
	}
	return out
}
