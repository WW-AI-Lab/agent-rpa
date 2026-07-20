// primitives.go 实现顺序原语执行（tasks 3.1，切片 B）：navigate/click/type/
// select/scroll/wait。交互原语一律经 BehaviorSynthesizer（spec：不得瞬时
// 机器式操作）；wait 轮询契约 Assert 直到条件成立或越过失败边界（timeout_ms
// 是失败边界而非回放节奏参数，I-2）。动作→契约映射语义与探索期
// orchestrator/act.go 对齐：同一驱动同时服务探索与回放。
package interpreter

import (
	"context"
	"fmt"
	"regexp"
	"strings"
	"time"

	browsernode "github.com/WW-AI-Lab/Agent-RPA/api/proto"
	"github.com/WW-AI-Lab/Agent-RPA/internal/actionexec"
	"github.com/WW-AI-Lab/Agent-RPA/pkg/skillpkg"
)

const (
	// defaultWaitTimeout 是 wait 条件的缺省失败边界：决定"等多久算失败"，
	// 不影响交互节奏（节奏由行为合成器重采样，I-2）。与探索期 act.go 取值
	// 一致，保证同一 wait 语义跨探索/回放判定一致。
	defaultWaitTimeout = 5 * time.Second
	// waitPollInterval 是轮询节拍：执行侧实现细节，不来自技能包（I-2）。
	waitPollInterval = 100 * time.Millisecond
)

// vaultRefFull 与 orchestrator/recorder/skillpkg 的 vaultRef 定义一致
// （各自未导出，本地镜像）。
var vaultRefFull = regexp.MustCompile(`^%vault:[^%\s]+%$`)

// execNavigate 执行 navigate 节点：绑定 URL 后经契约 Navigate；绑定后 URL
// 记入步输出，供 ${steps.<id>.out.url} 步间引用。
func (e *engine) execNavigate(ctx context.Context, id string, n skillpkg.Node) error {
	if n.Args == nil || n.Args.URL == "" {
		return fmt.Errorf("interpreter: 节点 %q（navigate）缺少 args.url", id)
	}
	url, err := e.bindString(id, n.Args.URL)
	if err != nil {
		return err
	}
	wp, err := navigateWaitPolicy(id, n.Args.WaitPolicy)
	if err != nil {
		return err
	}
	resp, err := e.client.Navigate(ctx, &browsernode.NavigateRequest{
		Session:    e.session,
		Page:       e.page,
		Url:        url,
		WaitPolicy: wp,
	})
	if err != nil {
		return err
	}
	if p := resp.GetPage(); p != nil {
		e.page = p
	}
	e.rc.SetStepOutput(id, "url", url)
	return nil
}

// navigateWaitPolicy 把技能包 wait_policy 枚举映射为契约 WaitPolicy；空串
// 表示不指定（驱动缺省）。契约外取值报错而非静默忽略：直构 Package 绕过
// schema 校验时这里是最后防线。
func navigateWaitPolicy(id, policy string) (*browsernode.WaitPolicy, error) {
	switch policy {
	case "":
		return nil, nil
	case "load":
		return &browsernode.WaitPolicy{Until: browsernode.WaitPolicy_UNTIL_LOAD}, nil
	case "domcontentloaded":
		return &browsernode.WaitPolicy{Until: browsernode.WaitPolicy_UNTIL_DOMCONTENTLOADED}, nil
	case "networkidle":
		return &browsernode.WaitPolicy{Until: browsernode.WaitPolicy_UNTIL_NETWORKIDLE}, nil
	}
	return nil, fmt.Errorf("interpreter: 节点 %q 的 wait_policy %q 不在 skill-package 契约枚举内", id, policy)
}

