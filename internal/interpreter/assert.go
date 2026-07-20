// assert.go 实现断言校验与 on_fail 分流（tasks 3.5，spec「断言校验与失败
// 分流」+「自愈挂载点接口」，主 agent 顺序整合）：
//   - 动作节点统一经 execAction：动作 → 断言 → 失败分流；
//   - fail 立即中止（结构化 NodeError）；skip 跳过该节点继续；heal 移交
//     SelfHealHook，未注册退化为 fail（design D3，守 I-6）；
//   - 定位器全 miss / wait 超时同样进入失败分流（spec：不得静默跳过）。
package interpreter

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	browsernode "github.com/WW-AI-Lab/Agent-RPA/api/proto"
	"github.com/WW-AI-Lab/Agent-RPA/pkg/skillpkg"
)

// execAction 执行动作节点全流程并返回后继节点。
func (e *engine) execAction(ctx context.Context, id string, n skillpkg.Node) (string, error) {
	idx := e.rc.BeginNode(id, n)

	if err := e.runActionOnce(ctx, id, n); err != nil {
		outcome, ferr := e.routeFailure(ctx, id, n, err)
		if ferr != nil {
			return "", ferr
		}
		e.rc.SetNodeStatusAt(idx, outcome)
		return n.Next, nil
	}
	e.rc.SetNodeStatusAt(idx, NodeStatusOK)
	return n.Next, nil
}

// runActionOnce 执行一次"动作 + 断言"。返回的可分流失败（assertionFailure /
// ErrLocatorsMiss / ErrWaitTimeout）交 routeFailure；其余错误为硬中止。
func (e *engine) runActionOnce(ctx context.Context, id string, n skillpkg.Node) error {
	if err := e.performAction(ctx, id, n); err != nil {
		return err
	}
	return e.checkAssertions(ctx, id, n)
}

// assertionFailure 标记一次断言不通过（区别于执行错误）。
type assertionFailure struct {
	assertion skillpkg.Assertion
}

func (f *assertionFailure) Error() string {
	return fmt.Sprintf("断言不通过: %s %q", f.assertion.Kind, f.assertion.Expr)
}

// nodeAssertions 返回节点生效断言：assert 节点用单断言字段；自愈修复的
// 替换判据优先。
func (e *engine) nodeAssertions(id string, n skillpkg.Node) []skillpkg.Assertion {
	if fix, ok := e.fixes[id]; ok && fix.Assertion != nil {
		return []skillpkg.Assertion{*fix.Assertion}
	}
	if n.Type == skillpkg.NodeAssert && n.Assertion != nil {
		return []skillpkg.Assertion{*n.Assertion}
	}
	return n.Assertions
}

// checkAssertions 顺序判定节点断言；首个不通过的断言即返回 assertionFailure
// （其 on_fail 决定分流）。
func (e *engine) checkAssertions(ctx context.Context, id string, n skillpkg.Node) error {
	assertions := e.nodeAssertions(id, n)
	if e.postconditionAsserted[id] && len(assertions) > 0 {
		// 首条断言已经由共享 executor 作为 postcondition 判定并达到 asserted；
		// 这里只继续判定技能节点可能声明的其余断言。
		assertions = assertions[1:]
	}
	for _, a := range assertions {
		passed, err := e.evalAssertion(ctx, id, a)
		e.rc.RecordAssertion(AssertionOutcome{
			Kind: a.Kind, Expr: a.Expr, Passed: passed && err == nil, OnFail: a.EffectiveOnFail(),
		})
		if err != nil {
			return fmt.Errorf("interpreter: 节点 %q 断言执行失败: %w", id, err)
		}
		if !passed {
			return &assertionFailure{assertion: a}
		}
	}
	return nil
}

// contractAssertionKinds 是 skill-package 契约的断言 kind 全集。契约外
// kind 报错而非透传驱动：Doc 路径由 skillpkg.Validate 拒绝，Package 直构
// 路径这里是最后防线（spec：解释器仅接受契约定义的断言 kind）。
var contractAssertionKinds = map[skillpkg.AssertionKind]bool{
	skillpkg.AssertURLMatches: true, skillpkg.AssertElementAppears: true,
	skillpkg.AssertElementVisible: true, skillpkg.AssertValueEquals: true,
	skillpkg.AssertTextContains: true, skillpkg.AssertNonempty: true,
	skillpkg.AssertCountGTE: true, skillpkg.AssertCustom: true,
}

