package skillpkg

// 任务 3.3：diff/semver 单测。
// 基于 testdata/valid/full-featured.json（version 1.1.1）构造版本对，
// 逐条覆盖 skill-registry spec 的「semver 版本递增规则」与「节点级结构化 diff」场景。

import (
	"strings"
	"testing"
)

// loadFullFeaturedPkg 每次独立 Parse，返回可自由修改的深拷贝。
func loadFullFeaturedPkg(t *testing.T) *SkillPackage {
	t.Helper()
	pkg, err := Parse(readTestdata(t, "valid/full-featured.json"))
	if err != nil {
		t.Fatalf("parse full-featured: %v", err)
	}
	return pkg
}

// rerankN2 把 n2 的 ax/css 定位器 rank 互换档位（自愈回写形态的最小变化）。
func rerankN2(t *testing.T, pkg *SkillPackage) {
	t.Helper()
	n2, ok := pkg.ActionGraph.Nodes["n2"]
	if !ok || len(n2.TargetLocators) != 2 {
		t.Fatalf("full-featured n2 shape unexpected: %+v", n2)
	}
	n2.TargetLocators[0].Rank = 0.4  // ax: 0.9 → 0.4
	n2.TargetLocators[1].Rank = 0.95 // css: 0.6 → 0.95
	pkg.ActionGraph.Nodes["n2"] = n2
}

// spec 场景：定位器重排的 diff——只含一条 modify（n2），定位器变化体现 rank
// 重排（Old/NewRank 正确），断言变化为空；RequiredBump == patch。
func TestDiffLocatorRankReorder(t *testing.T) {
	prev := loadFullFeaturedPkg(t)
	next := loadFullFeaturedPkg(t)
	next.Manifest.Version = "1.1.2"
	rerankN2(t, next)

	diff := ComputeDiff(prev, next)
	if len(diff.Added) != 0 || len(diff.Removed) != 0 {
		t.Fatalf("rank reorder must not add/remove nodes, got %+v", diff)
	}
	if len(diff.Modified) != 1 {
		t.Fatalf("want exactly one modified node, got %+v", diff.Modified)
	}
	mod := diff.Modified[0]
	if mod.NodeID != "n2" {
		t.Fatalf("modified node = %q, want n2", mod.NodeID)
	}
	if len(mod.AssertionChanges) != 0 || mod.ArgsChanged {
		t.Fatalf("want empty assertion changes and args unchanged, got %+v", mod)
	}
	if len(mod.LocatorChanges) != 2 {
		t.Fatalf("want 2 locator changes, got %+v", mod.LocatorChanges)
	}
	// 输出确定有序：rank_changed 内按 kind 升序（ax < css）。
	wantRanks := []struct {
		kind     LocatorKind
		old, new float64
	}{
		{LocatorAX, 0.9, 0.4},
		{LocatorCSS, 0.6, 0.95},
	}
	for i, w := range wantRanks {
		lc := mod.LocatorChanges[i]
		if lc.Change != LocatorRankChanged || lc.Kind != w.kind {
			t.Fatalf("locator change %d = %+v, want rank_changed %s", i, lc, w.kind)
		}
		if lc.OldRank == nil || lc.NewRank == nil || *lc.OldRank != w.old || *lc.NewRank != w.new {
			t.Errorf("locator change %d ranks: old=%v new=%v, want old=%v new=%v",
				i, lc.OldRank, lc.NewRank, w.old, w.new)
		}
	}

	if got := RequiredBump(prev, next, diff); got != BumpPatch {
		t.Errorf("RequiredBump = %s, want patch", got)
	}
}

