package locator_test

// plan_test.go 覆盖任务 4.1/4.2 与 6.6 的契约闭环（design D6）：
// 计划 → 应用 → ComputeDiff 与计划一致 → RequiredBump == patch →
// 产物过 skillpkg.Validate；构造过程零回写（registry 版本数与状态不变）。
// 外部测试包：证明计划 API 可被 self-heal-tiered 直接消费。

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/WW-AI-Lab/Agent-RPA/internal/locator"
	"github.com/WW-AI-Lab/Agent-RPA/internal/registry"
	"github.com/WW-AI-Lab/Agent-RPA/pkg/skillpkg"
)

func planLoadPackage(t *testing.T) (*skillpkg.SkillPackage, []byte) {
	t.Helper()
	path := filepath.Join("..", "..", "pkg", "skillpkg", "testdata", "valid", "full-featured.json")
	doc, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read testdata: %v", err)
	}
	pkg, report := skillpkg.Validate(doc)
	if !report.Valid() {
		t.Fatalf("testdata 必须先过校验: %s", report.Error())
	}
	return pkg, doc
}

// planDiffFor 应用计划并计算 diff，返回目标节点的 LocatorChanges 与 bump。
func planDiffFor(t *testing.T, src, next *skillpkg.SkillPackage, nodeID string) ([]skillpkg.LocatorChange, skillpkg.BumpKind) {
	t.Helper()
	diff := skillpkg.ComputeDiff(src, next)
	if len(diff.Added) != 0 || len(diff.Removed) != 0 {
		t.Fatalf("定位器计划不得增删节点: %+v", diff)
	}
	var changes []skillpkg.LocatorChange
	for _, m := range diff.Modified {
		if m.ArgsChanged || len(m.AssertionChanges) != 0 {
			t.Fatalf("定位器计划不得触碰 args/断言: %+v", m)
		}
		if m.NodeID != nodeID {
			t.Fatalf("计划只声明节点 %s，diff 却波及 %s", nodeID, m.NodeID)
		}
		changes = m.LocatorChanges
	}
	return changes, skillpkg.RequiredBump(src, next, diff)
}

// TestPromotionPlanMatchesComputeDiff 覆盖 spec「PromotionPlan 与 ComputeDiff 一致」：
// 把 n2 命中的 css 定位器（原 rank 0.6，低于 ax 的 0.9）提升为最高优先级，
// 应用后 diff 的 LocatorChanges 与计划一致（仅 rank_changed）且 bump == patch。
func TestPromotionPlanMatchesComputeDiff(t *testing.T) {
	src, _ := planLoadPackage(t)
	plan, err := locator.BuildPromotionPlan(src, "n2",
		locator.LocatorKey{Kind: skillpkg.LocatorCSS, Value: "input#username"})
	if err != nil {
		t.Fatalf("BuildPromotionPlan: %v", err)
	}
	if len(plan.Changes) == 0 {
		t.Fatal("提升非最高优先级定位器必须产生 rank_changed")
	}
	for _, c := range plan.Changes {
		if c.Change != skillpkg.LocatorRankChanged {
			t.Errorf("PromotionPlan 只允许 rank_changed, got %q", c.Change)
		}
	}

	next, err := plan.Apply(src)
	if err != nil {
		t.Fatalf("Apply: %v", err)
	}
	gotChanges, bump := planDiffFor(t, src, next, "n2")
	if !reflect.DeepEqual(gotChanges, plan.Changes) {
		t.Errorf("diff LocatorChanges 与计划不一致:\n diff = %+v\n plan = %+v", gotChanges, plan.Changes)
	}
	if bump != skillpkg.BumpPatch {
		t.Errorf("RequiredBump = %s, want patch", bump)
	}

	// 提升生效：css 现在是节点内最高 rank，且全序无并列。
	node := next.ActionGraph.Nodes["n2"]
	seen := map[float64]bool{}
	for i, l := range node.TargetLocators {
		if l.Rank < 0 || l.Rank > 1 {
			t.Errorf("rank %v 越界 [0,1]", l.Rank)
		}
		if seen[l.Rank] {
			t.Errorf("阶梯重排后 rank 出现并列: %v", l.Rank)
		}
		seen[l.Rank] = true
		if i == 0 && (l.Kind != skillpkg.LocatorCSS || l.Value != "input#username") {
			t.Errorf("提升目标必须位列最高优先级, got (%s, %q)", l.Kind, l.Value)
		}
	}
}