// execInteract 执行交互原语（click/type/select/scroll）：定位器有序束尝试
// （locate.go）→ 组装动作意图 → 经 BehaviorSynthesizer 落到契约拟人原语。
// 本函数只传"做什么"；轨迹/时序由合成器每次重采样（I-2）。
func (e *engine) execInteract(ctx context.Context, id string, n skillpkg.Node) error {
	snapshot, err := e.captureActionPrecondition(ctx)
	if err != nil {
		return err
	}
	ref, err := e.resolveActionTarget(ctx, id, n, snapshot)
	if err != nil {
		return err
	}
	act, err := e.buildSemanticAction(ctx, id, n, ref, snapshot)
	if err != nil {
		return err
	}
	actionRef := actionTargetRef(ref, act.Semantic)
	outcome, execErr := e.actionExec.Execute(ctx, &actionexec.Request{
		Session:   e.session,
		Page:      e.page,
		Element:   actionRef,
		Intent:    act.Semantic,
		Text:      act.Text,
		SecretRef: act.SecretRef,
		Precondition: actionexec.Precondition{
			PageState:      snapshot.GetPageState(),
			Candidate:      candidateForRef(snapshot, actionRef),
			PolicyApproved: true, // 技能回放在进入解释器前已经过 policy gate。
			Focused:        true, // driver 仍在首个事件前做权威焦点复核。
		},
	})
	e.rc.RecordActionOutcome(outcome)
	if act.Semantic.GetPostcondition() != nil {
		if assertions := e.nodeAssertions(id, n); len(assertions) > 0 {
			state := outcome.GetPostconditionState()
			if state == browsernode.ActionPostconditionState_ACTION_POSTCONDITION_STATE_ASSERTED ||
				state == browsernode.ActionPostconditionState_ACTION_POSTCONDITION_STATE_FAILED {
				e.rc.RecordAssertion(AssertionOutcome{Kind: assertions[0].Kind, Expr: assertions[0].Expr,
					Passed: state == browsernode.ActionPostconditionState_ACTION_POSTCONDITION_STATE_ASSERTED,
					OnFail: assertions[0].EffectiveOnFail()})
			}
		}
		if actionexec.Successful(outcome) {
			e.postconditionAsserted[id] = true
		}
	}
	return classifySemanticOutcome(outcome, execErr)
}

// bindTypeText 决定 type 文本走哪条边界（I-5）：整串 %vault:...% 占位走
// secret_ref 且不做变量绑定（机密引用不是变量）；其余绑定后仍含占位一律
// 拒绝——机密不得内嵌于明文文本，且错误信息不回显文本值，杜绝明文入日志。
func (e *engine) bindTypeText(id, raw string, act *Action) error {
	if vaultRefFull.MatchString(raw) {
		act.SecretRef = raw
		return nil
	}
	bound, err := e.bindString(id, raw)
	if err != nil {
		return err
	}
	if strings.Contains(bound, "%vault:") {
		return fmt.Errorf("interpreter: 节点 %q 的 args.text 内嵌 %%vault:...%% 占位，机密必须整串经 secret_ref 边界传递（I-5）", id)
	}
	act.Text = bound
	return nil
}

// execWait 轮询契约 Assert 至条件成立；越过失败边界返回 ErrWaitTimeout
// （进 3.5 的 on_fail 分流）。timeout_ms 只决定失败判定边界，不是回放节奏
// 参数（I-2）。
func (e *engine) execWait(ctx context.Context, id string, n skillpkg.Node) error {
	if n.Args == nil || n.Args.Condition == nil || *n.Args.Condition == "" {
		return fmt.Errorf("interpreter: 节点 %q（wait）缺少 args.condition", id)
	}
	cond, err := e.bindString(id, *n.Args.Condition)
	if err != nil {
		return err
	}
	timeout := defaultWaitTimeout
	if n.Args.TimeoutMS != nil && *n.Args.TimeoutMS > 0 {
		timeout = time.Duration(*n.Args.TimeoutMS) * time.Millisecond
	}

	deadline := e.ip.now().Add(timeout)
	for {
		ok, err := e.assertRemote(ctx, skillpkg.AssertCustom, cond)
		if err != nil {
			return err
		}
		if ok {
			return nil
		}
		if !e.ip.now().Before(deadline) {
			// 错误信息不含绑定后的条件表达：绑定值可能携带调用方输入，
			// 不该进错误链/日志。
			return fmt.Errorf("interpreter: 节点 %q 的条件在 %v 失败边界内未成立: %w", id, timeout, ErrWaitTimeout)
		}
		if err := e.ip.sleep(ctx, waitPollInterval); err != nil {
			return err
		}
	}
}
