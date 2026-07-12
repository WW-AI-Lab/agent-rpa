// finalize_test.go 覆盖任务 5.4 与 spec「④ 断言与抽取固化」两个 scenario，
// 以及节点 id / manifest / provenance 的确定性生成规则。
package crystallizer

import (
	"testing"

	"github.com/WW-AI-Lab/Agent-RPA/pkg/skillpkg"
)

// scenario「交互节点固化 heal 断言」：候选写为可执行断言、显式 on_fail=heal、
// 每个交互节点 ≥1 条。
func TestFinalize_InteractiveAssertionsHeal(t *testing.T) {
	res, err := New(Options{}).Crystallize(t.Context(), searchMeta(), searchTrace())
	if err != nil {
		t.Fatalf("Crystallize 失败: %v", err)
	}
	s3 := res.Package.ActionGraph.Nodes["s3"]
	if len(s3.Assertions) < 1 {
		t.Fatalf("s3 断言数 = %d, want ≥1", len(s3.Assertions))
	}
	if s3.Assertions[0].Kind != skillpkg.AssertElementAppears || s3.Assertions[0].Expr != ".results" {
		t.Errorf("s3 断言 = %+v, want element_appears(.results)", s3.Assertions[0])
	}
	for id, n := range res.Package.ActionGraph.Nodes {
		if !skillpkg.InteractiveNodeTypes[n.Type] {
			continue
		}
		if len(n.Assertions) == 0 {
			t.Errorf("交互节点 %q 无断言", id)
		}
		for _, a := range n.Assertions {
			if a.OnFail != skillpkg.OnFailHeal {
				t.Errorf("交互节点 %q 断言 on_fail = %q, want heal", id, a.OnFail)
			}
		}
	}
}

// 无候选时确定性兜底：交互节点 element_appears(首个定位器)、navigate url_matches、
// wait custom(condition)、extract nonempty(首个输出字段)。
func TestFinalize_FallbackAssertions(t *testing.T) {
	res, err := New(Options{}).Crystallize(t.Context(), loginMeta(), loginTrace())
	if err != nil {
		t.Fatalf("Crystallize 失败: %v", err)
	}
	nodes := res.Package.ActionGraph.Nodes

	l4 := nodes["l4"] // click 无候选 → element_appears(首个定位器 value)
	if l4.Assertions[0].Kind != skillpkg.AssertElementAppears ||
		l4.Assertions[0].Expr != l4.TargetLocators[0].Value {
		t.Errorf("l4 兜底断言 = %+v, want element_appears(%q)", l4.Assertions[0], l4.TargetLocators[0].Value)
	}

	l1 := nodes["l1"] // navigate 无候选 → url_matches(args.url)
	if l1.Assertions[0].Kind != skillpkg.AssertURLMatches || l1.Assertions[0].Expr != l1.Args.URL {
		t.Errorf("l1 兜底断言 = %+v, want url_matches(args.url)", l1.Assertions[0])
	}

	l5 := nodes["l5"] // wait：condition 取首个候选 expr，候选本身写为断言
	if l5.Args == nil || l5.Args.Condition == nil || *l5.Args.Condition != "dashboard-loaded" {
		t.Errorf("l5 args.condition = %v, want dashboard-loaded", l5.Args)
	}
	if l5.Assertions[0].Kind != skillpkg.AssertCustom || l5.Assertions[0].Expr != "dashboard-loaded" {
		t.Errorf("l5 断言 = %+v, want custom(dashboard-loaded)", l5.Assertions[0])
	}

	l6 := nodes["l6"] // extract 无候选 → nonempty(首个输出字段)
	if l6.Assertions[0].Kind != skillpkg.AssertNonempty || l6.Assertions[0].Expr != "nickname" {
		t.Errorf("l6 兜底断言 = %+v, want nonempty(nickname)", l6.Assertions[0])
	}
}

// scenario「抽取节点固化输出 schema」：字段级定位/类型/正则固化 +
// 顶层 output_schema 聚合。
func TestFinalize_ExtractSchemaAndOutputSchema(t *testing.T) {
	res, err := New(Options{}).Crystallize(t.Context(), searchMeta(), searchTrace())
	if err != nil {
		t.Fatalf("Crystallize 失败: %v", err)
	}
	s4 := res.Package.ActionGraph.Nodes["s4"]
	price, ok := s4.Schema["price"]
	if !ok {
		t.Fatalf("s4 schema 缺少 price: %v", s4.Schema)
	}
	if price.Locator.Kind != skillpkg.LocatorCSS || price.Locator.Value != ".price" ||
		price.Type != "number" || price.Regex != "[0-9.]+" {
		t.Errorf("price 字段固化 = %+v, want css(.price)/number/[0-9.]+", price)
	}

	os := res.Package.IO.OutputSchema
	if os["type"] != "object" {
		t.Fatalf("output_schema.type = %v, want object", os["type"])
	}
	props, _ := os["properties"].(map[string]any)
	if props == nil {
		t.Fatalf("output_schema.properties 缺失: %v", os)
	}
	for field, wantType := range map[string]string{"title": "string", "price": "number"} {
		fs, _ := props[field].(map[string]any)
		if fs == nil || fs["type"] != wantType {
			t.Errorf("output_schema.properties[%q] = %v, want {type:%s}", field, props[field], wantType)
		}
	}
}