// spec 场景：自愈回写产生 patch 版本——rank 重排 + heal_history 新条目 →
// CheckVersionIncrement 通过；缺 heal_history 条目 → 拒绝。
func TestSemverPatchRequiresHealHistory(t *testing.T) {
	prev := loadFullFeaturedPkg(t) // 1.1.1
	next := loadFullFeaturedPkg(t)
	next.Manifest.Version = "1.1.2"
	rerankN2(t, next)

	diff := ComputeDiff(prev, next)

	// 缺 heal_history 新条目（原有条目指向 1.1.1，不算数）→ 拒绝。
	if err := CheckVersionIncrement(prev, next, diff); err == nil {
		t.Fatal("patch bump without heal_history entry must be rejected")
	} else if !strings.Contains(err.Error(), "heal_history") {
		t.Errorf("rejection should mention heal_history, got: %v", err)
	}

	// 附带指向新版本的 heal_history 条目 → 通过。
	next.Provenance.HealHistory = append(next.Provenance.HealHistory, HealRecord{
		At: "2026-07-11T10:00:00Z", Step: "n2", Level: "L1",
		Change: "swap ax/css locator ranks", Version: "1.1.1 -> 1.1.2",
	})
	if err := CheckVersionIncrement(prev, next, diff); err != nil {
		t.Errorf("patch bump with heal_history entry should pass: %v", err)
	}
}

// spec 场景：节点增删的 diff——新增 n13、移除 n12 → Added/Removed 精确；
// RequiredBump == minor；bump patch → 拒绝，bump minor → 通过。
func TestDiffNodeAddRemoveRequiresMinor(t *testing.T) {
	prev := loadFullFeaturedPkg(t) // 1.1.1
	next := loadFullFeaturedPkg(t)
	delete(next.ActionGraph.Nodes, "n12")
	next.ActionGraph.Nodes["n13"] = Node{
		Type: NodeWait, Intent: "等待结果面板稳定", Next: "done",
		Args:       &NodeArgs{Condition: strPtr("element_visible:role=main")},
		Assertions: []Assertion{{Kind: AssertElementVisible, Expr: "role=main"}},
	}

	diff := ComputeDiff(prev, next)
	if len(diff.Added) != 1 || diff.Added[0] != "n13" {
		t.Fatalf("Added = %v, want [n13]", diff.Added)
	}
	if len(diff.Removed) != 1 || diff.Removed[0] != "n12" {
		t.Fatalf("Removed = %v, want [n12]", diff.Removed)
	}
	if got := RequiredBump(prev, next, diff); got != BumpMinor {
		t.Fatalf("RequiredBump = %s, want minor", got)
	}

	next.Manifest.Version = "1.1.2" // patch，不足 minor
	if err := CheckVersionIncrement(prev, next, diff); err == nil {
		t.Error("patch bump for node add/remove must be rejected")
	} else if !strings.Contains(err.Error(), "minor") {
		t.Errorf("rejection should mention required minor, got: %v", err)
	}

	next.Manifest.Version = "1.2.0" // minor → 通过
	if err := CheckVersionIncrement(prev, next, diff); err != nil {
		t.Errorf("minor bump for node add/remove should pass: %v", err)
	}
}

// spec 场景：输出 schema 变化要求 major 递增——仅 bump minor → 拒绝且消息含 major。
func TestSemverOutputSchemaChangeForcesMajor(t *testing.T) {
	prev := loadFullFeaturedPkg(t) // 1.1.1
	next := loadFullFeaturedPkg(t)
	next.Manifest.Version = "1.2.0"
	next.IO.OutputSchema["total"] = "number"

	diff := ComputeDiff(prev, next)
	if got := RequiredBump(prev, next, diff); got != BumpMajor {
		t.Fatalf("RequiredBump = %s, want major", got)
	}
	err := CheckVersionIncrement(prev, next, diff)
	if err == nil {
		t.Fatal("minor bump for output_schema change must be rejected")
	}
	if !strings.Contains(err.Error(), "major") {
		t.Errorf("rejection must mention major, got: %v", err)
	}

	next.Manifest.Version = "2.0.0"
	if err := CheckVersionIncrement(prev, next, diff); err != nil {
		t.Errorf("major bump for output_schema change should pass: %v", err)
	}
}

