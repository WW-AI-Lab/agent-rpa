package registry_test

// 发布门禁集成验证（skill-package-schema 任务 6.3，守 SC2 影子回放门禁语义）：
// draft→trialing→published 全链路——无凭据拒绝、失败凭据拒绝并允许回退、
// 通过凭据发布成功；deprecated 后版本仍完整可查（含文档与 diff）。
// 复用 registry_test.go 的测试基础设施，同样只经 Registry 接口访问。

import (
	"context"
	"errors"
	"reflect"
	"testing"

	"github.com/WW-AI-Lab/Agent-RPA/internal/registry"
	"github.com/WW-AI-Lab/Agent-RPA/pkg/skillpkg"
)

// 完整发布链路：注册（draft）→ trialing → 无凭据发布被拒 → 失败凭据被拒 →
// 回退 draft（回结晶）→ 再 trialing → 通过凭据发布成功。
func TestPublishGateFullChain(t *testing.T) {
	reg := newRegistry(t)
	ctx := context.Background()
	registerOK(t, reg, loadFullFeatured(t))
	ref, ver := fullFeaturedRef, "1.1.1"

	if got := statusOf(t, reg, ref, ver); got != skillpkg.StatusDraft {
		t.Fatalf("status after register = %s, want draft", got)
	}

	mustTransition(t, reg, ref, ver, skillpkg.StatusTrialing, nil)

	// 无凭据发布 → ErrEvidenceRequired，状态停留 trialing。
	err := reg.TransitionStatus(ctx, ref, ver, skillpkg.StatusPublished, nil)
	if !errors.Is(err, registry.ErrEvidenceRequired) {
		t.Fatalf("publish without evidence err = %v, want ErrEvidenceRequired", err)
	}
	if got := statusOf(t, reg, ref, ver); got != skillpkg.StatusTrialing {
		t.Fatalf("status after rejected publish = %s, want trialing", got)
	}

	// 失败凭据（断言未全过）→ ErrEvidenceFailed，状态停留 trialing。
	failed := &registry.ShadowReplayEvidence{
		RunRef:        "run-shadow-042",
		AllAssertions: false,
		Summary:       "assertion n4 url_matches failed",
	}
	err = reg.TransitionStatus(ctx, ref, ver, skillpkg.StatusPublished, failed)
	if !errors.Is(err, registry.ErrEvidenceFailed) {
		t.Fatalf("publish with failed evidence err = %v, want ErrEvidenceFailed", err)
	}
	if got := statusOf(t, reg, ref, ver); got != skillpkg.StatusTrialing {
		t.Fatalf("status after failed-evidence publish = %s, want trialing", got)
	}

	// 影子回放失败后允许回退 trialing→draft（回结晶）。
	mustTransition(t, reg, ref, ver, skillpkg.StatusDraft, nil)

	// 再入 trialing，携带通过凭据发布成功。
	mustTransition(t, reg, ref, ver, skillpkg.StatusTrialing, nil)
	mustTransition(t, reg, ref, ver, skillpkg.StatusPublished, passingEvidence())
	if got := statusOf(t, reg, ref, ver); got != skillpkg.StatusPublished {
		t.Fatalf("final status = %s, want published", got)
	}
}

// Scenario: deprecated 版本保留可查——published→deprecated 后 GetVersion
// 返回完整记录（文档与 diff）、ListVersions 含该版本、相邻对 GetDiff 仍可查。
func TestDeprecatedVersionRemainsQueryable(t *testing.T) {
	reg := newRegistry(t)
	ctx := context.Background()
	registerOK(t, reg, loadFullFeatured(t)) // 1.1.1
	patchDoc := patchRankVariant(t)
	registerOK(t, reg, patchDoc) // 1.1.2，diff 非空
	ref := fullFeaturedRef

	walkToStatus(t, reg, ref, "1.1.2", skillpkg.StatusPublished)
	mustTransition(t, reg, ref, "1.1.2", skillpkg.StatusDeprecated, nil)

	got, err := reg.GetVersion(ctx, ref, "1.1.2")
	if err != nil {
		t.Fatalf("GetVersion after deprecate: %v", err)
	}
	if got.Status != skillpkg.StatusDeprecated {
		t.Errorf("status = %s, want deprecated", got.Status)
	}
	if !jsonSemanticEqual(t, got.Document, patchDoc) {
		t.Error("deprecated version document differs from registered document")
	}
	if got.DiffFromPrev.Empty() {
		t.Error("deprecated version diff_from_prev is empty, want the persisted rank-change diff")
	}

	versions, err := reg.ListVersions(ctx, ref)
	if err != nil {
		t.Fatalf("ListVersions after deprecate: %v", err)
	}
	found := false
	for _, v := range versions {
		if v.Version == "1.1.2" && v.Status == skillpkg.StatusDeprecated {
			found = true
		}
	}
	if !found {
		t.Errorf("ListVersions does not contain deprecated 1.1.2: %+v", versions)
	}

	diff, err := reg.GetDiff(ctx, ref, "1.1.1", "1.1.2")
	if err != nil {
		t.Fatalf("GetDiff after deprecate: %v", err)
	}
	if !reflect.DeepEqual(*diff, got.DiffFromPrev) {
		t.Errorf("GetDiff %+v != version diff %+v after deprecate", *diff, got.DiffFromPrev)
	}
}