// 顶层 output_schema 按图序聚合，同名字段后者覆盖（确定性）。
func TestAggregateOutputSchema_LaterOverrides(t *testing.T) {
	dst := map[string]any{}
	aggregateOutputSchema(dst, map[string]skillpkg.ExtractField{
		"price": {Locator: skillpkg.LocatorRef{Kind: skillpkg.LocatorCSS, Value: ".p1"}, Type: "string"},
	})
	aggregateOutputSchema(dst, map[string]skillpkg.ExtractField{
		"price": {Locator: skillpkg.LocatorRef{Kind: skillpkg.LocatorCSS, Value: ".p2"}, Type: "number"},
		"stock": {Locator: skillpkg.LocatorRef{Kind: skillpkg.LocatorCSS, Value: ".s"}, Type: "int"},
	})
	props := dst["properties"].(map[string]any)
	if props["price"].(map[string]any)["type"] != "number" {
		t.Errorf("同名字段应被后者覆盖: %v", props["price"])
	}
	if props["stock"].(map[string]any)["type"] != "int" {
		t.Errorf("stock = %v, want int", props["stock"])
	}
}

// 动作图线性成链：entry=首节点、逐节点 next=后继、末节点 next=done。
func TestFinalize_LinearChain(t *testing.T) {
	res, err := New(Options{}).Crystallize(t.Context(), searchMeta(), searchTrace())
	if err != nil {
		t.Fatalf("Crystallize 失败: %v", err)
	}
	g := res.Package.ActionGraph
	if g.Entry != "s1" {
		t.Errorf("entry = %q, want s1", g.Entry)
	}
	wantNext := map[string]string{"s1": "s2", "s2": "s3", "s3": "s4", "s4": skillpkg.NextDone}
	for id, next := range wantNext {
		if g.Nodes[id].Next != next {
			t.Errorf("节点 %q next = %q, want %q", id, g.Nodes[id].Next, next)
		}
	}
}

// manifest 与 provenance 的确定性生成规则。
func TestFinalize_ManifestAndProvenance(t *testing.T) {
	res, err := New(Options{}).Crystallize(t.Context(), searchMeta(), searchTrace())
	if err != nil {
		t.Fatalf("Crystallize 失败: %v", err)
	}
	m := res.Package.Manifest
	if m.SkillRef != "skill@books.example.com" { // 全中文 name 的 slug 兜底为 "skill"
		t.Errorf("skill_ref = %q, want skill@books.example.com", m.SkillRef)
	}
	if m.Version != "0.1.0" || m.Status != skillpkg.StatusDraft {
		t.Errorf("version/status = %q/%q, want 0.1.0/draft", m.Version, m.Status)
	}
	if m.Name != "搜索图书并抽取价格" || m.Description != "搜索图书并抽取价格" {
		t.Errorf("name/description = %q/%q, want 意图原文", m.Name, m.Description)
	}
	if m.WhenToUse != "当需要在 books.example.com 完成：搜索图书并抽取价格" {
		t.Errorf("when_to_use = %q", m.WhenToUse)
	}
	if res.SkillRef != m.SkillRef || res.Version != m.Version {
		t.Errorf("Result.SkillRef/Version 与 manifest 不一致")
	}

	p := res.Package.Provenance
	if p.ExploredBy.Model != "fable-5" || p.ExploredBy.At != "2026-07-11T03:00:00Z" {
		t.Errorf("explored_by = %+v", p.ExploredBy)
	}
	// page_fingerprint 只登记非空项：s1/s3 有指纹，s2/s4 无。
	if len(p.PageFingerprint) != 2 || p.PageFingerprint["s1"] != "fp-home" || p.PageFingerprint["s3"] != "fp-results" {
		t.Errorf("page_fingerprint = %v, want {s1:fp-home s3:fp-results}", p.PageFingerprint)
	}
}

// meta 缺省字段的确定性兜底（explored_by 是 schema 必填）。
func TestFinalize_ProvenanceDefaults(t *testing.T) {
	meta := searchMeta()
	meta.ExploredByModel = ""
	meta.StartedAt = ""
	res, err := New(Options{}).Crystallize(t.Context(), meta, searchTrace())
	if err != nil {
		t.Fatalf("Crystallize 失败: %v", err)
	}
	eb := res.Package.Provenance.ExploredBy
	if eb.Model != "unknown" || eb.At != "1970-01-01T00:00:00Z" {
		t.Errorf("explored_by 兜底 = %+v, want unknown/epoch", eb)
	}
}

// 节点 id 清洗与冲突消解规则。
func TestAssignNodeIDs_CleanAndDisambiguate(t *testing.T) {
	kept := searchTrace()
	kept[0].StepID = "step.1"  // 非法字符 → "-"
	kept[1].StepID = "step-1"  // 与清洗后的 step.1 撞名 → 加序号后缀
	kept[2].StepID = "第3步"     // 全非法字符 → 全 "-"
	kept[3].StepID = "ok_id-4" // 已合法 → 原样
	ids := assignNodeIDs(kept)
	want := map[string]string{
		"step.1":  "step-1",
		"step-1":  "step-1-2",
		"第3步":     "-3-", // '第'/'步' 转 "-"，'3' 保留
		"ok_id-4": "ok_id-4",
	}
	for stepID, wantID := range want {
		if ids[stepID] != wantID {
			t.Errorf("nodeID(%q) = %q, want %q", stepID, ids[stepID], wantID)
		}
	}
}

// slug 规则（skill_ref 名字段）。
func TestSlug(t *testing.T) {
	cases := map[string]string{
		"Book Price Search": "book-price-search",
		"搜索图书":              "skill", // 全部字符被清洗 → 兜底
		"a@b c":             "a-b-c",
		"--edge--":          "edge",
	}
	for in, want := range cases {
		if got := slug(in); got != want {
			t.Errorf("slug(%q) = %q, want %q", in, got, want)
		}
	}
}