// spec：major 递增对应必填输入变化——新增必填输入、可选改必填均要求 major；
// 对照组：新增可选输入只要求 minor（向后兼容新增）。
func TestSemverRequiredInputChangesForceMajor(t *testing.T) {
	t.Run("新增必填输入", func(t *testing.T) {
		prev := loadFullFeaturedPkg(t)
		next := loadFullFeaturedPkg(t)
		next.IO.Inputs["city"] = InputSpec{Type: "string", Required: true}
		if got := RequiredBump(prev, next, ComputeDiff(prev, next)); got != BumpMajor {
			t.Errorf("RequiredBump = %s, want major", got)
		}
	})

	t.Run("可选改必填", func(t *testing.T) {
		prev := loadFullFeaturedPkg(t)
		next := loadFullFeaturedPkg(t)
		topN := next.IO.Inputs["topN"] // full-featured 中为可选
		topN.Required = true
		topN.Default = nil
		next.IO.Inputs["topN"] = topN
		if got := RequiredBump(prev, next, ComputeDiff(prev, next)); got != BumpMajor {
			t.Errorf("RequiredBump = %s, want major", got)
		}
	})

	t.Run("新增可选输入仅需minor", func(t *testing.T) {
		prev := loadFullFeaturedPkg(t)
		next := loadFullFeaturedPkg(t)
		next.IO.Inputs["locale"] = InputSpec{Type: "string", Required: false, Default: "zh-CN"}
		if got := RequiredBump(prev, next, ComputeDiff(prev, next)); got != BumpMinor {
			t.Errorf("RequiredBump = %s, want minor", got)
		}
	})
}

// spec 场景：版本号回退被拒绝；版本号相等同样拒绝（必须严格递增）。
func TestSemverRegressionAndEqualRejected(t *testing.T) {
	prev := loadFullFeaturedPkg(t)
	prev.Manifest.Version = "1.2.0"

	for _, ver := range []string{"1.1.5", "1.2.0"} {
		next := loadFullFeaturedPkg(t)
		next.Manifest.Version = ver
		if err := CheckVersionIncrement(prev, next, ComputeDiff(prev, next)); err == nil {
			t.Errorf("version %s over 1.2.0 must be rejected (strict increase)", ver)
		}
	}
}

// spec 场景：首个版本的 diff_from_prev 为空——prev 为 nil 时 ComputeDiff 返回
// 空 diff，CheckVersionIncrement 无递增约束（合法 semver 即通过）。
func TestFirstVersionEmptyDiffAndNoIncrementConstraint(t *testing.T) {
	next := loadFullFeaturedPkg(t)

	diff := ComputeDiff(nil, next)
	if !diff.Empty() {
		t.Fatalf("first version diff must be empty, got %+v", diff)
	}
	if err := CheckVersionIncrement(nil, next, diff); err != nil {
		t.Errorf("first version should pass without increment constraint: %v", err)
	}
	if got := RequiredBump(nil, next, diff); got != BumpNone {
		t.Errorf("RequiredBump(nil, ...) = %s, want none", got)
	}
}

// CompareVersions 数值语义（非字典序）：1.10.0 > 1.9.0。
func TestCompareVersionsNumericSemantics(t *testing.T) {
	cases := []struct {
		a, b string
		want int
	}{
		{"1.10.0", "1.9.0", 1},
		{"1.9.0", "1.10.0", -1},
		{"2.0.0", "1.99.99", 1},
		{"1.0.10", "1.0.9", 1},
		{"1.0.1", "1.0.1", 0},
	}
	for _, c := range cases {
		if got := CompareVersions(c.a, c.b); got != c.want {
			t.Errorf("CompareVersions(%s, %s) = %d, want %d", c.a, c.b, got, c.want)
		}
	}
}

// ClassifyBump 各档位：major / minor / patch / 回退与相等返回 none,false。
func TestClassifyBumpAllTiers(t *testing.T) {
	cases := []struct {
		prev, next string
		wantKind   BumpKind
		wantOK     bool
	}{
		{"1.0.0", "2.0.0", BumpMajor, true},
		{"1.9.9", "2.0.0", BumpMajor, true},
		{"1.0.5", "1.1.0", BumpMinor, true},
		{"1.9.0", "1.10.0", BumpMinor, true},
		{"1.0.0", "1.0.1", BumpPatch, true},
		{"1.2.0", "1.2.0", BumpNone, false},
		{"1.2.0", "1.1.5", BumpNone, false},
	}
	for _, c := range cases {
		kind, ok := ClassifyBump(c.prev, c.next)
		if kind != c.wantKind || ok != c.wantOK {
			t.Errorf("ClassifyBump(%s, %s) = %s/%v, want %s/%v",
				c.prev, c.next, kind, ok, c.wantKind, c.wantOK)
		}
	}
}

func strPtr(s string) *string { return &s }
