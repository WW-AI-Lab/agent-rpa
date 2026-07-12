// controlflow_test.go 覆盖 spec「控制流 loop 与 branch」的 scenario 与 http
// 节点（tasks 3.4，切片 C）：loop 遍历收集/limit 截断、branch then/else 分流、
// http 经契约 Fetch 且步输出可被后续引用、控制流确定性（两次 Run 产出逐字段
// 相等）。全部经 Interpreter.Run 整图执行 + fake 注入。
package interpreter

import (
	"fmt"
	"reflect"
	"strings"
	"testing"

	browsernode "github.com/WW-AI-Lab/Agent-RPA/api/proto"
	"github.com/WW-AI-Lab/Agent-RPA/pkg/skillpkg"
)

// loopPkg 构造 loop→extract(collect) 测试图；limit 形态（常量/引用）与
// 输入声明由调用方定制。
func loopPkg(limit any, inputs map[string]skillpkg.InputSpec) *skillpkg.SkillPackage {
	return &skillpkg.SkillPackage{
		IO: skillpkg.IO{Inputs: inputs},
		ActionGraph: skillpkg.ActionGraph{
			Entry: "n1",
			Nodes: map[string]skillpkg.Node{
				"n1": {Type: skillpkg.NodeLoop, Intent: "遍历结果卡片",
					Over:      &skillpkg.IterSource{Kind: skillpkg.LocatorAX, Value: "role=listitem in role=list[结果]", Limit: limit},
					As:        "card",
					BodyEntry: "n2", CollectInto: "output.items", Next: skillpkg.NextDone},
				// 带 nonempty 断言：覆盖循环体内断言消费抽取累积的路径
				// （extract_test 侧覆盖不带断言的形态）。
				"n2": {Type: skillpkg.NodeExtract, Intent: "抽取卡片标题", Scope: "${card}",
					Schema: map[string]skillpkg.ExtractField{
						"title": {Locator: skillpkg.LocatorRef{Kind: skillpkg.LocatorAX, Value: "role=heading"}, Type: "string"},
					},
					Assertions: []skillpkg.Assertion{{Kind: skillpkg.AssertNonempty, Expr: "title", OnFail: skillpkg.OnFailFail}},
					Next:       skillpkg.NextLoopBack},
			},
		},
	}
}

// Scenario:「loop 遍历列表并收集输出」——8 项、limit=${inputs.topN}=10，
// 全部迭代且 collect_into 顺序与 AX 序一致。
func TestLoopIteratesAndCollects(t *testing.T) {
	fake := newFakeClient()
	fake.snapshotFunc = axListSnapshot(8)
	fake.extractFunc = titleByScope(t)

	pkg := loopPkg("${inputs.topN}", map[string]skillpkg.InputSpec{
		"topN": {Type: "integer", Required: true},
	})
	res := runPkg(t, fake, pkg, map[string]any{"topN": 10})

	if len(fake.extractReqs) != 8 {
		t.Errorf("8 项 limit 10 应全迭代（8 次 Extract），实际 %d", len(fake.extractReqs))
	}
	items, ok := res.Outputs["items"].([]any)
	if !ok || len(items) != 8 {
		t.Fatalf("items 应收集 8 项，实际 %#v", res.Outputs["items"])
	}
	for i := range items {
		m, _ := items[i].(map[string]any)
		want := fmt.Sprintf("item-ref=%d", i+1)
		if m["title"] != want {
			t.Errorf("items[%d].title 应为 %q（AX 序），实际 %#v", i, want, m["title"])
		}
	}
}

// Scenario:「loop 受 limit 截断」——50 项 limit 10，恰 10 轮。
func TestLoopLimitTruncates(t *testing.T) {
	fake := newFakeClient()
	fake.snapshotFunc = axListSnapshot(50)
	fake.extractFunc = titleByScope(t)

	res := runPkg(t, fake, loopPkg(10, nil), nil)

	if len(fake.extractReqs) != 10 {
		t.Errorf("50 项 limit 10 应恰 10 轮，实际 %d 次 Extract", len(fake.extractReqs))
	}
	if items, ok := res.Outputs["items"].([]any); !ok || len(items) != 10 {
		t.Errorf("items 应收集前 10 项，实际 %#v", res.Outputs["items"])
	}
}