// TestPromotionPlanDeterministic 守护重排确定性：同输入两次构造逐字段一致。
func TestPromotionPlanDeterministic(t *testing.T) {
	src, _ := planLoadPackage(t)
	key := locator.LocatorKey{Kind: skillpkg.LocatorVisual, Value: "anchor:magnifier-left-input"}
	p1, err1 := locator.BuildPromotionPlan(src, "n5", key)
	p2, err2 := locator.BuildPromotionPlan(src, "n5", key)
	if err1 != nil || err2 != nil {
		t.Fatalf("BuildPromotionPlan: %v / %v", err1, err2)
	}
	if !reflect.DeepEqual(p1, p2) {
		t.Errorf("同输入两次构造不一致:\n p1 = %+v\n p2 = %+v", p1, p2)
	}
}

// TestPromotionPlanRejectsMissingLocator 守护结构化拒绝：目标定位器不存在。
func TestPromotionPlanRejectsMissingLocator(t *testing.T) {
	src, _ := planLoadPackage(t)
	_, err := locator.BuildPromotionPlan(src, "n2",
		locator.LocatorKey{Kind: skillpkg.LocatorAttr, Value: "data-testid=nope"})
	var rejected *locator.PlanRejectedError
	if !errors.As(err, &rejected) {
		t.Fatalf("want *PlanRejectedError, got %v", err)
	}
}

// TestReplacementPlanAddRemoveMatchesDiff 覆盖 spec「ReplacementPlan 新增定位器
// 且 bump 为 patch」：n5 新增一个归一化 attr 定位器、移除失效 css 定位器，
// diff 的 added/removed 各一条且与计划一致，产物过校验。
func TestReplacementPlanAddRemoveMatchesDiff(t *testing.T) {
	src, _ := planLoadPackage(t)
	plan, err := locator.BuildReplacementPlan(src, "n5",
		[]skillpkg.Locator{{Kind: skillpkg.LocatorAttr, Value: "data-testid=search-box", Rank: 0.8}},
		[]locator.LocatorKey{{Kind: skillpkg.LocatorCSS, Value: "input#search"}})
	if err != nil {
		t.Fatalf("BuildReplacementPlan: %v", err)
	}

	next, err := plan.Apply(src)
	if err != nil {
		t.Fatalf("Apply: %v", err)
	}
	gotChanges, bump := planDiffFor(t, src, next, "n5")
	if !reflect.DeepEqual(gotChanges, plan.Changes) {
		t.Errorf("diff LocatorChanges 与计划不一致:\n diff = %+v\n plan = %+v", gotChanges, plan.Changes)
	}
	var added, removed int
	for _, c := range gotChanges {
		switch c.Change {
		case skillpkg.LocatorAdded:
			added++
		case skillpkg.LocatorRemoved:
			removed++
		default:
			t.Errorf("ReplacementPlan 不应产生 %q", c.Change)
		}
	}
	if added != 1 || removed != 1 {
		t.Errorf("added/removed = %d/%d, want 1/1", added, removed)
	}
	if bump != skillpkg.BumpPatch {
		t.Errorf("RequiredBump = %s, want patch", bump)
	}

	doc, err := json.Marshal(next)
	if err != nil {
		t.Fatalf("marshal next: %v", err)
	}
	if _, report := skillpkg.Validate(doc); !report.Valid() {
		t.Errorf("应用产物必须过 skill-package 校验: %s", report.Error())
	}
}

// TestReplacementPlanDefaultsRankToPrior 覆盖 spec「新增定位器按先验赋 rank」：
// 无可信 confidence（rank 未设）的 attr 定位器取 attr 梯度先验。
func TestReplacementPlanDefaultsRankToPrior(t *testing.T) {
	src, _ := planLoadPackage(t)
	plan, err := locator.BuildReplacementPlan(src, "n5",
		[]skillpkg.Locator{{Kind: skillpkg.LocatorAttr, Value: "data-testid=search-box"}}, nil)
	if err != nil {
		t.Fatalf("BuildReplacementPlan: %v", err)
	}
	prior, _ := locator.PriorRank(skillpkg.LocatorAttr)
	if len(plan.Add) != 1 || plan.Add[0].Rank != prior {
		t.Errorf("Add = %+v, want rank == attr 先验 %v", plan.Add, prior)
	}
}

