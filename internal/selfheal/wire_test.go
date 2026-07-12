// wire_test.go 覆盖真实 locator 接线与契约测试（tasks 5.4/7.6）：
//   - LocatorMapper 语义复用 locator-repository 导出的映射测试向量
//     （internal/locator/contracttest 是唯一翻译层语义单源，防 fake 漂移）；
//   - 计划-回写闭环：真实 BuildPromotion/BuildReplacement → writeBack →
//     真实 SQLite registry 持久化 diff 与计划 Changes 一致 →
//     CheckVersionIncrement 通过（RegisterVersion 内置强制）→ patch 版
//     必附 heal_history 条目。
package selfheal

import (
	"context"
	"errors"
	"reflect"
	"strings"
	"testing"

	"github.com/WW-AI-Lab/Agent-RPA/internal/cognition"
	"github.com/WW-AI-Lab/Agent-RPA/internal/locator"
	loccontract "github.com/WW-AI-Lab/Agent-RPA/internal/locator/contracttest"
	"github.com/WW-AI-Lab/Agent-RPA/internal/registry"
	"github.com/WW-AI-Lab/Agent-RPA/pkg/skillpkg"
)

func TestLocatorMapperForwardMatchesContractVectors(t *testing.T) {
	m := NewLocatorMapper()
	for _, v := range loccontract.CognitionVectors {
		t.Run("forward-"+v.Name, func(t *testing.T) {
			got, err := m.MapFailedLocators([]skillpkg.Locator{v.In})
			if err != nil {
				t.Fatalf("MapFailedLocators err = %v", err)
			}
			if len(got) != 1 {
				t.Fatalf("产出 %d 个候选，want 1", len(got))
			}
			want := cognition.Locator{
				Strategy:   v.WantCandidate.Strategy,
				Value:      v.WantCandidate.Value,
				Confidence: v.WantCandidate.Confidence,
			}
			if got[0] != want {
				t.Fatalf("映射产物 = %+v，want %+v", got[0], want)
			}
		})
	}
}

func TestLocatorMapperNormalizeMatchesContractVectors(t *testing.T) {
	m := NewLocatorMapper()
	for _, v := range loccontract.CognitionVectors {
		t.Run("roundtrip-"+v.Name, func(t *testing.T) {
			bundle := &cognition.LocatorBundle{Locators: []cognition.Locator{{
				Strategy:   v.WantCandidate.Strategy,
				Value:      v.WantCandidate.Value,
				Confidence: v.WantCandidate.Confidence,
			}}}
			got, err := m.NormalizeBundle(bundle)
			if err != nil {
				t.Fatalf("NormalizeBundle err = %v", err)
			}
			if len(got) != 1 || got[0] != v.WantRoundTrip {
				t.Fatalf("归一化产物 = %+v，want %+v", got, v.WantRoundTrip)
			}
		})
	}
}

func TestLocatorMapperAliasVectors(t *testing.T) {
	m := NewLocatorMapper()
	for _, v := range loccontract.AliasVectors {
		t.Run(v.Name, func(t *testing.T) {
			got, err := m.NormalizeBundle(&cognition.LocatorBundle{Locators: []cognition.Locator{
				{Strategy: v.Strategy, Value: "expr", Confidence: 0.8},
			}})
			if err != nil {
				t.Fatalf("NormalizeBundle err = %v", err)
			}
			if len(got) != 1 || got[0].Kind != v.WantKind {
				t.Fatalf("别名 %q 归一为 %v，want %s", v.Strategy, got, v.WantKind)
			}
		})
	}
}

