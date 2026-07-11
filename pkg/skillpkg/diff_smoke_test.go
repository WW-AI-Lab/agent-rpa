package skillpkg

// 冒烟测试（任务 3.1/3.2 完成标准的最小自验）：
// 基于 testdata/blueprint-example.json 构造变体，覆盖 spec 四个关键场景。
// 完整覆盖（各 change 类型、边界档位、错误消息细节）属 Wave 3 测试任务。

import (
	"strings"
	"testing"
)

// loadExamplePkg 每次调用独立 Parse，返回可自由修改的深拷贝。
func loadExamplePkg(t *testing.T) *SkillPackage {
	t.Helper()
	pkg, err := Parse(readTestdata(t, "blueprint-example.json"))
	if err != nil {
		t.Fatalf("parse blueprint example: %v", err)
	}
	return pkg
}

// spec 场景：自愈回写产生 patch 版本（rank 重排 + heal_history 条目 → 接受）。
func TestDiffRankReorderPatchAccepted(t *testing.T) {
	// prev = 1.0.0：n2 的 css 定位器 rank 高于 ax（自愈前形态）。
	prev := loadExamplePkg(t)
	prev.Manifest.Version = "1.0.0"
	n2 := prev.ActionGraph.Nodes["n2"]
	n2.TargetLocators[0].Rank = 0.5 // ax
	n2.TargetLocators[1].Rank = 0.9 // css
	prev.ActionGraph.Nodes["n2"] = n2

	// next = testdata 原样：1.0.1，ax 提到 css 之前，heal_history 含 "1.0.0 -> 1.0.1"。
	next := loadExamplePkg(t)

	diff := ComputeDiff(prev, next)
	if len(diff.Added) != 0 || len(diff.Removed) != 0 || len(diff.Modified) != 1 {
		t.Fatalf("want exactly one modified node, got %+v", diff)
	}
	mod := diff.Modified[0]
	if mod.NodeID != "n2" || mod.ArgsChanged || len(mod.AssertionChanges) != 0 {
		t.Fatalf("want n2 with only locator changes, got %+v", mod)
	}
	if len(mod.LocatorChanges) != 2 {
		t.Fatalf("want 2 rank changes, got %+v", mod.LocatorChanges)
	}
	for _, lc := range mod.LocatorChanges {
		if lc.Change != LocatorRankChanged || lc.OldRank == nil || lc.NewRank == nil {
			t.Fatalf("want rank_changed with ranks filled, got %+v", lc)
		}
	}
	if got := RequiredBump(prev, next, diff); got != BumpPatch {
		t.Fatalf("RequiredBump = %s, want patch", got)
	}
	if err := CheckVersionIncrement(prev, next, diff); err != nil {
		t.Fatalf("patch with heal_history should pass: %v", err)
	}
}

// spec 场景：新增节点 → 至少 minor；首版 diff 为空。
func TestDiffAddedNodeRequiresMinor(t *testing.T) {
	prev := loadExamplePkg(t)
	next := loadExamplePkg(t)
	next.Manifest.Version = "1.1.0"
	next.ActionGraph.Nodes["n9"] = Node{
		Type: NodeWait, Intent: "等待新面板", Next: "done",
		Assertions: []Assertion{{Kind: AssertElementVisible, Expr: "role=dialog"}},
	}

	diff := ComputeDiff(prev, next)
	if len(diff.Added) != 1 || diff.Added[0] != "n9" || len(diff.Removed) != 0 {
		t.Fatalf("want added=[n9], got %+v", diff)
	}
	if got := RequiredBump(prev, next, diff); got != BumpMinor {
		t.Fatalf("RequiredBump = %s, want minor", got)
	}
	if err := CheckVersionIncrement(prev, next, diff); err != nil {
		t.Fatalf("minor bump for added node should pass: %v", err)
	}

	if first := ComputeDiff(nil, next); !first.Empty() {
		t.Fatalf("first version diff must be empty, got %+v", first)
	}
}

// spec 场景：output_schema 结构变化但仅 bump minor → 拒绝并指明要求 major。
func TestSemverOutputSchemaChangeRequiresMajor(t *testing.T) {
	prev := loadExamplePkg(t) // 1.0.1
	next := loadExamplePkg(t)
	next.Manifest.Version = "1.1.0"
	next.IO.OutputSchema["total"] = "number"

	diff := ComputeDiff(prev, next)
	if got := RequiredBump(prev, next, diff); got != BumpMajor {
		t.Fatalf("RequiredBump = %s, want major", got)
	}
	err := CheckVersionIncrement(prev, next, diff)
	if err == nil || !strings.Contains(err.Error(), "major") {
		t.Fatalf("want rejection mentioning major, got %v", err)
	}
}

// spec 场景：版本号回退被拒绝；附带 CompareVersions/ClassifyBump 基本语义。
func TestSemverRegressionRejected(t *testing.T) {
	prev := loadExamplePkg(t)
	prev.Manifest.Version = "1.2.0"
	next := loadExamplePkg(t)
	next.Manifest.Version = "1.1.5"

	if err := CheckVersionIncrement(prev, next, ComputeDiff(prev, next)); err == nil {
		t.Fatal("version regression must be rejected")
	}

	if got := CompareVersions("1.2.0", "1.1.5"); got != 1 {
		t.Fatalf("CompareVersions(1.2.0, 1.1.5) = %d, want 1", got)
	}
	if got := CompareVersions("1.0.1", "1.0.1"); got != 0 {
		t.Fatalf("CompareVersions equal = %d, want 0", got)
	}
	if kind, ok := ClassifyBump("1.2.0", "2.0.0"); !ok || kind != BumpMajor {
		t.Fatalf("ClassifyBump(1.2.0, 2.0.0) = %s/%v, want major/true", kind, ok)
	}
	if kind, ok := ClassifyBump("1.2.0", "1.1.5"); ok || kind != BumpNone {
		t.Fatalf("ClassifyBump regression = %s/%v, want none/false", kind, ok)
	}
}
