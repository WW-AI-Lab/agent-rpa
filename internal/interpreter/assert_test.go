// assert_test.go 覆盖 tasks 3.5 的断言校验与 on_fail 分流 scenario（spec
// 「断言校验与失败分流」+「自愈挂载点接口」）：通过继续 / fail 中止 /
// skip 跳过 / heal 移交 hook 并重试 / heal 未注册退化 fail。
package interpreter

import (
	"context"
	"errors"
	"strings"
	"testing"

	browsernode "github.com/WW-AI-Lab/Agent-RPA/api/proto"
	"github.com/WW-AI-Lab/Agent-RPA/pkg/skillpkg"
)

// assertClient 构造"按断言 expr 返回预置判定"的 fake：未预置的 expr 视为通过。
func assertClient(fails map[string]bool) *fakeClient {
	fc := newFakeClient()
	fc.assertFunc = func(req *browsernode.AssertRequest) (*browsernode.AssertResponse, error) {
		expr := req.GetAssertion().GetExpression()
		for key, fail := range fails {
			if fail && strings.Contains(expr, key) {
				return &browsernode.AssertResponse{Ok: false}, nil
			}
		}
		return &browsernode.AssertResponse{Ok: true}, nil
	}
	return fc
}

// twoNavPkg 构造 n1(navigate, 携带指定断言) → n2(navigate) → done 的最小图，
// 用 n2 是否执行观察分流结局。
func twoNavPkg(assertions []skillpkg.Assertion) *skillpkg.SkillPackage {
	return &skillpkg.SkillPackage{
		ActionGraph: skillpkg.ActionGraph{
			Entry: "n1",
			Nodes: map[string]skillpkg.Node{
				"n1": {Type: skillpkg.NodeNavigate, Intent: "打开页面", Next: "n2",
					Args: &skillpkg.NodeArgs{URL: "https://a.example"}, Assertions: assertions},
				"n2": {Type: skillpkg.NodeNavigate, Intent: "打开下一页", Next: skillpkg.NextDone,
					Args: &skillpkg.NodeArgs{URL: "https://b.example"}},
			},
		},
	}
}

func runAssertPkg(t *testing.T, ip *Interpreter, fc *fakeClient, pkg *skillpkg.SkillPackage) (*RunResult, error) {
	t.Helper()
	return ip.Run(context.Background(), RunRequest{
		Package: pkg, Client: fc, Session: testSession(), Page: testPage(),
	})
}

// spec scenario「断言通过继续遍历」：多断言全过 → 继续 next。
func TestAssertionsPassContinuesTraversal(t *testing.T) {
	fc := assertClient(nil)
	res, err := runAssertPkg(t, NewInterpreter(nil), fc, twoNavPkg([]skillpkg.Assertion{
		{Kind: skillpkg.AssertURLMatches, Expr: "a.example", OnFail: skillpkg.OnFailFail},
		{Kind: skillpkg.AssertElementAppears, Expr: "#main", OnFail: skillpkg.OnFailFail},
	}))
	if err != nil {
		t.Fatalf("断言全过应继续遍历: %v", err)
	}
	if len(fc.navigateReqs) != 2 {
		t.Fatalf("n2 应被执行, navigate 次数 = %d", len(fc.navigateReqs))
	}
	if len(res.Journal[0].Assertions) != 2 {
		t.Fatalf("journal 应记录两条断言判定: %+v", res.Journal[0].Assertions)
	}
}