// branchPkg 构造 branch→then/else 测试图；then/else 分支各挂一个 extract
// 观察点（切片 B 未完成前 click 等原语不可用，extract 经 fake 记录调用）。
func branchPkg() *skillpkg.SkillPackage {
	return &skillpkg.SkillPackage{
		IO: skillpkg.IO{Inputs: map[string]skillpkg.InputSpec{
			"flag": {Type: "string", Required: true},
		}},
		ActionGraph: skillpkg.ActionGraph{
			Entry: "n1",
			Nodes: map[string]skillpkg.Node{
				"n1": {Type: skillpkg.NodeBranch, Intent: "按标记分流",
					Cond: "${inputs.flag} == yes", Then: "n_then", Else: "n_else"},
				"n_then": {Type: skillpkg.NodeExtract, Intent: "then 观察点",
					Schema: map[string]skillpkg.ExtractField{
						"then_mark": {Locator: skillpkg.LocatorRef{Kind: skillpkg.LocatorCSS, Value: ".t"}, Type: "string"},
					},
					Next: skillpkg.NextDone},
				"n_else": {Type: skillpkg.NodeExtract, Intent: "else 观察点",
					Schema: map[string]skillpkg.ExtractField{
						"else_mark": {Locator: skillpkg.LocatorRef{Kind: skillpkg.LocatorCSS, Value: ".e"}, Type: "string"},
					},
					Next: skillpkg.NextDone},
			},
		},
	}
}

// Scenario:「branch 依条件走 then 分支」——真走 then 且 else 未执行；
// 假走 else 且 then 未执行（fake 调用记录区分）。
func TestBranchSelectsThenOrElse(t *testing.T) {
	cases := []struct {
		flag       string
		wantField  string
		otherField string
	}{
		{flag: "yes", wantField: "then_mark", otherField: "else_mark"},
		{flag: "no", wantField: "else_mark", otherField: "then_mark"},
	}
	for _, tc := range cases {
		t.Run("flag="+tc.flag, func(t *testing.T) {
			fake := newFakeClient()
			runPkg(t, fake, branchPkg(), map[string]any{"flag": tc.flag})

			if len(fake.extractReqs) != 1 {
				t.Fatalf("应恰执行一个分支观察点，实际 %d 次 Extract", len(fake.extractReqs))
			}
			schema := fake.extractReqs[0].GetSchema()
			if !strings.Contains(schema, tc.wantField) {
				t.Errorf("应执行含 %q 的分支节点，实际 schema: %s", tc.wantField, schema)
			}
			if strings.Contains(schema, tc.otherField) {
				t.Errorf("另一分支节点（%q）不得执行", tc.otherField)
			}
		})
	}
}

// http：Fetch 收到绑定后的 URL/method/headers；步输出 status/body 经
// ${steps.h1.out.*} 被后续 branch 消费（status 相等判定 + body 真值判定）。
func TestHTTPFetchAndStepOutputFlow(t *testing.T) {
	fake := newFakeClient()
	fake.fetchFunc = func(*browsernode.FetchRequest) (*browsernode.FetchResponse, error) {
		return &browsernode.FetchResponse{Status: 200, Body: []byte(`{"count":8}`)}, nil
	}

	pkg := &skillpkg.SkillPackage{
		IO: skillpkg.IO{Inputs: map[string]skillpkg.InputSpec{
			"q": {Type: "string", Required: true},
		}},
		ActionGraph: skillpkg.ActionGraph{
			Entry: "h1",
			Nodes: map[string]skillpkg.Node{
				"h1": {Type: skillpkg.NodeHTTP, Intent: "拉取已验证端点",
					Request: &skillpkg.HTTPRequest{
						URL:     "https://api.example/items?q=${inputs.q}",
						Headers: map[string]string{"x-api-key": "k-${inputs.q}"},
					},
					Next: "b1"},
				"b1": {Type: skillpkg.NodeBranch, Intent: "校验状态码",
					Cond: "${steps.h1.out.status} == 200", Then: "b2", Else: skillpkg.NextDone},
				"b2": {Type: skillpkg.NodeBranch, Intent: "校验响应体非空",
					Cond: "${steps.h1.out.body}", Then: "n_ok", Else: skillpkg.NextDone},
				"n_ok": {Type: skillpkg.NodeExtract, Intent: "消费观察点",
					Schema: map[string]skillpkg.ExtractField{
						"ok_mark": {Locator: skillpkg.LocatorRef{Kind: skillpkg.LocatorCSS, Value: ".ok"}, Type: "string"},
					},
					Next: skillpkg.NextDone},
			},
		},
	}

	runPkg(t, fake, pkg, map[string]any{"q": "shoes"})

	if len(fake.fetchReqs) != 1 {
		t.Fatalf("应恰有 1 次 Fetch，实际 %d", len(fake.fetchReqs))
	}
	req := fake.fetchReqs[0]
	if req.GetUrl() != "https://api.example/items?q=shoes" {
		t.Errorf("Fetch URL 应绑定输入，实际 %q", req.GetUrl())
	}
	if req.GetMethod() != "GET" {
		t.Errorf("method 空缺省 GET，实际 %q", req.GetMethod())
	}
	if req.GetHeaders()["x-api-key"] != "k-shoes" {
		t.Errorf("header 值应逐个绑定，实际 %#v", req.GetHeaders())
	}
	// 两级 branch 都放行才到 n_ok：status/body 步输出均被成功引用。
	if len(fake.extractReqs) != 1 || !strings.Contains(fake.extractReqs[0].GetSchema(), "ok_mark") {
		t.Errorf("status/body 步输出应驱动 branch 到达 n_ok，实际 Extract: %d", len(fake.extractReqs))
	}
}

