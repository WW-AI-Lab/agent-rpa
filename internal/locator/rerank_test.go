package locator

import (
	"errors"
	"testing"

	"github.com/WW-AI-Lab/Agent-RPA/pkg/skillpkg"
)

// rrLoc 构造测试定位器，压缩用例噪音。
func rrLoc(kind skillpkg.LocatorKind, value string, rank float64) skillpkg.Locator {
	return skillpkg.Locator{Kind: kind, Value: value, Rank: rank}
}

// rrMustRerank 执行 Rerank 并把意外错误变为测试失败。
func rrMustRerank(t *testing.T, locs []skillpkg.Locator, stats map[LocatorKey]Stats) []skillpkg.Locator {
	t.Helper()
	out, err := Rerank(locs, stats)
	if err != nil {
		t.Fatalf("Rerank 意外失败: %v", err)
	}
	return out
}

// rrAssertEqual 逐字段比对两个定位器序列（Locator 全字段为可比较值类型）。
func rrAssertEqual(t *testing.T, got, want []skillpkg.Locator, label string) {
	t.Helper()
	if len(got) != len(want) {
		t.Fatalf("%s: 长度 %d, want %d", label, len(got), len(want))
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("%s: 第 %d 项 = %+v, want %+v", label, i, got[i], want[i])
		}
	}
}

// TestRerankPromotesHighHit 覆盖 spec「高命中定位器获得提升建议」scenario：
// css 10 次全 miss、attr 10 次全命中，重排后 attr 高于 css 且均 ∈ [0,1]。
func TestRerankPromotesHighHit(t *testing.T) {
	locs := []skillpkg.Locator{
		rrLoc(skillpkg.LocatorCSS, "button[type=submit]", 0.7),
		rrLoc(skillpkg.LocatorAttr, "[data-testid=submit]", 0.9),
	}
	stats := map[LocatorKey]Stats{
		{Kind: skillpkg.LocatorCSS, Value: "button[type=submit]"}:   {Hits: 0, Attempts: 10},
		{Kind: skillpkg.LocatorAttr, Value: "[data-testid=submit]"}: {Hits: 10, Attempts: 10},
	}
	out := rrMustRerank(t, locs, stats)

	ranks := map[skillpkg.LocatorKind]float64{}
	for _, l := range out {
		ranks[l.Kind] = l.Rank
		if l.Rank < 0 || l.Rank > 1 {
			t.Errorf("重排后 %s rank = %v 越界 [0,1]", l.Kind, l.Rank)
		}
	}
	if !(ranks[skillpkg.LocatorAttr] > ranks[skillpkg.LocatorCSS]) {
		t.Errorf("attr rank %v 必须高于 css rank %v", ranks[skillpkg.LocatorAttr], ranks[skillpkg.LocatorCSS])
	}
	if out[0].Kind != skillpkg.LocatorAttr {
		t.Errorf("全序首位 = %s, want attr（韧性最高候选在前）", out[0].Kind)
	}
}

// TestRerankDeterministicReproducible 覆盖 spec「重排确定性可复现」scenario：
// 同一束 + 同一统计快照连续多次执行，输出逐字段一致（≥3 次）。
func TestRerankDeterministicReproducible(t *testing.T) {
	locs := []skillpkg.Locator{
		rrLoc(skillpkg.LocatorAX, "role=button,name~=提交", 1.0),
		rrLoc(skillpkg.LocatorAttr, "[data-testid=submit]", 0.9),
		rrLoc(skillpkg.LocatorCSS, "button[type=submit]", 0.7),
		rrLoc(skillpkg.LocatorText, "提交", 0.5),
	}
	stats := map[LocatorKey]Stats{
		{Kind: skillpkg.LocatorAX, Value: "role=button,name~=提交"}:   {Hits: 3, Attempts: 10},
		{Kind: skillpkg.LocatorAttr, Value: "[data-testid=submit]"}: {Hits: 9, Attempts: 10},
		{Kind: skillpkg.LocatorText, Value: "提交"}:                   {Hits: 5, Attempts: 7},
	}
	first := rrMustRerank(t, locs, stats)
	for i := 2; i <= 4; i++ {
		rrAssertEqual(t, rrMustRerank(t, locs, stats), first, "第 "+string(rune('0'+i))+" 次输出")
	}
}