// evalAssertion 判定单条断言。nonempty 在本地对抽取累积判定（确定性，
// 不依赖驱动）；其余 kind 经契约 Assert 委托驱动，线格式为自描述 JSON
// {"kind":...,"expr":...}（契约 Assertion 是骨架，细化留给驱动侧下游）。
// 表达式先绑定变量；%vault:...% 占位保持原样过边界（I-5，驱动侧解引用）。
func (e *engine) evalAssertion(ctx context.Context, nodeID string, a skillpkg.Assertion) (bool, error) {
	if !contractAssertionKinds[a.Kind] {
		return false, fmt.Errorf("interpreter: 节点 %q 的断言 kind %q 不在 skill-package 契约内，拒绝执行", nodeID, a.Kind)
	}
	expr, err := e.bindString(nodeID, a.Expr)
	if err != nil {
		return false, err
	}

	if a.Kind == skillpkg.AssertNonempty {
		return e.nonemptyLocal(nodeID, expr), nil
	}
	return e.assertRemote(ctx, a.Kind, expr)
}

// assertRemote 经契约 Assert 委托驱动判定（断言判定与 wait 轮询共用）。
func (e *engine) assertRemote(ctx context.Context, kind skillpkg.AssertionKind, expr string) (bool, error) {
	resp, err := e.client.Assert(ctx, &browsernode.AssertRequest{
		Session:   e.session,
		Page:      e.page,
		Assertion: &browsernode.Assertion{Expression: assertPayload(kind, expr)},
	})
	if err != nil {
		return false, err
	}
	return resp.GetOk(), nil
}

// assertPayload 组装契约 Assert 的自描述线格式 {"expr":...,"kind":...}。
func assertPayload(kind skillpkg.AssertionKind, expr string) string {
	b, _ := json.Marshal(map[string]string{"kind": string(kind), "expr": expr})
	return string(b)
}

// nonemptyLocal 判定字段非空：优先看该节点步输出，再看迭代收集缓冲，
// 最后看顶层产出累积。
func (e *engine) nonemptyLocal(nodeID, field string) bool {
	if v, ok := e.rc.StepOutput(nodeID, field); ok {
		return nonemptyValue(v)
	}
	if e.collect != nil {
		if v, ok := e.collect.buf[field]; ok {
			return nonemptyValue(v)
		}
	}
	if v, ok := e.rc.Output(field); ok {
		return nonemptyValue(v)
	}
	return false
}

func nonemptyValue(v any) bool {
	switch t := v.(type) {
	case nil:
		return false
	case string:
		return t != ""
	case []any:
		return len(t) > 0
	case map[string]any:
		return len(t) > 0
	default:
		return true
	}
}

// routeFailure 按失败来源与 on_fail 策略分流。返回值语义：
// (outcome, nil) 表示已消化（skip/heal 成功）；(_, err) 表示中止回放。
func (e *engine) routeFailure(ctx context.Context, id string, n skillpkg.Node, cause error) (NodeStatus, error) {
	var af *assertionFailure
	var semantic *SemanticActionFailure
	var failed *skillpkg.Assertion
	policy := skillpkg.OnFailFail

	switch {
	case errors.As(cause, &af):
		a := af.assertion
		failed = &a
		policy = a.EffectiveOnFail()
	case errors.Is(cause, ErrLocatorsMiss), errors.Is(cause, ErrWaitTimeout):
		// 定位全 miss / wait 超时没有"哪条断言失败"，取节点首断言的策略
		// （结晶器为交互节点显式写 on_fail=heal，语义即"定位类失败走自愈"）。
		if as := e.nodeAssertions(id, n); len(as) > 0 {
			policy = as[0].EffectiveOnFail()
		}
	case errors.As(cause, &semantic):
		if semantic.Class == ActionFailureUnknownSideEffect {
			// 响应丢失/导航超时后的副作用未知，任何自动 heal/retry 都可能
			// 重复下单、提交或点击，必须停止并把 outcome 原样上抛。
			return NodeStatusFailed, e.nodeError(id, n, nil, cause, "动作副作用未知，停止回放且禁止自动重试")
		}
		if as := e.nodeAssertions(id, n); len(as) > 0 {
			policy = as[0].EffectiveOnFail()
			if semantic.Class == ActionFailurePostcondition {
				a := as[0]
				failed = &a
			}
		}
	default:
		// 绑定错误/传输错误等硬失败：不分流，直接结构化中止。
		return NodeStatusFailed, e.nodeError(id, n, nil, cause, "执行失败")
	}

	switch policy {
	case skillpkg.OnFailSkip:
		return NodeStatusSkipped, nil
	case skillpkg.OnFailHeal:
		return e.tryHeal(ctx, id, n, failed, cause)
	default:
		return NodeStatusFailed, e.nodeError(id, n, failed, cause, "断言失败（on_fail=fail）")
	}
}