// http 机密体：整串 %vault:...% 占位走契约 oneof 的 secret_ref 分支，
// 明文不过传输边界（I-5）。
func TestHTTPSecretBodyUsesSecretRef(t *testing.T) {
	fake := newFakeClient()
	pkg := &skillpkg.SkillPackage{
		ActionGraph: skillpkg.ActionGraph{
			Entry: "h1",
			Nodes: map[string]skillpkg.Node{
				"h1": {Type: skillpkg.NodeHTTP, Intent: "带机密体请求",
					Request: &skillpkg.HTTPRequest{
						URL: "https://api.example/login", Method: "POST",
						Body: "%vault:ecom-x.login%",
					},
					Next: skillpkg.NextDone},
			},
		},
	}

	runPkg(t, fake, pkg, nil)

	if len(fake.fetchReqs) != 1 {
		t.Fatalf("应恰有 1 次 Fetch，实际 %d", len(fake.fetchReqs))
	}
	req := fake.fetchReqs[0]
	if req.GetBodySecretRef() != "%vault:ecom-x.login%" {
		t.Errorf("机密体应走 secret_ref 分支，实际 %#v", req.GetBodySource())
	}
	if len(req.GetBody()) != 0 {
		t.Errorf("Body bytes 分支不得携带机密占位，实际 %q", req.GetBody())
	}
}

// 确定性：同技能包同输入重复 Run 两次，loop/branch 产出逐字段相等
// （控制流求值不引入时间/随机）。
func TestControlFlowDeterministic(t *testing.T) {
	pkg := &skillpkg.SkillPackage{
		IO: skillpkg.IO{Inputs: map[string]skillpkg.InputSpec{
			"flag": {Type: "string", Required: true},
			"topN": {Type: "integer", Required: true},
		}},
		ActionGraph: skillpkg.ActionGraph{
			Entry: "b1",
			Nodes: map[string]skillpkg.Node{
				"b1": {Type: skillpkg.NodeBranch, Intent: "分流到遍历",
					Cond: "${inputs.flag} != no", Then: "n1", Else: skillpkg.NextDone},
				"n1": {Type: skillpkg.NodeLoop, Intent: "遍历结果卡片",
					Over:      &skillpkg.IterSource{Kind: skillpkg.LocatorAX, Value: "role=listitem", Limit: "${inputs.topN}"},
					As:        "card",
					BodyEntry: "n2", CollectInto: "output.items", Next: skillpkg.NextDone},
				"n2": {Type: skillpkg.NodeExtract, Intent: "抽取卡片标题", Scope: "${card}",
					Schema: map[string]skillpkg.ExtractField{
						"title": {Locator: skillpkg.LocatorRef{Kind: skillpkg.LocatorAX, Value: "role=heading"}, Type: "string"},
					},
					Next: skillpkg.NextLoopBack},
			},
		},
	}
	inputs := map[string]any{"flag": "yes", "topN": 5}

	run := func() (*RunResult, int) {
		fake := newFakeClient()
		fake.snapshotFunc = axListSnapshot(8)
		fake.extractFunc = titleByScope(t)
		return runPkg(t, fake, pkg, inputs), len(fake.extractReqs)
	}

	res1, calls1 := run()
	res2, calls2 := run()

	if calls1 != calls2 {
		t.Errorf("两次回放的迭代轮数应一致: %d vs %d", calls1, calls2)
	}
	if !reflect.DeepEqual(res1.Outputs, res2.Outputs) {
		t.Errorf("两次回放产出应逐字段相等:\n第一次 %#v\n第二次 %#v", res1.Outputs, res2.Outputs)
	}
}