// TestRerankNoStatsKeepsRank 覆盖 spec「无统计时保持现有 rank」scenario：
// 全部定位器无统计样本（无条目或 Attempts==0 同义）→ 输出逐字段等于输入
// （输入已按 rank 降序给出，无证据不重排也不重序）。
func TestRerankNoStatsKeepsRank(t *testing.T) {
	locs := []skillpkg.Locator{
		rrLoc(skillpkg.LocatorAX, "role=combobox,name~=搜索", 1.0),
		rrLoc(skillpkg.LocatorAttr, "[data-testid=search]", 0.9),
		rrLoc(skillpkg.LocatorCSS, "#search-input", 0.7),
		rrLoc(skillpkg.LocatorVisual, "anchor:search-box", 0.5),
	}
	stats := map[LocatorKey]Stats{
		// Attempts==0 的条目与无条目同义：零样本不是证据。
		{Kind: skillpkg.LocatorCSS, Value: "#search-input"}: {Hits: 0, Attempts: 0},
	}
	out := rrMustRerank(t, locs, stats)
	rrAssertEqual(t, out, locs, "无统计输出")
}

// TestRerankNoSideEffects 覆盖 spec「重排建议不直接生效」scenario 的
// 机器可验证半边：Rerank 是纯函数，绝不修改输入束与 stats 快照，
// 且签名无任何存储/registry 通道可回写。另一半边（注册表无新版本、
// 后续回放仍按包内静态 rank）由 6.2 回放守护测试在 M1
// replay-interpreter 落地后覆盖。
func TestRerankNoSideEffects(t *testing.T) {
	locs := []skillpkg.Locator{
		rrLoc(skillpkg.LocatorCSS, "button[type=submit]", 0.7),
		rrLoc(skillpkg.LocatorAttr, "[data-testid=submit]", 0.9),
	}
	stats := map[LocatorKey]Stats{
		{Kind: skillpkg.LocatorAttr, Value: "[data-testid=submit]"}: {Hits: 10, Attempts: 10},
	}

	locsBefore := make([]skillpkg.Locator, len(locs))
	copy(locsBefore, locs)
	statsBefore := make(map[LocatorKey]Stats, len(stats))
	for k, v := range stats {
		statsBefore[k] = v
	}

	out := rrMustRerank(t, locs, stats)

	rrAssertEqual(t, locs, locsBefore, "输入束")
	if len(stats) != len(statsBefore) {
		t.Fatalf("stats 条目数被修改: %d, want %d", len(stats), len(statsBefore))
	}
	for k, v := range statsBefore {
		if stats[k] != v {
			t.Errorf("stats[%+v] 被修改: %+v, want %+v", k, stats[k], v)
		}
	}
	// 输出必须是独立切片：改写输出不得穿透到输入。
	if len(out) > 0 {
		out[0].Rank = -1
		rrAssertEqual(t, locs, locsBefore, "改写输出后的输入束")
	}
}

// TestRerankBoundedAtStatsEdges 覆盖任务 6.5 的边界统计：
// Stats{0,WindowSize} 与 Stats{WindowSize,WindowSize} 下输出 rank 全部 ∈ [0,1]。
func TestRerankBoundedAtStatsEdges(t *testing.T) {
	for _, edge := range []Stats{
		{Hits: 0, Attempts: WindowSize},
		{Hits: WindowSize, Attempts: WindowSize},
	} {
		locs := make([]skillpkg.Locator, 0, len(AllKinds))
		stats := map[LocatorKey]Stats{}
		for _, k := range AllKinds {
			v := "loc-" + string(k)
			locs = append(locs, rrLoc(k, v, mustPrior(t, k)))
			stats[LocatorKey{Kind: k, Value: v}] = edge
		}
		for _, l := range rrMustRerank(t, locs, stats) {
			if l.Rank < 0 || l.Rank > 1 {
				t.Errorf("边界统计 %+v: %s rank = %v 越界 [0,1]", edge, l.Kind, l.Rank)
			}
		}
	}
}

// TestRerankTieBreakKindOrder 覆盖任务 6.5 并列决胜：css 与 xpath 先验同档、
// 统计相同 ⇒ 重算后 rank 位级相等，输出必须按 kind 梯度序（css 在 xpath 前）。
func TestRerankTieBreakKindOrder(t *testing.T) {
	same := Stats{Hits: 6, Attempts: 10}
	locs := []skillpkg.Locator{
		rrLoc(skillpkg.LocatorXPath, "//button[@type='submit']", 0.7),
		rrLoc(skillpkg.LocatorCSS, "button[type=submit]", 0.7),
	}
	stats := map[LocatorKey]Stats{
		{Kind: skillpkg.LocatorXPath, Value: "//button[@type='submit']"}: same,
		{Kind: skillpkg.LocatorCSS, Value: "button[type=submit]"}:        same,
	}
	out := rrMustRerank(t, locs, stats)
	if out[0].Rank != out[1].Rank {
		t.Fatalf("同先验同统计的重算 rank 必须相等: %v vs %v（否则未构成并列用例）", out[0].Rank, out[1].Rank)
	}
	if out[0].Kind != skillpkg.LocatorCSS || out[1].Kind != skillpkg.LocatorXPath {
		t.Errorf("并列决胜必须按 kind 梯度序: got [%s, %s], want [css, xpath]", out[0].Kind, out[1].Kind)
	}
}