// TestReplacementPlanRejectsSingleKind 覆盖 spec「破坏 ≥2 kind 约束的计划被拒绝」：
// n2 只有 ax + css 两种 kind，移除 css 后仅剩单一 kind，构造必须拒绝。
func TestReplacementPlanRejectsSingleKind(t *testing.T) {
	src, _ := planLoadPackage(t)
	_, err := locator.BuildReplacementPlan(src, "n2", nil,
		[]locator.LocatorKey{{Kind: skillpkg.LocatorCSS, Value: "input#username"}})
	var rejected *locator.PlanRejectedError
	if !errors.As(err, &rejected) {
		t.Fatalf("want *PlanRejectedError, got %v", err)
	}
	if rejected.Constraint != "interactive node requires >=2 distinct locator kinds" {
		t.Errorf("拒绝原因必须指明 ≥2 kind 约束, got %q", rejected.Constraint)
	}
}

// TestReplacementPlanRejectsDuplicate 守护同 kind+value 不重复约束。
func TestReplacementPlanRejectsDuplicate(t *testing.T) {
	src, _ := planLoadPackage(t)
	_, err := locator.BuildReplacementPlan(src, "n5",
		[]skillpkg.Locator{{Kind: skillpkg.LocatorCSS, Value: "input#search", Rank: 0.5}}, nil)
	var rejected *locator.PlanRejectedError
	if !errors.As(err, &rejected) {
		t.Fatalf("want *PlanRejectedError, got %v", err)
	}
}

// TestPlanConstructionDoesNotWriteBack 覆盖 spec「构造计划不产生回写」（6.6）：
// 以真实 registry 为源构造并应用两类计划后，版本数、状态与文档字节不变。
func TestPlanConstructionDoesNotWriteBack(t *testing.T) {
	_, doc := planLoadPackage(t)
	reg, err := registry.OpenSQLite(":memory:")
	if err != nil {
		t.Fatalf("OpenSQLite: %v", err)
	}
	t.Cleanup(func() { reg.Close() })
	ctx := context.Background()
	ver, err := reg.RegisterVersion(ctx, doc)
	if err != nil {
		t.Fatalf("RegisterVersion: %v", err)
	}

	stored, err := reg.GetVersion(ctx, ver.SkillRef, ver.Version)
	if err != nil {
		t.Fatalf("GetVersion: %v", err)
	}
	src, report := skillpkg.Validate(stored.Document)
	if !report.Valid() {
		t.Fatalf("stored doc invalid: %s", report.Error())
	}
	healEntriesBefore := len(src.Provenance.HealHistory)

	if _, err := locator.BuildPromotionPlan(src, "n2",
		locator.LocatorKey{Kind: skillpkg.LocatorCSS, Value: "input#username"}); err != nil {
		t.Fatalf("BuildPromotionPlan: %v", err)
	}
	if _, err := locator.BuildReplacementPlan(src, "n5",
		[]skillpkg.Locator{{Kind: skillpkg.LocatorAttr, Value: "data-testid=search-box"}}, nil); err != nil {
		t.Fatalf("BuildReplacementPlan: %v", err)
	}

	versions, err := reg.ListVersions(ctx, ver.SkillRef)
	if err != nil {
		t.Fatalf("ListVersions: %v", err)
	}
	if len(versions) != 1 {
		t.Fatalf("构造计划后版本数 = %d, want 1（零回写）", len(versions))
	}
	if versions[0].Status != skillpkg.StatusDraft {
		t.Errorf("状态被改动: %s", versions[0].Status)
	}
	after, err := reg.GetVersion(ctx, ver.SkillRef, ver.Version)
	if err != nil {
		t.Fatalf("GetVersion after: %v", err)
	}
	if string(after.Document) != string(stored.Document) {
		t.Error("技能包文档被修改（应零回写）")
	}
	// 测试数据自带历史条目；约束是构造过程不新增（不写 heal_history）。
	if len(src.Provenance.HealHistory) != healEntriesBefore {
		t.Errorf("计划构造新增了 heal_history 条目: %+v", src.Provenance.HealHistory)
	}
}

// TestPlanApplyDoesNotMutateSource 守护 Apply 纯函数性：源包深比较不变。
func TestPlanApplyDoesNotMutateSource(t *testing.T) {
	src, _ := planLoadPackage(t)
	before, _ := json.Marshal(src)
	plan, err := locator.BuildPromotionPlan(src, "n2",
		locator.LocatorKey{Kind: skillpkg.LocatorCSS, Value: "input#username"})
	if err != nil {
		t.Fatalf("BuildPromotionPlan: %v", err)
	}
	if _, err := plan.Apply(src); err != nil {
		t.Fatalf("Apply: %v", err)
	}
	after, _ := json.Marshal(src)
	if string(before) != string(after) {
		t.Error("Apply 修改了源包")
	}
}
