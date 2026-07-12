// locators_test.go 覆盖任务 5.3 与 spec「③ 每交互节点生成 ≥2 种定位器并按
// 韧性排序」两个 scenario。
package crystallizer

import (
	"errors"
	"testing"

	"github.com/WW-AI-Lab/Agent-RPA/internal/recorder"
	"github.com/WW-AI-Lab/Agent-RPA/pkg/skillpkg"
)

// scenario「交互节点固化多定位器且排序」：ax+css 候选 → ≥2 项且 ax rank 高于 css。
func TestLocators_MultiKindRankedByResilience(t *testing.T) {
	res, err := New(Options{}).Crystallize(t.Context(), searchMeta(), searchTrace())
	if err != nil {
		t.Fatalf("Crystallize 失败: %v", err)
	}
	locs := res.Package.ActionGraph.Nodes["s3"].TargetLocators
	if len(locs) < 2 {
		t.Fatalf("s3 target_locators = %d 项, want ≥2", len(locs))
	}
	var axRank, cssRank float64
	for _, l := range locs {
		switch l.Kind {
		case skillpkg.LocatorAX:
			axRank = l.Rank
		case skillpkg.LocatorCSS:
			cssRank = l.Rank
		}
	}
	if axRank <= cssRank {
		t.Errorf("ax rank (%v) 应高于 css rank (%v)", axRank, cssRank)
	}
	// 排序确定性：rank 降序 → 首位必是 ax。
	if locs[0].Kind != skillpkg.LocatorAX {
		t.Errorf("首位定位器 kind = %q, want ax（rank 降序）", locs[0].Kind)
	}
}

// scenario「定位器不足节点被标记」：不同 kind < 2 或录制期 insufficient 标记
// → *InsufficientLocatorsError，Steps 按轨迹顺序。
func TestLocators_InsufficientCollected(t *testing.T) {
	entries := searchTrace()
	// s2 只留一种 kind；s3 保留两种但录制期已标 insufficient。
	entries[1].Locators = []recorder.LocatorCandidate{
		{Kind: skillpkg.LocatorCSS, Value: "#search-input"},
	}
	entries[2].InsufficientLocators = true

	res, err := New(Options{}).Crystallize(t.Context(), searchMeta(), entries)
	var ins *InsufficientLocatorsError
	if !errors.As(err, &ins) {
		t.Fatalf("err = %v, want *InsufficientLocatorsError", err)
	}
	if res != nil {
		t.Fatalf("定位器不足时不得产出 Result")
	}
	want := []string{"s2", "s3"}
	if len(ins.Steps) != len(want) {
		t.Fatalf("Steps = %v, want %v", ins.Steps, want)
	}
	for i := range want {
		if ins.Steps[i] != want[i] {
			t.Errorf("Steps[%d] = %q, want %q（按轨迹顺序）", i, ins.Steps[i], want[i])
		}
	}
}

// 同 kind 重复候选去重后不同 kind 仍 <2 → 同样判不足（不静默产出脆弱节点）。
func TestLocators_DuplicateKindsDoNotCount(t *testing.T) {
	entries := searchTrace()
	entries[1].Locators = []recorder.LocatorCandidate{
		{Kind: skillpkg.LocatorCSS, Value: "#a"},
		{Kind: skillpkg.LocatorCSS, Value: "#b"},
		{Kind: skillpkg.LocatorCSS, Value: "#a"}, // 完全重复
	}
	_, err := New(Options{}).Crystallize(t.Context(), searchMeta(), entries)
	var ins *InsufficientLocatorsError
	if !errors.As(err, &ins) {
		t.Fatalf("err = %v, want *InsufficientLocatorsError", err)
	}
	if len(ins.Steps) != 1 || ins.Steps[0] != "s2" {
		t.Errorf("Steps = %v, want [s2]", ins.Steps)
	}
}

// hardenLocators 的韧性梯度与三级排序（白盒锚点）。
func TestHardenLocators_RankGradientAndOrder(t *testing.T) {
	locs := hardenLocators([]recorder.LocatorCandidate{
		{Kind: skillpkg.LocatorText, Value: "提交"},
		{Kind: skillpkg.LocatorXPath, Value: "//button"},
		{Kind: skillpkg.LocatorCSS, Value: "#submit"},
		{Kind: skillpkg.LocatorAttr, Value: "data-testid=submit"},
		{Kind: skillpkg.LocatorAX, Value: "role=button"},
		{Kind: skillpkg.LocatorVisual, Value: "anchor.png"},
	})
	wantKinds := []skillpkg.LocatorKind{
		skillpkg.LocatorAX,     // 1.0
		skillpkg.LocatorAttr,   // 0.9
		skillpkg.LocatorCSS,    // 0.7，kind 字典序 css < xpath
		skillpkg.LocatorXPath,  // 0.7
		skillpkg.LocatorText,   // 0.5，kind 字典序 text < visual
		skillpkg.LocatorVisual, // 0.5
	}
	if len(locs) != len(wantKinds) {
		t.Fatalf("固化定位器 %d 项, want %d", len(locs), len(wantKinds))
	}
	for i, k := range wantKinds {
		if locs[i].Kind != k {
			t.Errorf("locs[%d].Kind = %q, want %q", i, locs[i].Kind, k)
		}
	}
	if locs[0].Rank < locs[1].Rank || locs[1].Rank <= locs[2].Rank || locs[3].Rank <= locs[4].Rank {
		t.Errorf("韧性梯度 ax ≥ attr > css/xpath > visual/text 不成立: %+v", locs)
	}
}
