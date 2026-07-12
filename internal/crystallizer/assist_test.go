// assist_test.go 覆盖任务 4.6 与 spec「结晶无 Agent 亦可完成」的辅助侧
// scenario：辅助成功采纳、失败/NeedsHuman/类型不符回退、调用被计量审计（I-4）。
package crystallizer

import (
	"context"
	"errors"
	"testing"

	"github.com/WW-AI-Lab/Agent-RPA/internal/cognition"
	"github.com/WW-AI-Lab/Agent-RPA/internal/cognition/contracttest"
	"github.com/WW-AI-Lab/Agent-RPA/pkg/skillpkg"
)

// 辅助成功：SkillName/ParameterNames/Assertions 按规则采纳，AssistUsed=true。
func TestAssist_AdoptsNamingAndAssertions(t *testing.T) {
	var gotEnv *cognition.Envelope
	assist := func(ctx context.Context, env *cognition.Envelope) (*cognition.Result, error) {
		gotEnv = env
		return &cognition.Result{Value: &cognition.NamingAndAssertions{
			SkillName:      "Book Price Search",
			ParameterNames: []string{"keyword"},
			Assertions: []cognition.Assertion{
				// 合法：Target 匹配节点 id 且 kind 合法。
				{Kind: "element_appears", Target: "s3", Expect: ".results-list"},
				// 非法三例：Target 不存在 / kind 非法 / Expect 为空，全部忽略。
				{Kind: "element_appears", Target: "nope", Expect: ".x"},
				{Kind: "made_up_kind", Target: "s3", Expect: ".y"},
				{Kind: "nonempty", Target: "s4", Expect: ""},
			},
		}}, nil
	}
	res, err := New(Options{Assist: assist, AssistBudgetTokens: 4096}).
		Crystallize(t.Context(), searchMeta(), searchTrace())
	if err != nil {
		t.Fatalf("Crystallize 失败: %v", err)
	}
	if !res.AssistUsed {
		t.Error("AssistUsed 应为 true")
	}
	if res.Package.Manifest.Name != "Book Price Search" {
		t.Errorf("name = %q, want 采纳辅助命名", res.Package.Manifest.Name)
	}
	if res.SkillRef != "book-price-search@books.example.com" {
		t.Errorf("skill_ref = %q, want book-price-search@books.example.com（随 name slug 变化）", res.SkillRef)
	}
	if _, ok := res.Package.IO.Inputs["keyword"]; !ok {
		t.Errorf("参数应被重命名为 keyword: %v", res.Package.IO.Inputs)
	}
	s2 := res.Package.ActionGraph.Nodes["s2"]
	if s2.Args == nil || s2.Args.Text == nil || *s2.Args.Text != "${inputs.keyword}" {
		t.Errorf("s2 args.text = %v, want ${inputs.keyword}（引用随重命名更新）", s2.Args)
	}
	// s3 追加辅助断言且交互节点统一 on_fail=heal。
	s3 := res.Package.ActionGraph.Nodes["s3"]
	found := false
	for _, a := range s3.Assertions {
		if a.Kind == skillpkg.AssertElementAppears && a.Expr == ".results-list" {
			found = true
			if a.OnFail != skillpkg.OnFailHeal {
				t.Errorf("辅助断言 on_fail = %q, want heal", a.OnFail)
			}
		}
	}
	if !found {
		t.Errorf("辅助断言未追加到 s3: %+v", s3.Assertions)
	}
	// 非法建议不得进入产物。
	for id, n := range res.Package.ActionGraph.Nodes {
		for _, a := range n.Assertions {
			if a.Expr == ".x" || a.Expr == ".y" || a.Expr == "" {
				t.Errorf("非法辅助断言泄漏到节点 %q: %+v", id, a)
			}
		}
	}

	// 信封形态：一次 AssistCrystallize、artifact 引用、预算透传。
	if gotEnv == nil {
		t.Fatal("AssistFunc 未被调用")
	}
	if gotEnv.RequestType != cognition.RequestAssistCrystallize ||
		gotEnv.ReturnSchema != cognition.SchemaNamingAndAssertions {
		t.Errorf("信封 request/schema = %q/%q", gotEnv.RequestType, gotEnv.ReturnSchema)
	}
	if gotEnv.AssistCrystallize == nil ||
		gotEnv.AssistCrystallize.RawTraceArtifact != "artifact://run-run-001/trace.json" {
		t.Errorf("信封 payload = %+v", gotEnv.AssistCrystallize)
	}
	if gotEnv.Constraints.BudgetTokens != 4096 {
		t.Errorf("预算 = %d, want 4096", gotEnv.Constraints.BudgetTokens)
	}
}

