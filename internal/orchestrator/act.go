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
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	browsernode "github.com/WW-AI-Lab/Agent-RPA/api/proto"
	"github.com/WW-AI-Lab/Agent-RPA/internal/recorder"
	"github.com/WW-AI-Lab/Agent-RPA/internal/sensing"
	"github.com/WW-AI-Lab/Agent-RPA/pkg/skillpkg"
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

const (
	// defaultWaitTimeout 是 wait 条件的缺省失败边界。它决定"等多久算失败"，
	// 不是回放节奏参数，不进录制（I-2）。
	defaultWaitTimeout = 5 * time.Second
	waitPollInterval   = 100 * time.Millisecond
)

// vaultRefFull 与 recorder/skillpkg 的 vaultRef 定义一致（各自未导出，本地镜像）。
var vaultRefFull = regexp.MustCompile(`^%vault:[^%\s]+%$`)

// ActRequest 是单步拟人动作请求。Text 与 SecretRef 二选一；缺省输入来源标注
// 由底座按规则推导（见 resolveInput），Agent 也可显式给 Input 覆盖。
type ActRequest struct {
	// StepID 缺省时由 Run 自增生成。
	StepID string
	Action recorder.ActionType
	Intent string

	// TargetRef 是 observe 返回的 AX 元素句柄（click/type/select/scroll）。
	TargetRef int64

	// Text 是明文输入；SecretRef 是 %vault:...% 机密引用。二选一。
	Text      string
	SecretRef string

	URL       string // navigate
	Delta     int    // scroll 幅度意向；当前契约不承载，见 execute 内注释
	Option    string // select
	Condition string // wait 的断言条件
	TimeoutMS int    // wait 失败边界；<=0 用缺省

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

	// 定位器候选取执行前的 observe 缓存：TargetRef 的语义（role/name）以
	// Agent 决策时看到的快照为准，而非动作后的新页面。
	var target *recorder.AxInfo
	if info, ok := run.axCache[req.TargetRef]; ok {
		target = &info
	}

	if err := run.execute(ctx, s.now, req); err != nil {
		return nil, err
	}

	entry := recorder.Entry{
		StepID: stepID,
		Action: req.Action,
		Intent: req.Intent,
		Input:  resolveInput(req, run.intentParams),
	}
	if recorder.InteractiveActions[req.Action] {
		entry.Locators, entry.InsufficientLocators = recorder.CollectLocators(target, req.LocatorHints)
	}
	entry.Assertions = assertionCandidates(req, entry)

	// act 后采一次快照：页面新状态摘要返回给 Agent 校验，同时算页面指纹进
	// 录制（结晶期缓存键与漂移检测原料）。
	snapshotReq, snapshotResp, err := run.snapshotResponse(ctx, defaultObserveChannels, nil)
	if err != nil {
		return nil, fmt.Errorf("orchestrator: act 后采集页面状态失败: %w", err)
	}
	snap := snapshotResp.GetSnapshot()
	evaluation := sensing.EvaluateSnapshot(snapshotReq, snapshotResp, sensing.EvaluationOptions{})
	run.rememberPageState(evaluation.PageState)
	views := axViews(snap.GetAxTree())
	run.rememberAx(axViews(evaluation.SafeCandidates))
	entry.PageFingerprint = recorder.PageFingerprint(axInfos(views))

	if err := run.trace.Append(entry); err != nil {
		return nil, fmt.Errorf("orchestrator: 录制条目追加失败: %w", err)
	}

	return &ActResult{
		StepID:          stepID,
		AxTree:          views,
		DomSummary:      snap.GetDomSummary(),
		PageFingerprint: entry.PageFingerprint,
	}, nil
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

// execute 把白名单动作映射到 BrowserNode 拟人原语。调用方须持有 run.mu。
func (r *exploreRun) execute(ctx context.Context, now func() time.Time, req ActRequest) error {
	switch req.Action {
	case recorder.ActionNavigate:
		if req.URL == "" {
			return fmt.Errorf("orchestrator: navigate 缺少 url")
		}
		resp, err := r.client.Navigate(ctx, &browsernode.NavigateRequest{
			Session: r.session,
			Page:    r.page,
			Url:     req.URL,
		})
		if err != nil {
			return err
		}
		if p := resp.GetPage(); p != nil {
			r.page = p
		}
		return nil

	case recorder.ActionClick, recorder.ActionSelect:
		// select 经拟人点击目标选项完成（契约无独立 select 原语）；语义上
		// 仍记录为 select，结晶期据此产 select 节点。
		_, err := r.client.HumanClick(ctx, &browsernode.HumanClickRequest{
			Session: r.session,
			Page:    r.page,
			Element: &browsernode.ElementRef{Id: req.TargetRef},
		})
		return err

	case recorder.ActionTypeText:
		typeReq := &browsernode.HumanTypeRequest{
			Session: r.session,
			Page:    r.page,
			Element: &browsernode.ElementRef{Id: req.TargetRef},
		}
		if req.SecretRef != "" {
			// I-5：机密走 oneof 的 secret_ref 分支，明文永不进此路径。
			typeReq.TextSource = &browsernode.HumanTypeRequest_SecretRef{SecretRef: req.SecretRef}
		} else {
			typeReq.TextSource = &browsernode.HumanTypeRequest_Text{Text: req.Text}
		}
		_, err := r.client.HumanType(ctx, typeReq)
		return err

	case recorder.ActionScroll:
		// 契约的 HumanScroll 只表达"滚向目标元素"；Delta 不在契约字段内，
		// 滚动幅度/节奏由驱动按身份画像合成（I-2）。Delta 仍进输入标注，
		// 供结晶期理解语义。
		_, err := r.client.HumanScroll(ctx, &browsernode.HumanScrollRequest{
			Session: r.session,
			Page:    r.page,
			Target:  &browsernode.ElementRef{Id: req.TargetRef},
		})
		return err

	case recorder.ActionWait:
		return r.waitFor(ctx, now, req)
	}
	return fmt.Errorf("orchestrator: 动作 %q 无执行映射", req.Action)
}

// waitFor 轮询 BrowserNode.Assert 直到条件成立或越过失败边界。轮询节拍是
// 执行侧实现细节，不进录制。
func (r *exploreRun) waitFor(ctx context.Context, now func() time.Time, req ActRequest) error {
	if req.Condition == "" {
		return fmt.Errorf("orchestrator: wait 缺少 condition")
	}
	timeout := time.Duration(req.TimeoutMS) * time.Millisecond
	if timeout <= 0 {
		timeout = defaultWaitTimeout
	}
	deadline := now().Add(timeout)
	for {
		resp, err := r.client.Assert(ctx, &browsernode.AssertRequest{
			Session:   r.session,
			Page:      r.page,
			Assertion: &browsernode.Assertion{Expression: req.Condition},
		})
		if err != nil {
			return err
		}
		if resp.GetOk() {
			return nil
		}
		if !now().Before(deadline) {
			return fmt.Errorf("orchestrator: wait 条件 %q 在 %v 内未成立", req.Condition, timeout)
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(waitPollInterval):
		}
	}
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
		return req.Option
	case recorder.ActionScroll:
		if req.Delta != 0 {
			return strconv.Itoa(req.Delta)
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
		return []recorder.AssertionCandidate{{Kind: skillpkg.AssertCustom, Expr: req.Condition}}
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