func TestLocatorMapperRejectsInvalidStrategyVectors(t *testing.T) {
	m := NewLocatorMapper()
	for _, v := range loccontract.InvalidStrategyVectors {
		t.Run(v.Name, func(t *testing.T) {
			_, err := m.NormalizeBundle(&cognition.LocatorBundle{Locators: []cognition.Locator{{
				Strategy:   v.In.Strategy,
				Value:      v.In.Value,
				Confidence: v.In.Confidence,
			}}})
			var ebe *locator.EmptyBundleError
			if !errors.As(err, &ebe) {
				t.Fatalf("err = %v，want *locator.EmptyBundleError（非法候选剔除后为空）", err)
			}
			if len(ebe.Report.Rejected) != 1 ||
				!strings.HasPrefix(ebe.Report.Rejected[0].Reason, v.WantReasonPrefix) {
				t.Fatalf("剔除报告 = %+v，want 前缀 %q", ebe.Report.Rejected, v.WantReasonPrefix)
			}
		})
	}
}

func TestLocatorMapperSkipsScopedAndFailsWhenAllScoped(t *testing.T) {
	m := NewLocatorMapper()
	scoped := skillpkg.Locator{Kind: skillpkg.LocatorCSS, Value: ".item", Rank: 0.5, Scope: "${row}"}
	plain := skillpkg.Locator{Kind: skillpkg.LocatorCSS, Value: "#submit", Rank: 0.9}

	got, err := m.MapFailedLocators([]skillpkg.Locator{scoped, plain})
	if err != nil || len(got) != 1 || got[0].Value != "#submit" {
		t.Fatalf("scoped 定位器应被跳过: got=%v err=%v", got, err)
	}
	if _, err := m.MapFailedLocators([]skillpkg.Locator{scoped}); err == nil {
		t.Fatal("全部为 scoped 时必须报错而非发空 failed_locators")
	}
}

func TestLocatorMapperRejectsUnknownKind(t *testing.T) {
	// 正向映射不重复校验 rank 数值（skillpkg 校验已保证 rank ∈ [0,1]，
	// 见 locator.ToStrategyCandidate 契约），但未知 kind 必须拒绝。
	m := NewLocatorMapper()
	_, err := m.MapFailedLocators([]skillpkg.Locator{
		{Kind: skillpkg.LocatorKind("mystery"), Value: "#x", Rank: 0.5},
	})
	if err == nil {
		t.Fatal("未知 kind 必须被正向映射拒绝")
	}
}

