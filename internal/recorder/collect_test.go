// collect_test.go 验证定位器候选采集、断言候选构造与页面指纹的确定性
// （spec：采集多模态定位器候选（≥2 种）/ 采集断言候选与页面指纹，任务 3.3 / 3.4）。
package recorder

import (
	"reflect"
	"testing"

	"github.com/WW-AI-Lab/Agent-RPA/pkg/skillpkg"
)

func kindsOf(cands []LocatorCandidate) map[skillpkg.LocatorKind]bool {
	out := map[skillpkg.LocatorKind]bool{}
	for _, c := range cands {
		out[c.Kind] = true
	}
	return out
}

// Scenario: 交互步采集到多种定位器 / 定位器不足时显式标记。
func TestCollectLocators(t *testing.T) {
	cases := []struct {
		name             string
		target           *AxInfo
		hints            []LocatorCandidate
		wantKinds        []skillpkg.LocatorKind
		wantInsufficient bool
	}{
		{
			// role+name 都有：AX 通道自身就能产出 ax+text 两种 kind。
			name:      "role+name 无 hints",
			target:    &AxInfo{Ref: 1, Role: "button", Name: "搜索"},
			wantKinds: []skillpkg.LocatorKind{skillpkg.LocatorAX, skillpkg.LocatorText},
		},
		{
			// spec scenario 原文是 ax+css 组合：css 经 hints 通道进入。
			name:   "ax 与 css 组合",
			target: &AxInfo{Ref: 1, Role: "button", Name: "搜索"},
			hints: []LocatorCandidate{
				{Kind: skillpkg.LocatorCSS, Value: "#search-btn"},
			},
			wantKinds: []skillpkg.LocatorKind{skillpkg.LocatorAX, skillpkg.LocatorText, skillpkg.LocatorCSS},
		},
		{
			// 只有 role：单一 kind，必须显式标记不足而非静默丢弃。
			name:             "仅 role 单一通道",
			target:           &AxInfo{Ref: 1, Role: "button"},
			wantKinds:        []skillpkg.LocatorKind{skillpkg.LocatorAX},
			wantInsufficient: true,
		},
		{
			name:             "无目标无 hints",
			target:           nil,
			wantKinds:        nil,
			wantInsufficient: true,
		},
		{
			name:   "非法 kind 与空 value 被过滤",
			target: &AxInfo{Ref: 1, Role: "button", Name: "搜索"},
			hints: []LocatorCandidate{
				{Kind: "bogus", Value: "whatever"},
				{Kind: skillpkg.LocatorCSS, Value: ""},
			},
			wantKinds: []skillpkg.LocatorKind{skillpkg.LocatorAX, skillpkg.LocatorText},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, insufficient := CollectLocators(tc.target, tc.hints)
			gotKinds := kindsOf(got)
			if len(gotKinds) != len(tc.wantKinds) {
				t.Fatalf("kind 集合 = %v, want %v（候选 %+v）", gotKinds, tc.wantKinds, got)
			}
			for _, k := range tc.wantKinds {
				if !gotKinds[k] {
					t.Errorf("缺少 kind %q（候选 %+v）", k, got)
				}
			}
			if insufficient != tc.wantInsufficient {
				t.Errorf("insufficient = %v, want %v", insufficient, tc.wantInsufficient)
			}
		})
	}
}

func TestCollectLocatorsDedupe(t *testing.T) {
	target := &AxInfo{Ref: 1, Role: "button", Name: "搜索"}
	dup := LocatorCandidate{Kind: skillpkg.LocatorCSS, Value: "#btn", Scope: ".form"}
	got, _ := CollectLocators(target, []LocatorCandidate{
		dup, dup,
		// 与 AX 通道自动产出的 text 候选完全同 (kind,value,scope)，也应去重。
		{Kind: skillpkg.LocatorText, Value: "搜索"},
		// scope 不同不算重复。
		{Kind: skillpkg.LocatorCSS, Value: "#btn", Scope: ".header"},
	})

	seen := map[LocatorCandidate]int{}
	for _, c := range got {
		seen[c]++
		if seen[c] > 1 {
			t.Errorf("候选 %+v 出现 %d 次，未去重", c, seen[c])
		}
	}
	if seen[LocatorCandidate{Kind: skillpkg.LocatorCSS, Value: "#btn", Scope: ".header"}] != 1 {
		t.Error("scope 不同的候选被误去重")
	}
}

