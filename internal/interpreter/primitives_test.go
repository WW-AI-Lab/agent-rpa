// primitives_test.go 覆盖切片 B 顺序原语 scenario（tasks 3.1，spec
// 「action_graph 遍历与节点原语执行」）：技能包直构经 Interpreter.Run 整图
// 执行，fake 注入契约行为，不依赖任何驱动库（I-1）。
package interpreter

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	browsernode "github.com/WW-AI-Lab/Agent-RPA/api/proto"
	"github.com/WW-AI-Lab/Agent-RPA/pkg/skillpkg"
)

// ---- 切片 B 共享测试构造器（sliceB 前缀避免与并行切片测试撞名）----

func bStrPtr(s string) *string { return &s }
func bIntPtr(i int) *int       { return &i }

// sliceBPkg 直构技能包（RunRequest.Package 路径，绕过 skillpkg 文档校验，
// 便于构造契约外节点等否定用例）。
func sliceBPkg(entry string, nodes map[string]skillpkg.Node, inputs map[string]skillpkg.InputSpec) *skillpkg.SkillPackage {
	return &skillpkg.SkillPackage{
		IO:          skillpkg.IO{Inputs: inputs},
		ActionGraph: skillpkg.ActionGraph{Entry: entry, Nodes: nodes},
	}
}

func runSliceB(t *testing.T, ip *Interpreter, fc *fakeClient, pkg *skillpkg.SkillPackage, inputs map[string]any) (*RunResult, error) {
	t.Helper()
	return ip.Run(context.Background(), RunRequest{
		Package: pkg,
		Inputs:  inputs,
		Client:  fc,
		Session: testSession(),
		Page:    testPage(),
	})
}

// sliceBClock 返回假时钟：sleep 立即推进 now，wait 轮询无真实等待。
func sliceBClock() (func() time.Time, func(context.Context, time.Duration) error) {
	cur := time.Unix(0, 0)
	now := func() time.Time { return cur }
	sleep := func(_ context.Context, d time.Duration) error {
		cur = cur.Add(d)
		return nil
	}
	return now, sleep
}

// ---- spec scenario「从 entry 顺序遍历到终止」----

func TestRunTraversesFromEntryInOrder(t *testing.T) {
	fc := newFakeClient()
	ip := NewInterpreter(nil)
	pkg := sliceBPkg("n1", map[string]skillpkg.Node{
		"n1": {
			Type: skillpkg.NodeNavigate, Intent: "打开搜索页", Next: "n2",
			Args: &skillpkg.NodeArgs{URL: "https://example.com/${inputs.path}", WaitPolicy: "networkidle"},
			Assertions: []skillpkg.Assertion{
				{Kind: skillpkg.AssertURLMatches, Expr: "example.com", OnFail: skillpkg.OnFailFail},
			},
		},
		"n2": {
			Type: skillpkg.NodeClick, Intent: "点提交", Next: skillpkg.NextDone,
			TargetLocators: []skillpkg.Locator{{Kind: skillpkg.LocatorAX, Value: "role=button name=提交", Rank: 0.9}},
			Assertions: []skillpkg.Assertion{
				{Kind: skillpkg.AssertElementAppears, Expr: "#ok", OnFail: skillpkg.OnFailFail},
			},
		},
	}, map[string]skillpkg.InputSpec{"path": {Type: "string", Required: true}})

	res, err := runSliceB(t, ip, fc, pkg, map[string]any{"path": "search"})
	if err != nil {
		t.Fatalf("Run 应成功，实际错误: %v", err)
	}

	// 精确契约调用序：n1 动作+断言 → n2 定位+动作+断言。
	want := []string{"Navigate", "Assert", "Snapshot", "Resolve", "HumanClick", "Assert"}
	if got := fc.callNames(); !slices.Equal(got, want) {
		t.Fatalf("契约调用序 = %v, want %v", got, want)
	}

	nav := fc.navigateReqs[0]
	if nav.GetUrl() != "https://example.com/search" {
		t.Errorf("navigate URL 绑定 = %q, want %q", nav.GetUrl(), "https://example.com/search")
	}
	if nav.GetWaitPolicy().GetUntil() != browsernode.WaitPolicy_UNTIL_NETWORKIDLE {
		t.Errorf("wait_policy 映射 = %v, want UNTIL_NETWORKIDLE", nav.GetWaitPolicy().GetUntil())
	}

	if len(res.Journal) != 2 {
		t.Fatalf("journal 长度 = %d, want 2", len(res.Journal))
	}
	for _, rec := range res.Journal {
		if rec.Status != NodeStatusOK {
			t.Errorf("节点 %s 状态 = %s, want ok", rec.NodeID, rec.Status)
		}
	}
}