// spec scenario「on_fail=fail 中止回放」：结构化错误含失败节点与断言。
func TestOnFailFailAbortsWithStructuredError(t *testing.T) {
	fc := assertClient(map[string]bool{"#main": true})
	res, err := runAssertPkg(t, NewInterpreter(nil), fc, twoNavPkg([]skillpkg.Assertion{
		{Kind: skillpkg.AssertElementAppears, Expr: "#main", OnFail: skillpkg.OnFailFail},
	}))
	var ne *NodeError
	if !errors.As(err, &ne) {
		t.Fatalf("on_fail=fail 应返回 *NodeError, got %v", err)
	}
	if ne.NodeID != "n1" || ne.FailedAssertion == nil || ne.FailedAssertion.Kind != skillpkg.AssertElementAppears {
		t.Fatalf("结构化错误缺失败节点/断言: %+v", ne)
	}
	if len(fc.navigateReqs) != 1 {
		t.Fatalf("中止后 n2 不得执行, navigate 次数 = %d", len(fc.navigateReqs))
	}
	if res == nil || res.Journal[0].Status != NodeStatusFailed {
		t.Error("失败节点应以 failed 入档且结果携带 journal")
	}
}

// spec scenario「on_fail=skip 跳过继续」。
func TestOnFailSkipContinuesTraversal(t *testing.T) {
	fc := assertClient(map[string]bool{"#main": true})
	res, err := runAssertPkg(t, NewInterpreter(nil), fc, twoNavPkg([]skillpkg.Assertion{
		{Kind: skillpkg.AssertElementAppears, Expr: "#main", OnFail: skillpkg.OnFailSkip},
	}))
	if err != nil {
		t.Fatalf("on_fail=skip 应继续遍历: %v", err)
	}
	if len(fc.navigateReqs) != 2 {
		t.Fatalf("skip 后 n2 应执行, navigate 次数 = %d", len(fc.navigateReqs))
	}
	if res.Journal[0].Status != NodeStatusSkipped {
		t.Errorf("跳过节点状态 = %s, want skipped", res.Journal[0].Status)
	}
}

// spec scenario「未注册 healer 时退化为 fail」（design D3，守 I-6）。
func TestHealWithoutHookDegradesToFail(t *testing.T) {
	fc := assertClient(map[string]bool{"#main": true})
	_, err := runAssertPkg(t, NewInterpreter(nil), fc, twoNavPkg([]skillpkg.Assertion{
		{Kind: skillpkg.AssertElementAppears, Expr: "#main", OnFail: skillpkg.OnFailHeal},
	}))
	var ne *NodeError
	if !errors.As(err, &ne) {
		t.Fatalf("未注册 healer 时 heal 应退化为 fail, got %v", err)
	}
	if !strings.Contains(ne.Reason, "未注册") {
		t.Errorf("错误应说明退化原因: %q", ne.Reason)
	}
	if len(fc.navigateReqs) != 1 {
		t.Fatalf("退化 fail 后 n2 不得执行, navigate 次数 = %d", len(fc.navigateReqs))
	}
}

// recordingHook 记录收到的失败上下文并返回预置修复。
type recordingHook struct {
	reqs []HealRequest
	fix  *HealFix
	err  error
}

func (h *recordingHook) Heal(_ context.Context, req HealRequest) (*HealFix, error) {
	h.reqs = append(h.reqs, req)
	return h.fix, h.err
}