// TestRerankTieBreakValueOrder 覆盖任务 6.5 并列决胜：同 kind 同 rank 时
// 按 value 字典序升序决胜。
func TestRerankTieBreakValueOrder(t *testing.T) {
	same := Stats{Hits: 4, Attempts: 8}
	locs := []skillpkg.Locator{
		rrLoc(skillpkg.LocatorCSS, "div.b > button", 0.7),
		rrLoc(skillpkg.LocatorCSS, "div.a > button", 0.7),
	}
	stats := map[LocatorKey]Stats{
		{Kind: skillpkg.LocatorCSS, Value: "div.b > button"}: same,
		{Kind: skillpkg.LocatorCSS, Value: "div.a > button"}: same,
	}
	out := rrMustRerank(t, locs, stats)
	if out[0].Value != "div.a > button" || out[1].Value != "div.b > button" {
		t.Errorf("同 kind 并列必须按 value 字典序: got [%q, %q]", out[0].Value, out[1].Value)
	}
}

// TestRerankOrderIndependentOfInput 守护全序确定性：两种输入排列
// 产出同一输出序列（排序结果只由内容决定，与到达序无关）。
func TestRerankOrderIndependentOfInput(t *testing.T) {
	base := []skillpkg.Locator{
		rrLoc(skillpkg.LocatorText, "搜索", 0.5),
		rrLoc(skillpkg.LocatorAX, "role=combobox,name~=搜索", 1.0),
		rrLoc(skillpkg.LocatorCSS, "#search", 0.7),
		rrLoc(skillpkg.LocatorAttr, "[data-testid=search]", 0.9),
	}
	reversed := make([]skillpkg.Locator, len(base))
	for i, l := range base {
		reversed[len(base)-1-i] = l
	}
	stats := map[LocatorKey]Stats{
		{Kind: skillpkg.LocatorAX, Value: "role=combobox,name~=搜索"}: {Hits: 2, Attempts: 10},
		{Kind: skillpkg.LocatorAttr, Value: "[data-testid=search]"}: {Hits: 10, Attempts: 10},
		{Kind: skillpkg.LocatorText, Value: "搜索"}:                   {Hits: 7, Attempts: 10},
	}
	rrAssertEqual(t, rrMustRerank(t, reversed, stats), rrMustRerank(t, base, stats), "乱序输入输出")
}

// TestRerankUnknownKindWithStats 守护未知 kind 语义：有统计需要重算但
// 先验缺失 ⇒ 返回 *UnknownKindError（静默跳过会让建议悄悄失真）。
func TestRerankUnknownKindWithStats(t *testing.T) {
	locs := []skillpkg.Locator{rrLoc(skillpkg.LocatorKind("magic"), "abracadabra", 0.4)}
	stats := map[LocatorKey]Stats{
		{Kind: skillpkg.LocatorKind("magic"), Value: "abracadabra"}: {Hits: 3, Attempts: 5},
	}
	_, err := Rerank(locs, stats)
	var uk *UnknownKindError
	if !errors.As(err, &uk) {
		t.Fatalf("err = %v, want *UnknownKindError", err)
	}
	if uk.Kind != skillpkg.LocatorKind("magic") {
		t.Errorf("UnknownKindError.Kind = %q, want %q", uk.Kind, "magic")
	}
}

// TestRerankUnknownKindWithoutStats 守护未知 kind 语义的另一半：
// 无统计不重算就不需要先验，保持原样（剔除会丢失束内既有候选）。
func TestRerankUnknownKindWithoutStats(t *testing.T) {
	unknown := rrLoc(skillpkg.LocatorKind("magic"), "abracadabra", 0.4)
	locs := []skillpkg.Locator{
		rrLoc(skillpkg.LocatorAX, "role=button", 1.0),
		unknown,
	}
	out := rrMustRerank(t, locs, nil)
	rrAssertEqual(t, out, locs, "含未知 kind 的无统计输出")
}