// navigate 的绑定后 URL 记入步输出，供 ${steps.<id>.out.url} 步间引用。
func TestNavigateRecordsURLStepOutput(t *testing.T) {
	fc := newFakeClient()
	ip := NewInterpreter(nil)
	pkg := sliceBPkg("n1", map[string]skillpkg.Node{
		"n1": {Type: skillpkg.NodeNavigate, Next: "n2",
			Args: &skillpkg.NodeArgs{URL: "https://a.example"}},
		"n2": {Type: skillpkg.NodeNavigate, Next: skillpkg.NextDone,
			Args: &skillpkg.NodeArgs{URL: "${steps.n1.out.url}/next"}},
	}, nil)

	if _, err := runSliceB(t, ip, fc, pkg, nil); err != nil {
		t.Fatalf("Run 应成功，实际错误: %v", err)
	}
	if got := fc.navigateReqs[1].GetUrl(); got != "https://a.example/next" {
		t.Fatalf("步间引用绑定 = %q, want %q", got, "https://a.example/next")
	}
}

// ---- spec scenario「交互原语经行为合成执行」----

func TestInteractGoesThroughBehaviorSynthesizer(t *testing.T) {
	fc := newFakeClient()
	ip := NewInterpreter(nil)
	locs := []skillpkg.Locator{{Kind: skillpkg.LocatorAX, Value: "role=textbox", Rank: 0.9}}
	pkg := sliceBPkg("c1", map[string]skillpkg.Node{
		"c1": {Type: skillpkg.NodeClick, Next: "t1", TargetLocators: locs},
		"t1": {Type: skillpkg.NodeTypeText, Next: skillpkg.NextDone, TargetLocators: locs,
			Args: &skillpkg.NodeArgs{Text: bStrPtr("hello ${inputs.q}")}},
	}, map[string]skillpkg.InputSpec{"q": {Type: "string", Required: true}})

	if _, err := runSliceB(t, ip, fc, pkg, map[string]any{"q": "world"}); err != nil {
		t.Fatalf("Run 应成功，实际错误: %v", err)
	}

	if len(fc.clickReqs) != 1 || len(fc.typeReqs) != 1 {
		t.Fatalf("click/type 请求数 = %d/%d, want 1/1", len(fc.clickReqs), len(fc.typeReqs))
	}
	// Behavior 非 nil：占位合成器每次采样注入，动作未走瞬时机器路径。
	if fc.clickReqs[0].GetBehavior() == nil {
		t.Error("HumanClick 请求缺少行为合成采样（Behavior 为 nil）")
	}
	if fc.typeReqs[0].GetBehavior() == nil {
		t.Error("HumanType 请求缺少行为合成采样（Behavior 为 nil）")
	}
	// 明文经 ${inputs.*} 绑定后进 oneof 的 text 分支。
	if got := fc.typeReqs[0].GetText(); got != "hello world" {
		t.Errorf("type 文本绑定 = %q, want %q", got, "hello world")
	}
	if fc.typeReqs[0].GetSecretRef() != "" {
		t.Error("明文 type 不应走 secret_ref 分支")
	}
}

// I-5：type 文本整串 %vault:...% 占位走契约 oneof 的 secret_ref 分支，
// 明文不过传输边界，也不做变量绑定。
func TestTypeFullVaultRefUsesSecretRefBranch(t *testing.T) {
	fc := newFakeClient()
	ip := NewInterpreter(nil)
	pkg := sliceBPkg("t1", map[string]skillpkg.Node{
		"t1": {Type: skillpkg.NodeTypeText, Next: skillpkg.NextDone,
			TargetLocators: []skillpkg.Locator{{Kind: skillpkg.LocatorAX, Value: "role=textbox", Rank: 0.9}},
			Args:           &skillpkg.NodeArgs{Text: bStrPtr("%vault:ecom-x.login%")}},
	}, nil)

	if _, err := runSliceB(t, ip, fc, pkg, nil); err != nil {
		t.Fatalf("Run 应成功，实际错误: %v", err)
	}
	if got := fc.typeReqs[0].GetSecretRef(); got != "%vault:ecom-x.login%" {
		t.Fatalf("secret_ref = %q, want %q", got, "%vault:ecom-x.login%")
	}
	if fc.typeReqs[0].GetText() != "" {
		t.Fatal("机密 type 不得携带明文 text 分支")
	}
}