// tryHeal 移交自愈挂载点并按修复结果重试一次。未注册 healer 时退化为 fail
// （design D3：诚实失败，不静默吞错）。
func (e *engine) tryHeal(ctx context.Context, id string, n skillpkg.Node, failed *skillpkg.Assertion, cause error) (NodeStatus, error) {
	if e.ip.heal == nil {
		return NodeStatusFailed, e.nodeError(id, n, failed, cause, "断言失败（on_fail=heal 但未注册 SelfHealHook，退化为 fail）")
	}

	fix, err := e.ip.heal.Heal(ctx, HealRequest{
		NodeID:          id,
		NodeType:        n.Type,
		Intent:          n.Intent,
		Locators:        e.nodeLocators(id, n),
		FailedAssertion: failed,
		Snapshot:        e.snapshotBestEffort(ctx),
	})
	if fix != nil {
		// 自愈的 token 消耗（外部 Agent 侧计量）计入 RunContext：触发自愈的
		// 回放不再是 0 Token，零断言可暴露之（I-4）。
		e.rc.AddTokens(fix.TokenCost)
	}
	if err != nil {
		return NodeStatusFailed, e.nodeError(id, n, failed, err, "自愈失败")
	}
	if fix == nil {
		return NodeStatusFailed, e.nodeError(id, n, failed, cause, "自愈未返回修复结果")
	}
	var semantic *SemanticActionFailure
	if errors.As(cause, &semantic) && semantic.Outcome != nil &&
		semantic.Outcome.GetSideEffectState() != browsernode.SideEffectState_SIDE_EFFECT_STATE_NONE {
		// hook 已收到结构化失败上下文，可据此升级；但输入已经产生，解释器
		// 不得用新 action_id 自动重复非幂等动作。
		return NodeStatusFailed, e.nodeError(id, n, failed, cause, "动作已有副作用，已移交 self-heal 但禁止自动重试")
	}
	e.fixes[id] = fix

	// 按修复结果重试一次；重试内的再失败不再进入分流（防自愈循环）。
	if err := e.runActionOnce(ctx, id, n); err != nil {
		return NodeStatusFailed, e.nodeError(id, n, failed, err, "自愈修复后重试仍失败")
	}
	return NodeStatusHealed, nil
}

// snapshotBestEffort 采集失败时刻多模态上下文；采集失败不阻塞自愈移交。
func (e *engine) snapshotBestEffort(ctx context.Context) *browsernode.MultimodalSnapshot {
	if e.client == nil {
		return nil
	}
	resp, err := e.client.Snapshot(ctx, &browsernode.SnapshotRequest{Session: e.session, Page: e.page})
	if err != nil {
		return nil
	}
	return resp.GetSnapshot()
}

// nodeError 组装节点级结构化错误（含尝试过的定位器，供失败报告消费）。
func (e *engine) nodeError(id string, n skillpkg.Node, failed *skillpkg.Assertion, cause error, reason string) error {
	var attempts []LocatorAttempt
	if cur := e.rc.CurrentNode(); cur != nil && cur.NodeID == id {
		attempts = cur.LocatorAttempts
	}
	return &NodeError{
		NodeID:          id,
		Type:            n.Type,
		Intent:          e.rc.Redact(n.Intent),
		FailedAssertion: failed,
		LocatorAttempts: attempts,
		Reason:          reason,
		Err:             cause,
	}
}