// TestPlanWritebackClosedLoop 是计划-diff-回写闭环契约（tasks 5.4/7.6）：
// 真实 locator 计划构造 → writeBack → 真实 SQLite registry。断言持久化
// diff 与计划 Changes 逐字段一致（locator-repository spec 的构造期承诺
// 在回写终点兑现）、版本 patch 递增、heal_history 条目齐备。
func TestPlanWritebackClosedLoop(t *testing.T) {
	ctx := context.Background()
	store, err := registry.OpenSQLite(":memory:")
	if err != nil {
		t.Fatalf("OpenSQLite: %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })

	base := wbBasePackage(t)
	baseDoc := mustMarshal(t, base)
	if _, err := store.RegisterVersion(ctx, baseDoc); err != nil {
		t.Fatalf("注册基线: %v", err)
	}

	plans := NewLocatorPlans(store)
	c := New("run-loop", Deps{Registry: store, Plans: plans}, WithClock(wbClock))
	f := wbFailure(base)

	// 束内命中 → PromotionPlan（rank 提升）。
	promoted := base.ActionGraph.Nodes["n2"].TargetLocators[1] // css #submit
	plan, err := plans.BuildPromotion(ctx, f, promoted)
	if err != nil {
		t.Fatalf("BuildPromotion: %v", err)
	}
	version, werr := c.writeBack(ctx, f, LevelL1, &levelOutcome{
		HitLocator: &promoted,
		Plan:       plan,
		Change:     "L1 束内恢复：提升 css 定位器 #submit",
	})
	if werr != nil {
		t.Fatalf("writeBack: %v", werr)
	}
	if version != "1.2.4" {
		t.Fatalf("新版本 = %s，want 1.2.4（patch 递增）", version)
	}

	// 闭环判据 1：registry 持久化 diff == 计划 Changes（逐字段）。
	stored, err := store.GetVersion(ctx, wbSkillRef, version)
	if err != nil {
		t.Fatalf("GetVersion: %v", err)
	}
	wantChanges := plan.(*promotionPlan).plan.Changes
	if !reflect.DeepEqual(stored.DiffFromPrev.Modified[0].LocatorChanges, wantChanges) {
		t.Fatalf("持久化 diff = %+v，want 计划 Changes %+v",
			stored.DiffFromPrev.Modified[0].LocatorChanges, wantChanges)
	}
	// 闭环判据 2：CheckVersionIncrement 已由 RegisterVersion 强制通过，
	// patch 版必附指向新版本的 heal_history 条目。
	pkg, err := skillpkg.Parse(stored.Document)
	if err != nil {
		t.Fatalf("解析回写文档: %v", err)
	}
	hist := pkg.Provenance.HealHistory
	if len(hist) != 1 || hist[0].Level != "L1" || !strings.HasSuffix(hist[0].Version, "-> "+version) {
		t.Fatalf("heal_history = %+v", hist)
	}
	// 闭环判据 3：patch 版以修复 Run 为凭据完成发布（design D7）。
	if stored.Status != skillpkg.StatusPublished {
		t.Fatalf("状态 = %s，want published", stored.Status)
	}
}

// TestReplacementWritebackClosedLoop 覆盖束外新表达分流：ReplacementPlan
// 新增定位器（rank 取梯度先验）→ 回写 diff 含 added 条目。
func TestReplacementWritebackClosedLoop(t *testing.T) {
	ctx := context.Background()
	store, err := registry.OpenSQLite(":memory:")
	if err != nil {
		t.Fatalf("OpenSQLite: %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })

	base := wbBasePackage(t)
	if _, err := store.RegisterVersion(ctx, mustMarshal(t, base)); err != nil {
		t.Fatalf("注册基线: %v", err)
	}

	plans := NewLocatorPlans(store)
	c := New("run-loop2", Deps{Registry: store, Plans: plans}, WithClock(wbClock))
	f := wbFailure(base)

	// 束外新 ax 表达，rank 0 → locator 侧按梯度先验赋值（ax=1.0）。
	newLoc := skillpkg.Locator{Kind: skillpkg.LocatorAX, Value: "role=button,name~=提交订单", Rank: 0}
	plan, err := plans.BuildReplacement(ctx, f, []skillpkg.Locator{newLoc})
	if err != nil {
		t.Fatalf("BuildReplacement: %v", err)
	}
	version, werr := c.writeBack(ctx, f, LevelL2, &levelOutcome{
		HitLocator: &newLoc,
		Plan:       plan,
		Change:     "L2 重定位：新增 ax 定位器",
	})
	if werr != nil {
		t.Fatalf("writeBack: %v", werr)
	}

	stored, err := store.GetVersion(ctx, wbSkillRef, version)
	if err != nil {
		t.Fatalf("GetVersion: %v", err)
	}
	changes := stored.DiffFromPrev.Modified[0].LocatorChanges
	foundAdd := false
	for _, ch := range changes {
		if ch.Change == skillpkg.LocatorAdded && ch.Kind == skillpkg.LocatorAX && ch.Value == newLoc.Value {
			foundAdd = true
		}
	}
	if !foundAdd {
		t.Fatalf("diff 应含新增 ax 定位器: %+v", changes)
	}
	// 新增定位器 rank 取先验：应用产物中该定位器 rank == 1.0（ax 先验）。
	pkg, _ := skillpkg.Parse(stored.Document)
	for _, l := range pkg.ActionGraph.Nodes["n2"].TargetLocators {
		if l.Kind == skillpkg.LocatorAX && l.Value == newLoc.Value && l.Rank != 1.0 {
			t.Fatalf("新增 ax 定位器 rank = %v，want 梯度先验 1.0", l.Rank)
		}
	}
}