// hints 通道接受的 kind 集合必须与 skillpkg 枚举完全一致——多一个是逃逸口，少一个是能力缺失。
func TestCollectLocatorsKindSetMatchesSkillpkg(t *testing.T) {
	all := []skillpkg.LocatorKind{
		skillpkg.LocatorAX, skillpkg.LocatorCSS, skillpkg.LocatorXPath,
		skillpkg.LocatorAttr, skillpkg.LocatorVisual, skillpkg.LocatorText,
	}
	for _, k := range all {
		got, _ := CollectLocators(nil, []LocatorCandidate{{Kind: k, Value: "v"}})
		if len(got) != 1 || got[0].Kind != k {
			t.Errorf("skillpkg 合法 kind %q 被过滤", k)
		}
	}
	got, _ := CollectLocators(nil, []LocatorCandidate{{Kind: "trajectory", Value: "v"}})
	if len(got) != 0 {
		t.Errorf("枚举外 kind 未被过滤: %+v", got)
	}
}

// Scenario: 导航步采集 URL 断言候选 / 抽取步采集非空断言候选。
// kind 必须落在 skillpkg 枚举上——断言候选是回放校验原料，契约漂移即回放失效。
func TestAssertionConstructors(t *testing.T) {
	cases := []struct {
		name string
		got  AssertionCandidate
		want AssertionCandidate
	}{
		{"url_matches", URLAssertion("https://example.com/result*"),
			AssertionCandidate{Kind: skillpkg.AssertURLMatches, Expr: "https://example.com/result*"}},
		{"element_appears", ElementAppearsAssertion(".results"),
			AssertionCandidate{Kind: skillpkg.AssertElementAppears, Expr: ".results"}},
		{"nonempty", NonemptyAssertion("price"),
			AssertionCandidate{Kind: skillpkg.AssertNonempty, Expr: "price"}},
		{"value_equals", ValueEqualsAssertion("input[name=q]==iphone"),
			AssertionCandidate{Kind: skillpkg.AssertValueEquals, Expr: "input[name=q]==iphone"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if !reflect.DeepEqual(tc.got, tc.want) {
				t.Errorf("got %+v, want %+v", tc.got, tc.want)
			}
		})
	}
}

func TestPageFingerprint(t *testing.T) {
	a := []AxInfo{
		{Ref: 1, Role: "main", Name: "结果列表"},
		{Ref: 2, Role: "button", Name: "下一页"},
		{Ref: 3, Role: "heading", Name: "搜索结果"},
	}
	// 同一组节点、不同枚举顺序：指纹作缓存键，必须序无关。
	shuffled := []AxInfo{a[2], a[0], a[1]}

	fp1 := PageFingerprint(a)
	fp2 := PageFingerprint(shuffled)
	if fp1 == "" {
		t.Fatal("非空输入得到空指纹")
	}
	if fp1 != fp2 {
		t.Errorf("同一结构不同顺序指纹不一致: %s vs %s", fp1, fp2)
	}
	if fp1 != PageFingerprint(a) {
		t.Error("同一输入重复计算指纹不一致")
	}

	changed := []AxInfo{a[0], a[1], {Ref: 3, Role: "heading", Name: "空结果"}}
	if PageFingerprint(changed) == fp1 {
		t.Error("不同内容得到相同指纹，漂移检测失效")
	}

	if got := PageFingerprint(nil); got != "" {
		t.Errorf("空输入指纹 = %q, want 空串", got)
	}
}