// spec scenario「已注册 healer 时移交失败上下文」：hook 收到失败步意图/
// 定位器束/多模态上下文，修复定位器后重试成功，节点结局 healed。
func TestHealHookReceivesContextAndRetries(t *testing.T) {
	fc := newFakeClient()
	// 原定位器 miss，自愈修复后的定位器命中。
	fc.resolveFunc = resolveByValue(map[string]int64{"#fixed": 42})

	hook := &recordingHook{fix: &HealFix{
		Locators:  []skillpkg.Locator{{Kind: skillpkg.LocatorCSS, Value: "#fixed", Rank: 1}},
		TokenCost: 17,
	}}
	ip := NewInterpreter(nil, WithSelfHealHook(hook))

	pkg := &skillpkg.SkillPackage{ActionGraph: skillpkg.ActionGraph{
		Entry: "c1",
		Nodes: map[string]skillpkg.Node{
			"c1": {Type: skillpkg.NodeClick, Intent: "点提交", Next: skillpkg.NextDone,
				TargetLocators: []skillpkg.Locator{{Kind: skillpkg.LocatorAX, Value: "role=button", Rank: 0.9}},
				Assertions: []skillpkg.Assertion{
					{Kind: skillpkg.AssertElementAppears, Expr: "#ok", OnFail: skillpkg.OnFailHeal},
				}},
		},
	}}

	res, err := runAssertPkg(t, ip, fc, pkg)
	if err != nil {
		t.Fatalf("自愈修复后重试应成功: %v", err)
	}
	if len(hook.reqs) != 1 {
		t.Fatalf("hook 应被移交一次, got %d", len(hook.reqs))
	}
	hr := hook.reqs[0]
	if hr.NodeID != "c1" || hr.Intent != "点提交" || len(hr.Locators) != 1 {
		t.Fatalf("失败上下文不完整: %+v", hr)
	}
	if hr.Snapshot == nil {
		t.Error("失败上下文应携带多模态快照")
	}
	if res.Journal[0].Status != NodeStatusHealed {
		t.Errorf("节点结局 = %s, want healed", res.Journal[0].Status)
	}
	// 重试用修复定位器命中，动作真正落到契约原语。
	if len(fc.clickReqs) != 1 {
		t.Fatalf("修复重试后应发出 1 次 HumanClick, got %d", len(fc.clickReqs))
	}
	// 自愈 token 消耗计入 RunContext（I-4：非 0 Token 回放可被零断言暴露）。
	if res.TokenCost != 17 {
		t.Errorf("TokenCost = %d, want 17（自愈消耗）", res.TokenCost)
	}
	if err := res.AssertZeroTokens(); err == nil {
		t.Error("触发自愈的回放零断言应失败以暴露 token 消耗")
	}
}

// 自愈修复后重试仍失败：不再二次分流（防自愈循环），以失败中止。
func TestHealRetryFailureAborts(t *testing.T) {
	fc := assertClient(map[string]bool{"#ok": true})
	hook := &recordingHook{fix: &HealFix{
		Assertion: &skillpkg.Assertion{Kind: skillpkg.AssertElementAppears, Expr: "#ok", OnFail: skillpkg.OnFailHeal},
	}}
	ip := NewInterpreter(nil, WithSelfHealHook(hook))

	_, err := runAssertPkg(t, ip, fc, twoNavPkg([]skillpkg.Assertion{
		{Kind: skillpkg.AssertElementAppears, Expr: "#ok", OnFail: skillpkg.OnFailHeal},
	}))
	var ne *NodeError
	if !errors.As(err, &ne) {
		t.Fatalf("重试仍失败应结构化中止, got %v", err)
	}
	if len(hook.reqs) != 1 {
		t.Fatalf("hook 只应被移交一次（不循环自愈）, got %d", len(hook.reqs))
	}
	if !strings.Contains(ne.Reason, "重试仍失败") {
		t.Errorf("错误应说明重试失败: %q", ne.Reason)
	}
}

// 契约防线：Package 直构路径的契约外断言 kind 报错而非透传驱动（tasks 6.5）。
func TestUnknownAssertionKindRejected(t *testing.T) {
	fc := newFakeClient()
	_, err := runAssertPkg(t, NewInterpreter(nil), fc, twoNavPkg([]skillpkg.Assertion{
		{Kind: skillpkg.AssertionKind("looks_good"), Expr: "x", OnFail: skillpkg.OnFailFail},
	}))
	if err == nil || !strings.Contains(err.Error(), "looks_good") {
		t.Fatalf("契约外断言 kind 应报错并指明 kind, got %v", err)
	}
	if len(fc.assertReqs) != 0 {
		t.Errorf("契约外 kind 不得下发驱动, Assert 调用 %d 次", len(fc.assertReqs))
	}
}
