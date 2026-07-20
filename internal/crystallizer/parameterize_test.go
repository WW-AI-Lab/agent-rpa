// parameterize_test.go 覆盖任务 5.2 与 spec「② 参数化与机密占位」两个 scenario：
// 四种输入来源各得正确产物，产物全文无明文机密（I-5）。
package crystallizer

import (
	"errors"
	"strings"
	"testing"

	"github.com/WW-AI-Lab/Agent-RPA/internal/recorder"
	"github.com/WW-AI-Lab/Agent-RPA/pkg/skillpkg"
)

// scenario「意图参数提升为输入变量」：带 hint 的意图参数 → ${inputs.query}
// 且 io.inputs 登记变量 schema。
func TestParameterize_IntentParamBecomesInput(t *testing.T) {
	res, err := New(Options{}).Crystallize(t.Context(), searchMeta(), searchTrace())
	if err != nil {
		t.Fatalf("Crystallize 失败: %v", err)
	}
	node := res.Package.ActionGraph.Nodes["s2"]
	if node.Args == nil || node.Args.Text == nil || *node.Args.Text != "${inputs.query}" {
		t.Fatalf("s2 args.text = %v, want ${inputs.query}", node.Args)
	}
	spec, ok := res.Package.IO.Inputs["query"]
	if !ok {
		t.Fatalf("io.inputs 缺少 query，实际 %v", res.Package.IO.Inputs)
	}
	if spec.Type != "string" || !spec.Required || spec.Desc != "输入搜索关键词" {
		t.Errorf("query 变量 schema = %+v, want {string required desc=输入搜索关键词}", spec)
	}
}

// scenario「机密固化为 vault 占位」：io.secrets 登记占位、动作图引用占位、
// 全包无明文机密。
func TestParameterize_SecretVaultPlaceholder(t *testing.T) {
	res, err := New(Options{}).Crystallize(t.Context(), loginMeta(), loginTrace())
	if err != nil {
		t.Fatalf("Crystallize 失败: %v", err)
	}
	if len(res.Package.IO.Secrets) != 1 || res.Package.IO.Secrets[0] != "%vault:shop/password%" {
		t.Fatalf("io.secrets = %v, want [%%vault:shop/password%%]", res.Package.IO.Secrets)
	}
	node := res.Package.ActionGraph.Nodes["l3"]
	if node.Args == nil || node.Args.Text == nil || *node.Args.Text != "%vault:shop/password%" {
		t.Fatalf("l3 args.text = %v, want vault 占位", node.Args)
	}
	// 明文口令从未进入轨迹（recorder 入口强制），此处断言产物侧防线：
	// 全文只允许出现占位形态的机密引用，不得出现探索期可能的明文形态。
	for _, plaintext := range []string{"SuperSecret123!", "password=Super"} {
		if strings.Contains(string(res.Doc), plaintext) {
			t.Errorf("产物含疑似明文机密片段 %q", plaintext)
		}
	}
}

// 绕过 recorder 入口守护、直接把明文标为 secret 来源喂给结晶器时，
// validator（vaultRef 白名单）拒绝产包——第二重防线（design D3），
// 明文永远不会出现在成功产出的技能包里。
func TestParameterize_PlaintextSecretRejectedByValidator(t *testing.T) {
	entries := loginTrace()
	entries[2].Input = &recorder.InputBinding{Source: recorder.SourceSecret, Value: "SuperSecret123!"}
	res, err := New(Options{}).Crystallize(t.Context(), loginMeta(), entries)
	var verr *ValidationError
	if !errors.As(err, &verr) {
		t.Fatalf("err = %v, want *ValidationError", err)
	}
	if res != nil {
		t.Fatalf("非法包不得产出 Result，got %+v", res)
	}
}

// 步间引用与常量固化：${steps.<id>.out.<field>} 与字面量。
func TestParameterize_StepOutputAndConstant(t *testing.T) {
	res, err := New(Options{}).Crystallize(t.Context(), loginMeta(), loginTrace())
	if err != nil {
		t.Fatalf("Crystallize 失败: %v", err)
	}
	l7 := res.Package.ActionGraph.Nodes["l7"]
	if l7.Args == nil || l7.Args.Text == nil || *l7.Args.Text != "${steps.l6.out.nickname}" {
		t.Fatalf("l7 args.text = %v, want ${steps.l6.out.nickname}", l7.Args)
	}
	l8 := res.Package.ActionGraph.Nodes["l8"]
	if l8.Args == nil || l8.Args.Option == nil || *l8.Args.Option != "价格从低到高" {
		t.Fatalf("l8 args.option = %v, want 常量原样固化", l8.Args)
	}
	l1 := res.Package.ActionGraph.Nodes["l1"]
	if l1.Args == nil || l1.Args.URL != "https://shop.example.com/login" {
		t.Fatalf("l1 args.url = %v, want 常量 URL", l1.Args)
	}
}

