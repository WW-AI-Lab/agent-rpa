package registry_test

// ListSkills 枚举读接口单测（mcp-agent-interface 任务 1.3，spec
// 「技能清单枚举读接口」）。外部测试包 + 只经 Registry 接口访问，
// 与 registry_test.go 同一模式（零 SQLite 专有 API、零写入断言）。

import (
	"context"
	"testing"

	"github.com/WW-AI-Lab/Agent-RPA/internal/registry"
	"github.com/WW-AI-Lab/Agent-RPA/pkg/skillpkg"
)

// otherSiteVariant 构造 full-featured 的异站点变体：skill_ref 与 site 均改写，
// 供 site 过滤用例区分两个技能。
func otherSiteVariant(t *testing.T) []byte {
	t.Helper()
	m := docToMap(t, loadFullFeatured(t))
	manifest := m["manifest"].(map[string]any)
	manifest["skill_ref"] = "checkout-flow@shop-y"
	manifest["site"] = "shop-y.example"
	manifest["name"] = "checkout-flow"
	return mapToDoc(t, m)
}

// Scenario: 枚举返回技能与 published 版本引用。
func TestListSkillsReturnsPublishedVersionRef(t *testing.T) {
	reg := newRegistry(t)
	ctx := context.Background()

	// full-featured@1.1.1 推进到 published；1.1.2 patch 留在 draft——
	// published 引用必须取行状态为 published 的版本，而非最大版本。
	registerOK(t, reg, loadFullFeatured(t))
	walkToStatus(t, reg, fullFeaturedRef, "1.1.1", skillpkg.StatusPublished)
	registerOK(t, reg, patchRankVariant(t))

	// 另一站点技能仅有 draft 版本。
	registerOK(t, reg, otherSiteVariant(t))

	all, err := reg.ListSkills(ctx, registry.SkillListFilter{})
	if err != nil {
		t.Fatalf("ListSkills: %v", err)
	}
	if len(all) != 2 {
		t.Fatalf("ListSkills 返回 %d 条，want 2", len(all))
	}
	byRef := map[string]*registry.SkillListing{}
	for _, e := range all {
		byRef[e.SkillRef] = e
	}
	full := byRef[fullFeaturedRef]
	if full == nil {
		t.Fatalf("枚举缺少 %s", fullFeaturedRef)
	}
	if full.Site != fullFeaturedSite {
		t.Errorf("site = %q, want %q", full.Site, fullFeaturedSite)
	}
	if full.PublishedVersion != "1.1.1" {
		t.Errorf("PublishedVersion = %q, want 1.1.1（draft 1.1.2 不得被当作 published）", full.PublishedVersion)
	}
	if other := byRef["checkout-flow@shop-y"]; other == nil {
		t.Fatal("枚举缺少 checkout-flow@shop-y")
	} else if other.PublishedVersion != "" {
		t.Errorf("仅 draft 技能的 PublishedVersion = %q, want 空", other.PublishedVersion)
	}
}

// Scenario: 多 published 版本时引用取 semver 最大者（含两位数分量，
// 守护 SQL 字典序陷阱）。
func TestListSkillsPicksMaxPublishedBySemver(t *testing.T) {
	reg := newRegistry(t)
	ctx := context.Background()

	registerOK(t, reg, loadFullFeatured(t))
	walkToStatus(t, reg, fullFeaturedRef, "1.1.1", skillpkg.StatusPublished)
	registerOK(t, reg, versionOnlyVariant(t, "1.1.9"))
	walkToStatus(t, reg, fullFeaturedRef, "1.1.9", skillpkg.StatusPublished)
	// "1.1.10" 字典序小于 "1.1.9"：published 引用取错序即暴露 SQL 字典序陷阱。
	registerOK(t, reg, versionOnlyVariant(t, "1.1.10"))
	walkToStatus(t, reg, fullFeaturedRef, "1.1.10", skillpkg.StatusPublished)

	all, err := reg.ListSkills(ctx, registry.SkillListFilter{})
	if err != nil {
		t.Fatalf("ListSkills: %v", err)
	}
	if len(all) != 1 {
		t.Fatalf("ListSkills 返回 %d 条，want 1", len(all))
	}
	if got := all[0].PublishedVersion; got != "1.1.10" {
		t.Errorf("PublishedVersion = %q, want 1.1.10（semver 序而非字典序）", got)
	}
}

// Scenario: 按 site 过滤枚举。
func TestListSkillsFilterBySite(t *testing.T) {
	reg := newRegistry(t)
	ctx := context.Background()
	registerOK(t, reg, loadFullFeatured(t))
	registerOK(t, reg, otherSiteVariant(t))

	got, err := reg.ListSkills(ctx, registry.SkillListFilter{Site: "shop-y.example"})
	if err != nil {
		t.Fatalf("ListSkills(site): %v", err)
	}
	if len(got) != 1 || got[0].SkillRef != "checkout-flow@shop-y" {
		t.Fatalf("site 过滤结果 = %+v, want 仅 checkout-flow@shop-y", got)
	}
}

// Scenario: 仅含 published 筛选排除无 published 版本的技能。
func TestListSkillsPublishedOnly(t *testing.T) {
	reg := newRegistry(t)
	ctx := context.Background()
	registerOK(t, reg, loadFullFeatured(t))
	walkToStatus(t, reg, fullFeaturedRef, "1.1.1", skillpkg.StatusPublished)
	registerOK(t, reg, otherSiteVariant(t)) // 仅 draft

	got, err := reg.ListSkills(ctx, registry.SkillListFilter{PublishedOnly: true})
	if err != nil {
		t.Fatalf("ListSkills(publishedOnly): %v", err)
	}
	if len(got) != 1 || got[0].SkillRef != fullFeaturedRef {
		t.Fatalf("publishedOnly 结果 = %+v, want 仅 %s", got, fullFeaturedRef)
	}
}

// Scenario: 空注册表枚举返回空集（而非错误）；枚举是纯读操作，
// 枚举前后既有读面结果不变（零写入）。
func TestListSkillsEmptyAndReadOnly(t *testing.T) {
	reg := newRegistry(t)
	ctx := context.Background()

	got, err := reg.ListSkills(ctx, registry.SkillListFilter{})
	if err != nil {
		t.Fatalf("空表 ListSkills: %v", err)
	}
	if len(got) != 0 {
		t.Fatalf("空表枚举返回 %d 条，want 0", len(got))
	}

	registerOK(t, reg, loadFullFeatured(t))
	before, err := reg.ListVersions(ctx, fullFeaturedRef)
	if err != nil {
		t.Fatalf("ListVersions: %v", err)
	}
	if _, err := reg.ListSkills(ctx, registry.SkillListFilter{PublishedOnly: true}); err != nil {
		t.Fatalf("ListSkills: %v", err)
	}
	after, err := reg.ListVersions(ctx, fullFeaturedRef)
	if err != nil {
		t.Fatalf("ListVersions after: %v", err)
	}
	if len(before) != len(after) || statusOf(t, reg, fullFeaturedRef, "1.1.1") != skillpkg.StatusDraft {
		t.Error("枚举改变了存储状态，违反纯读约束")
	}
}