// scenario「辅助失败回退默认策略」：错误 / NeedsHuman / 返回类型不符 / ctx
// 已取消——结晶都成功且全部走确定性默认命名。
func TestAssist_FallbackOnFailure(t *testing.T) {
	cancelled, cancel := context.WithCancel(context.Background())
	cancel()

	cases := map[string]struct {
		ctx    context.Context
		assist AssistFunc
	}{
		"调用返回错误": {t.Context(), func(ctx context.Context, env *cognition.Envelope) (*cognition.Result, error) {
			return nil, errors.New("adapter down")
		}},
		"NeedsHuman": {t.Context(), func(ctx context.Context, env *cognition.Envelope) (*cognition.Result, error) {
			return &cognition.Result{NeedsHuman: true}, nil
		}},
		"返回类型不符": {t.Context(), func(ctx context.Context, env *cognition.Envelope) (*cognition.Result, error) {
			return &cognition.Result{Value: &cognition.SubTasks{}}, nil
		}},
		"ctx 已取消": {cancelled, func(ctx context.Context, env *cognition.Envelope) (*cognition.Result, error) {
			return nil, ctx.Err()
		}},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			res, err := New(Options{Assist: tc.assist}).Crystallize(tc.ctx, searchMeta(), searchTrace())
			if err != nil {
				t.Fatalf("辅助失败不得使结晶失败: %v", err)
			}
			if res.AssistUsed {
				t.Error("回退路径 AssistUsed 应为 false")
			}
			if res.Package.Manifest.Name != "搜索图书并抽取价格" {
				t.Errorf("应回退默认命名，got %q", res.Package.Manifest.Name)
			}
			if _, ok := res.Package.IO.Inputs["query"]; !ok {
				t.Errorf("应回退默认参数命名 query: %v", res.Package.IO.Inputs)
			}
		})
	}
}

// 辅助采纳的防冲突规则：非法标识符与撞名建议被忽略（部分采纳仍算 used）。
func TestAssist_RejectsInvalidOrConflictingNames(t *testing.T) {
	assist := func(ctx context.Context, env *cognition.Envelope) (*cognition.Result, error) {
		return &cognition.Result{Value: &cognition.NamingAndAssertions{
			// 对位到首个输入 query 的建议名非法（数字开头且含 -），应被忽略。
			ParameterNames: []string{"9bad-name"},
		}}, nil
	}
	res, err := New(Options{Assist: assist}).Crystallize(t.Context(), searchMeta(), searchTrace())
	if err != nil {
		t.Fatalf("Crystallize 失败: %v", err)
	}
	if res.AssistUsed {
		t.Error("全部建议被拒时 AssistUsed 应为 false")
	}
	if _, ok := res.Package.IO.Inputs["query"]; !ok {
		t.Errorf("原名 query 应保留: %v", res.Package.IO.Inputs)
	}
}

// scenario「辅助调用被计量」（I-4）：AssistFunc 经 cognition.NewRouter 注入时，
// 一次 AssistCrystallize 调用产生 request_type=assist_crystallize 的审计条目，
// 含模型与 token 用量。计量单点在 Router，crystallizer 不自建审计路径。
func TestAssist_MeteredThroughRouter(t *testing.T) {
	fake := contracttest.NewFakeAdapter()
	reg := newMemRegistry()
	if err := reg.Register("fake", fake); err != nil {
		t.Fatal(err)
	}
	audit := &memAudit{}
	router := cognition.NewRouter(
		reg, nil, nil, cognition.NewReturnValidator(), audit,
		false,
		cognition.DriverRef{Adapter: "fake"},
		cognition.DriverRef{Adapter: "fake", Model: "fable-5", BudgetTokens: 8192},
	)

	res, err := New(Options{Assist: router.Dispatch}).Crystallize(t.Context(), searchMeta(), searchTrace())
	if err != nil {
		t.Fatalf("Crystallize 失败: %v", err)
	}
	// FakeAdapter 的合法返回（SkillName=demo-checkout）应被采纳。
	if !res.AssistUsed || res.Package.Manifest.Name != "demo-checkout" {
		t.Errorf("AssistUsed=%v name=%q, want 采纳 fake 返回", res.AssistUsed, res.Package.Manifest.Name)
	}

	entries := audit.Entries()
	if len(entries) != 1 {
		t.Fatalf("审计条目数 = %d, want 1", len(entries))
	}
	e := entries[0]
	if e.RequestType != cognition.RequestAssistCrystallize {
		t.Errorf("审计 request_type = %q, want assist_crystallize", e.RequestType)
	}
	if e.RunID != "run-001" || e.AdapterName != "fake" || e.Model != "fable-5" {
		t.Errorf("审计条目 = %+v", e)
	}
	if e.Usage.Total() == 0 {
		t.Error("审计条目应携带非零 token 用量（I-4 计量）")
	}
}