func TestCrystallizePreservesSafeSemanticActionArgs(t *testing.T) {
	entries := loginTrace()
	value := "价格从低到高"
	entries[7].Semantic = &recorder.ActionSemantic{
		Select:     &recorder.SelectSemantic{Value: &value},
		WaitPolicy: "networkidle", TimeoutMS: cIntPtr(1800), RequireFocus: true,
		Postcondition: &recorder.AssertionCandidate{Kind: skillpkg.AssertValueEquals, Expr: value},
		Importance:    "high",
	}
	distance := 1200.0
	entries = append(entries, recorder.Entry{
		StepID: "l9", Action: recorder.ActionScroll, Intent: "阅读结果列表",
		Locators: []recorder.LocatorCandidate{
			{Kind: skillpkg.LocatorAX, Value: "role=list name=结果"},
			{Kind: skillpkg.LocatorCSS, Value: "#results"},
		},
		Assertions: []recorder.AssertionCandidate{{Kind: skillpkg.AssertElementVisible, Expr: "#last"}},
		Semantic: &recorder.ActionSemantic{Scroll: &recorder.ScrollSemantic{
			Direction: "down", Distance: &distance, Unit: "css_pixel", Container: "#results",
			ScrollIntoViewTarget: "#last", ReadingIntent: true,
		}},
	})

	res, err := New(Options{}).Crystallize(t.Context(), loginMeta(), entries)
	if err != nil {
		t.Fatalf("Crystallize 失败: %v", err)
	}
	selectNode := res.Package.ActionGraph.Nodes["l8"]
	if selectNode.Args == nil || selectNode.Args.Select == nil || selectNode.Args.Select.Value == nil || *selectNode.Args.Select.Value != value {
		t.Fatalf("select value 语义丢失: %+v", selectNode.Args)
	}
	if selectNode.Args.Option != nil || selectNode.Args.WaitPolicy != "networkidle" || selectNode.Args.RequireFocus == nil || !*selectNode.Args.RequireFocus {
		t.Fatalf("select 安全意图丢失或回落 legacy option: %+v", selectNode.Args)
	}
	if selectNode.BehaviorHint == nil || selectNode.BehaviorHint.Importance != "high" {
		t.Fatalf("importance 语义丢失: %+v", selectNode.BehaviorHint)
	}
	scrollNode := res.Package.ActionGraph.Nodes["l9"]
	if scrollNode.Args == nil || scrollNode.Args.Scroll == nil || scrollNode.Args.Scroll.Distance == nil || *scrollNode.Args.Scroll.Distance != distance || !scrollNode.Args.Scroll.ReadingIntent {
		t.Fatalf("scroll 语义丢失: %+v", scrollNode.Args)
	}
	if scrollNode.Args.Scroll.Container == nil || *scrollNode.Args.Scroll.Container != "#results" || scrollNode.Args.Scroll.ScrollIntoViewTarget == nil || *scrollNode.Args.Scroll.ScrollIntoViewTarget != "#last" {
		t.Fatalf("scroll 容器/入视口目标丢失: %+v", scrollNode.Args.Scroll)
	}
}

func cIntPtr(v int) *int { return &v }

// 无 hint 的意图参数按首次出现顺序确定性命名 param_1/param_2…。
func TestParameterize_UnnamedParamsSequential(t *testing.T) {
	res, err := New(Options{}).Crystallize(t.Context(), loginMeta(), loginTrace())
	if err != nil {
		t.Fatalf("Crystallize 失败: %v", err)
	}
	l2 := res.Package.ActionGraph.Nodes["l2"]
	if l2.Args == nil || l2.Args.Text == nil || *l2.Args.Text != "${inputs.param_1}" {
		t.Fatalf("l2 args.text = %v, want ${inputs.param_1}", l2.Args)
	}
	if _, ok := res.Package.IO.Inputs["param_1"]; !ok {
		t.Errorf("io.inputs 缺少 param_1: %v", res.Package.IO.Inputs)
	}
}

// cleanParamName 的清洗规则（确定性命名规则的白盒锚点）。
func TestCleanParamName(t *testing.T) {
	cases := map[string]string{
		"query":       "query",
		"Search Word": "search_word",
		"关键词":         "param____", // 每个非法 rune 转一个 _，首字符非字母加前缀
		"9lives":      "param_9lives",
		"_hidden":     "param__hidden",
	}
	for in, want := range cases {
		if got := cleanParamName(in); got != want {
			t.Errorf("cleanParamName(%q) = %q, want %q", in, got, want)
		}
	}
}