// I-5：明文文本内嵌 %vault: 占位一律拒绝（硬失败中止），且错误不回显文本值。
func TestTypeRejectsEmbeddedVaultPlaceholder(t *testing.T) {
	fc := newFakeClient()
	ip := NewInterpreter(nil)
	pkg := sliceBPkg("t1", map[string]skillpkg.Node{
		"t1": {Type: skillpkg.NodeTypeText, Next: skillpkg.NextDone,
			TargetLocators: []skillpkg.Locator{{Kind: skillpkg.LocatorAX, Value: "role=textbox", Rank: 0.9}},
			Args:           &skillpkg.NodeArgs{Text: bStrPtr("pwd=%vault:ecom-x.login%;suffix")}},
	}, nil)

	_, err := runSliceB(t, ip, fc, pkg, nil)
	if err == nil {
		t.Fatal("明文 text 内嵌机密占位应被拒绝")
	}
	if strings.Contains(err.Error(), "pwd=") {
		t.Errorf("错误信息回显了文本值: %v", err)
	}
	if len(fc.typeReqs) != 0 {
		t.Errorf("被拒绝的 type 不应到达传输层，实际发出 %d 次 HumanType", len(fc.typeReqs))
	}
}

// ---- spec scenario「遇到未知节点类型报错」----

func TestUnknownNodeTypeAbortsRun(t *testing.T) {
	fc := newFakeClient()
	ip := NewInterpreter(nil)
	pkg := sliceBPkg("x1", map[string]skillpkg.Node{
		"x1": {Type: skillpkg.NodeType("teleport"), Next: "n2"},
		"n2": {Type: skillpkg.NodeNavigate, Next: skillpkg.NextDone,
			Args: &skillpkg.NodeArgs{URL: "https://example.com"}},
	}, nil)

	_, err := runSliceB(t, ip, fc, pkg, nil)
	if err == nil {
		t.Fatal("契约外节点类型应报错中止")
	}
	if !strings.Contains(err.Error(), "x1") || !strings.Contains(err.Error(), "teleport") {
		t.Errorf("错误应指明节点 id 与类型，实际: %v", err)
	}
	if calls := fc.callNames(); len(calls) != 0 {
		t.Errorf("中止后不得执行任何浏览器动作，实际调用: %v", calls)
	}
}

// ---- wait：轮询至条件成立 / 越界进 on_fail 分流 ----

func TestWaitPollsUntilConditionHolds(t *testing.T) {
	now, sleep := sliceBClock()
	ip := NewInterpreter(nil, WithClock(now, sleep))
	fc := newFakeClient()
	asserts := 0
	fc.assertFunc = func(*browsernode.AssertRequest) (*browsernode.AssertResponse, error) {
		asserts++
		return &browsernode.AssertResponse{Ok: asserts >= 2}, nil
	}
	pkg := sliceBPkg("w1", map[string]skillpkg.Node{
		"w1": {Type: skillpkg.NodeWait, Next: skillpkg.NextDone,
			Args: &skillpkg.NodeArgs{Condition: bStrPtr("#list li")},
			Assertions: []skillpkg.Assertion{
				{Kind: skillpkg.AssertCustom, Expr: "#list li", OnFail: skillpkg.OnFailFail},
			}},
	}, nil)

	res, err := runSliceB(t, ip, fc, pkg, nil)
	if err != nil {
		t.Fatalf("先 false 后 true 的 wait 应通过，实际错误: %v", err)
	}
	// 轮询两次（false→true）+ 节点断言一次。
	if asserts != 3 {
		t.Errorf("Assert 调用数 = %d, want 3（轮询 2 + 断言 1）", asserts)
	}
	if res.Journal[0].Status != NodeStatusOK {
		t.Errorf("节点状态 = %s, want ok", res.Journal[0].Status)
	}
}

func TestWaitTimeoutRoutesToOnFail(t *testing.T) {
	now, sleep := sliceBClock()
	ip := NewInterpreter(nil, WithClock(now, sleep))
	fc := newFakeClient()
	fc.assertFunc = func(*browsernode.AssertRequest) (*browsernode.AssertResponse, error) {
		return &browsernode.AssertResponse{Ok: false}, nil
	}
	pkg := sliceBPkg("w1", map[string]skillpkg.Node{
		"w1": {Type: skillpkg.NodeWait, Next: skillpkg.NextDone,
			Args: &skillpkg.NodeArgs{Condition: bStrPtr("#list li"), TimeoutMS: bIntPtr(300)},
			Assertions: []skillpkg.Assertion{
				{Kind: skillpkg.AssertCustom, Expr: "#list li", OnFail: skillpkg.OnFailFail},
			}},
	}, nil)

	res, err := runSliceB(t, ip, fc, pkg, nil)
	if !errors.Is(err, ErrWaitTimeout) {
		t.Fatalf("越过失败边界应返回 ErrWaitTimeout，实际: %v", err)
	}
	var ne *NodeError
	if !errors.As(err, &ne) {
		t.Fatalf("on_fail=fail 分流应返回 *NodeError，实际: %T", err)
	}
	if ne.NodeID != "w1" {
		t.Errorf("NodeError.NodeID = %q, want w1", ne.NodeID)
	}
	if res == nil || res.Journal[0].Status != NodeStatusFailed {
		t.Error("超时节点应以 failed 入档且结果携带 journal")
	}
}
