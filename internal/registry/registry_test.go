package registry_test

// registry 行为单测（skill-package-schema 任务 4.5，内存 SQLite）。
// 外部测试包 + 只经 Registry 接口访问：本文件本身就是 spec
// 「存储实现经接口访问」场景的证据（无 SQLite import、无裸 SQL，
// 任务 6.4 的 grep 断言依赖这一点）。迁移幂等由 migrate_smoke_test.go 覆盖。

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/WW-AI-Lab/Agent-RPA/internal/registry"
	"github.com/WW-AI-Lab/Agent-RPA/pkg/skillpkg"
)

const (
	fullFeaturedRef  = "login-search-compare@ecom-x"
	fullFeaturedSite = "ecom-x.example"
	blueprintRef     = "search-and-compare@ecom-x"
)

// ---- 共享测试基础设施（publish_gate_test.go 复用） ----

func newRegistry(t *testing.T) registry.Registry {
	t.Helper()
	reg, err := registry.OpenSQLite(":memory:")
	if err != nil {
		t.Fatalf("OpenSQLite(:memory:): %v", err)
	}
	t.Cleanup(func() { reg.Close() })
	return reg
}

func loadTestdata(t *testing.T, elems ...string) []byte {
	t.Helper()
	path := filepath.Join(append([]string{"..", "..", "pkg", "skillpkg", "testdata"}, elems...)...)
	doc, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read testdata %s: %v", path, err)
	}
	return doc
}

func loadFullFeatured(t *testing.T) []byte {
	return loadTestdata(t, "valid", "full-featured.json")
}

func docToMap(t *testing.T, doc []byte) map[string]any {
	t.Helper()
	var m map[string]any
	if err := json.Unmarshal(doc, &m); err != nil {
		t.Fatalf("unmarshal doc: %v", err)
	}
	return m
}

func mapToDoc(t *testing.T, m map[string]any) []byte {
	t.Helper()
	doc, err := json.Marshal(m)
	if err != nil {
		t.Fatalf("marshal doc: %v", err)
	}
	return doc
}

func setVersion(t *testing.T, m map[string]any, version string) {
	t.Helper()
	m["manifest"].(map[string]any)["version"] = version
}

func graphNodes(t *testing.T, m map[string]any) map[string]any {
	t.Helper()
	return m["action_graph"].(map[string]any)["nodes"].(map[string]any)
}

// appendHealEntry 追加指向新版本的 heal_history 条目
// （patch 版本 + 非空 diff 时 CheckVersionIncrement 强制要求）。
func appendHealEntry(t *testing.T, m map[string]any, step, fromVer, toVer string) {
	t.Helper()
	prov := m["provenance"].(map[string]any)
	hist, _ := prov["heal_history"].([]any)
	hist = append(hist, map[string]any{
		"at":      "2026-07-11T10:00:00Z",
		"step":    step,
		"level":   "L1",
		"change":  "promote locator rank after heal",
		"version": fromVer + " -> " + toVer,
	})
	prov["heal_history"] = hist
}

// patchRankVariant 构造 full-featured 的 1.1.2 patch 变体：
// 仅调整节点 n2 的 ax 定位器 rank（0.9 → 0.95），并附带 heal_history 条目。
// 对应 spec「自愈回写产生 patch 版本」与「定位器重排的 diff」。
func patchRankVariant(t *testing.T) []byte {
	t.Helper()
	m := docToMap(t, loadFullFeatured(t))
	setVersion(t, m, "1.1.2")
	locs := graphNodes(t, m)["n2"].(map[string]any)["target_locators"].([]any)
	locs[0].(map[string]any)["rank"] = 0.95 // ax 定位器
	appendHealEntry(t, m, "n2", "1.1.1", "1.1.2")
	return mapToDoc(t, m)
}

// nodeAddRemoveVariant 构造 full-featured 的 1.2.0 minor 变体：
// 移除节点 n11（n10 改接 n12），新增节点 n13（n12 与 done 之间的 wait）。
// 对应 spec「节点增删的 diff」。
func nodeAddRemoveVariant(t *testing.T) []byte {
	t.Helper()
	m := docToMap(t, loadFullFeatured(t))
	setVersion(t, m, "1.2.0")
	nodes := graphNodes(t, m)
	delete(nodes, "n11")
	nodes["n10"].(map[string]any)["next"] = "n12"
	nodes["n12"].(map[string]any)["next"] = "n13"
	nodes["n13"] = map[string]any{
		"type":       "wait",
		"intent":     "等待比价结果区域稳定",
		"args":       map[string]any{"condition": "element_visible:role=main", "timeout_ms": 5000},
		"assertions": []any{map[string]any{"kind": "element_visible", "expr": "role=main"}},
		"next":       "done",
	}
	return mapToDoc(t, m)
}

// versionOnlyVariant 只改 manifest.version，内容与 full-featured 相同。
func versionOnlyVariant(t *testing.T, version string) []byte {
	t.Helper()
	m := docToMap(t, loadFullFeatured(t))
	setVersion(t, m, version)
	return mapToDoc(t, m)
}

func jsonSemanticEqual(t *testing.T, got, want []byte) bool {
	t.Helper()
	var g, w any
	if err := json.Unmarshal(got, &g); err != nil {
		t.Fatalf("unmarshal got: %v", err)
	}
	if err := json.Unmarshal(want, &w); err != nil {
		t.Fatalf("unmarshal want: %v", err)
	}
	return reflect.DeepEqual(g, w)
}

func registerOK(t *testing.T, reg registry.Registry, doc []byte) *registry.SkillVersion {
	t.Helper()
	v, err := reg.RegisterVersion(context.Background(), doc)
	if err != nil {
		t.Fatalf("RegisterVersion: %v", err)
	}
	return v
}

func mustTransition(t *testing.T, reg registry.Registry, ref, version string, to skillpkg.Status, ev *registry.ShadowReplayEvidence) {
	t.Helper()
	if err := reg.TransitionStatus(context.Background(), ref, version, to, ev); err != nil {
		t.Fatalf("TransitionStatus(%s@%s -> %s): %v", ref, version, to, err)
	}
}

func passingEvidence() *registry.ShadowReplayEvidence {
	return &registry.ShadowReplayEvidence{
		RunRef:        "run-shadow-001",
		AllAssertions: true,
		Summary:       "all assertions passed",
	}
}

// walkToStatus 从 draft 起沿合法路径把版本推进到目标状态。
func walkToStatus(t *testing.T, reg registry.Registry, ref, version string, target skillpkg.Status) {
	t.Helper()
	path := map[skillpkg.Status][]skillpkg.Status{
		skillpkg.StatusDraft:      {},
		skillpkg.StatusTrialing:   {skillpkg.StatusTrialing},
		skillpkg.StatusPublished:  {skillpkg.StatusTrialing, skillpkg.StatusPublished},
		skillpkg.StatusDeprecated: {skillpkg.StatusTrialing, skillpkg.StatusPublished, skillpkg.StatusDeprecated},
	}[target]
	for _, to := range path {
		var ev *registry.ShadowReplayEvidence
		if to == skillpkg.StatusPublished {
			ev = passingEvidence()
		}
		mustTransition(t, reg, ref, version, to, ev)
	}
}

func statusOf(t *testing.T, reg registry.Registry, ref, version string) skillpkg.Status {
	t.Helper()
	v, err := reg.GetVersion(context.Background(), ref, version)
	if err != nil {
		t.Fatalf("GetVersion(%s@%s): %v", ref, version, err)
	}
	return v.Status
}

// ---- 技能与版本实体存储 ----

// Scenario: 合法技能包入库。
func TestRegisterAndGetRoundTrip(t *testing.T) {
	reg := newRegistry(t)
	ctx := context.Background()
	doc := loadTestdata(t, "blueprint-example.json")

	v := registerOK(t, reg, doc)
	if v.SkillRef != blueprintRef || v.Version != "1.0.1" {
		t.Errorf("registered %s@%s, want %s@1.0.1", v.SkillRef, v.Version, blueprintRef)
	}
	// 入库一律 draft：行状态是生命周期唯一真源，manifest 自带的 published 被忽略。
	if v.Status != skillpkg.StatusDraft {
		t.Errorf("registered status = %s, want draft", v.Status)
	}
	if !v.DiffFromPrev.Empty() {
		t.Errorf("first version diff must be empty, got %+v", v.DiffFromPrev)
	}

	skill, err := reg.GetSkill(ctx, blueprintRef)
	if err != nil {
		t.Fatalf("GetSkill: %v", err)
	}
	if skill.Site != fullFeaturedSite {
		t.Errorf("skill.Site = %q, want %q", skill.Site, fullFeaturedSite)
	}

	got, err := reg.GetVersion(ctx, blueprintRef, "1.0.1")
	if err != nil {
		t.Fatalf("GetVersion: %v", err)
	}
	if !jsonSemanticEqual(t, got.Document, doc) {
		t.Error("stored document differs from registered document")
	}
	if got.Status != skillpkg.StatusDraft {
		t.Errorf("stored status = %s, want draft", got.Status)
	}
	if !got.DiffFromPrev.Empty() {
		t.Errorf("stored first-version diff must be empty, got %+v", got.DiffFromPrev)
	}

	versions, err := reg.ListVersions(ctx, blueprintRef)
	if err != nil {
		t.Fatalf("ListVersions: %v", err)
	}
	if len(versions) != 1 || versions[0].Version != "1.0.1" {
		t.Errorf("ListVersions = %d entries, want exactly [1.0.1]", len(versions))
	}
}

// Scenario: 校验失败的包拒绝入库（I-2 违规 mouse_path，存储零残留）。
func TestRegisterInvalidPackageRejected(t *testing.T) {
	reg := newRegistry(t)
	ctx := context.Background()

	_, err := reg.RegisterVersion(ctx, loadTestdata(t, "invalid", "i2-mouse-path-node.json"))
	if !errors.Is(err, registry.ErrValidationFailed) {
		t.Fatalf("RegisterVersion(invalid) err = %v, want ErrValidationFailed", err)
	}

	if _, err := reg.GetSkill(ctx, "case@ecom-x"); !errors.Is(err, registry.ErrSkillNotFound) {
		t.Errorf("GetSkill after rejected register err = %v, want ErrSkillNotFound (no record written)", err)
	}
	if _, err := reg.ListVersions(ctx, "case@ecom-x"); !errors.Is(err, registry.ErrSkillNotFound) {
		t.Errorf("ListVersions after rejected register err = %v, want ErrSkillNotFound (no record written)", err)
	}
}

// Scenario: 重复版本拒绝写入。
func TestRegisterDuplicateVersionConflict(t *testing.T) {
	reg := newRegistry(t)
	doc := loadFullFeatured(t)
	registerOK(t, reg, doc)

	_, err := reg.RegisterVersion(context.Background(), doc)
	if !errors.Is(err, registry.ErrVersionConflict) {
		t.Fatalf("duplicate register err = %v, want ErrVersionConflict", err)
	}
}

// ---- semver 版本递增规则 ----

// Scenario: 版本号回退被拒绝（先注册 1.2.0，再提交 1.1.5）。
func TestVersionRollbackRejected(t *testing.T) {
	reg := newRegistry(t)
	registerOK(t, reg, versionOnlyVariant(t, "1.2.0"))

	_, err := reg.RegisterVersion(context.Background(), versionOnlyVariant(t, "1.1.5"))
	if !errors.Is(err, registry.ErrVersionNotGreater) {
		t.Fatalf("rollback register err = %v, want ErrVersionNotGreater", err)
	}
}

// Scenario: 输出 schema 变化要求 major 递增（仅 bump minor 被拒）。
func TestOutputSchemaChangeRequiresMajor(t *testing.T) {
	reg := newRegistry(t)
	registerOK(t, reg, loadFullFeatured(t))

	m := docToMap(t, loadFullFeatured(t))
	setVersion(t, m, "1.2.0") // 1.1.1 → 1.2.0 仅 minor
	out := m["io"].(map[string]any)["output_schema"].(map[string]any)
	out["extra"] = "string"

	_, err := reg.RegisterVersion(context.Background(), mapToDoc(t, m))
	if !errors.Is(err, registry.ErrSemverViolation) {
		t.Fatalf("minor bump with output_schema change err = %v, want ErrSemverViolation", err)
	}

	// 同样的内容变化以 major 递增则被接受（semver 规则的正向路径）。
	setVersion(t, m, "2.0.0")
	registerOK(t, reg, mapToDoc(t, m))
}

// Scenario: 自愈回写产生 patch 版本 + 定位器重排的 diff + 跨版本 diff 查询（相邻对）。
func TestPatchLocatorRankReorderAccepted(t *testing.T) {
	reg := newRegistry(t)
	ctx := context.Background()
	registerOK(t, reg, loadFullFeatured(t))

	v := registerOK(t, reg, patchRankVariant(t))
	if v.Version != "1.1.2" {
		t.Fatalf("patch version = %s, want 1.1.2", v.Version)
	}

	diff, err := reg.GetDiff(ctx, fullFeaturedRef, "1.1.1", "1.1.2")
	if err != nil {
		t.Fatalf("GetDiff(1.1.1 -> 1.1.2): %v", err)
	}
	if len(diff.Added) != 0 || len(diff.Removed) != 0 {
		t.Errorf("rank-only diff has Added=%v Removed=%v, want both empty", diff.Added, diff.Removed)
	}
	if len(diff.Modified) != 1 {
		t.Fatalf("rank-only diff Modified = %+v, want exactly one node", diff.Modified)
	}
	mod := diff.Modified[0]
	if mod.NodeID != "n2" {
		t.Errorf("modified node = %s, want n2", mod.NodeID)
	}
	if len(mod.AssertionChanges) != 0 {
		t.Errorf("assertion changes = %+v, want empty", mod.AssertionChanges)
	}
	if mod.ArgsChanged {
		t.Error("ArgsChanged = true, want false for rank-only change")
	}
	if len(mod.LocatorChanges) != 1 {
		t.Fatalf("locator changes = %+v, want exactly one", mod.LocatorChanges)
	}
	lc := mod.LocatorChanges[0]
	if lc.Change != skillpkg.LocatorRankChanged || lc.Kind != skillpkg.LocatorAX {
		t.Errorf("locator change = %+v, want rank_changed on ax locator", lc)
	}
	if lc.OldRank == nil || lc.NewRank == nil || *lc.OldRank != 0.9 || *lc.NewRank != 0.95 {
		t.Errorf("locator ranks = %v -> %v, want 0.9 -> 0.95", lc.OldRank, lc.NewRank)
	}

	// diff 持久化：GetVersion 读到的 diff_from_prev 与 GetDiff 一致。
	stored, err := reg.GetVersion(ctx, fullFeaturedRef, "1.1.2")
	if err != nil {
		t.Fatalf("GetVersion(1.1.2): %v", err)
	}
	if !reflect.DeepEqual(stored.DiffFromPrev, *diff) {
		t.Errorf("persisted diff %+v != queried diff %+v", stored.DiffFromPrev, *diff)
	}
}

// patch 版本 + 非空 diff 但缺 heal_history 条目 → semver 规则拒绝
// （spec「自愈回写产生 patch 版本」的反向守护：patch 必须附自愈溯源）。
func TestPatchWithoutHealHistoryRejected(t *testing.T) {
	reg := newRegistry(t)
	registerOK(t, reg, loadFullFeatured(t))

	m := docToMap(t, loadFullFeatured(t))
	setVersion(t, m, "1.1.2")
	locs := graphNodes(t, m)["n2"].(map[string]any)["target_locators"].([]any)
	locs[0].(map[string]any)["rank"] = 0.95
	// 不追加 heal_history 条目

	_, err := reg.RegisterVersion(context.Background(), mapToDoc(t, m))
	if !errors.Is(err, registry.ErrSemverViolation) {
		t.Fatalf("patch without heal_history err = %v, want ErrSemverViolation", err)
	}
}

// ---- 节点级结构化 diff ----

// Scenario: 节点增删的 diff（Added/Removed 正确持久化）。
func TestNodeAddRemoveDiffPersisted(t *testing.T) {
	reg := newRegistry(t)
	ctx := context.Background()
	registerOK(t, reg, loadFullFeatured(t))

	v := registerOK(t, reg, nodeAddRemoveVariant(t))
	if !reflect.DeepEqual(v.DiffFromPrev.Added, []string{"n13"}) {
		t.Errorf("diff.Added = %v, want [n13]", v.DiffFromPrev.Added)
	}
	if !reflect.DeepEqual(v.DiffFromPrev.Removed, []string{"n11"}) {
		t.Errorf("diff.Removed = %v, want [n11]", v.DiffFromPrev.Removed)
	}

	stored, err := reg.GetVersion(ctx, fullFeaturedRef, "1.2.0")
	if err != nil {
		t.Fatalf("GetVersion(1.2.0): %v", err)
	}
	if !reflect.DeepEqual(stored.DiffFromPrev, v.DiffFromPrev) {
		t.Errorf("persisted diff %+v != returned diff %+v", stored.DiffFromPrev, v.DiffFromPrev)
	}

	diff, err := reg.GetDiff(ctx, fullFeaturedRef, "1.1.1", "1.2.0")
	if err != nil {
		t.Fatalf("GetDiff(1.1.1 -> 1.2.0): %v", err)
	}
	if !reflect.DeepEqual(*diff, v.DiffFromPrev) {
		t.Errorf("GetDiff %+v != registered diff %+v", *diff, v.DiffFromPrev)
	}
}

// 版本链上 ListVersions 按 semver 数值序（非字典序），且非相邻版本对的
// GetDiff 被拒绝（diff_from_prev 只持久化相邻对）。
func TestVersionChainListOrderAndNonAdjacentDiff(t *testing.T) {
	reg := newRegistry(t)
	ctx := context.Background()
	registerOK(t, reg, loadFullFeatured(t))             // 1.1.1
	registerOK(t, reg, patchRankVariant(t))             // 1.1.2
	registerOK(t, reg, nodeAddRemoveVariant(t))         // 1.2.0
	registerOK(t, reg, versionOnlyVariant(t, "1.10.0")) // 1.10.0：字典序会排错的版本号

	versions, err := reg.ListVersions(ctx, fullFeaturedRef)
	if err != nil {
		t.Fatalf("ListVersions: %v", err)
	}
	var got []string
	for _, v := range versions {
		got = append(got, v.Version)
	}
	want := []string{"1.1.1", "1.1.2", "1.2.0", "1.10.0"}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("ListVersions order = %v, want %v", got, want)
	}

	// 1.1.1 → 1.2.0 非相邻（中间隔 1.1.2）→ 拒绝。
	if _, err := reg.GetDiff(ctx, fullFeaturedRef, "1.1.1", "1.2.0"); err == nil {
		t.Error("GetDiff on non-adjacent pair (1.1.1 -> 1.2.0) succeeded, want error")
	}
	// 不存在的 toVersion → ErrVersionNotFound。
	if _, err := reg.GetDiff(ctx, fullFeaturedRef, "1.2.0", "9.9.9"); !errors.Is(err, registry.ErrVersionNotFound) {
		t.Errorf("GetDiff to unknown version err = %v, want ErrVersionNotFound", err)
	}
}

// ---- trust_score 存取 ----

// Scenario: trust_score 读写。
func TestTrustScoreReadWrite(t *testing.T) {
	reg := newRegistry(t)
	ctx := context.Background()
	registerOK(t, reg, loadFullFeatured(t))

	if err := reg.SetTrustScore(ctx, fullFeaturedRef, 0.94); err != nil {
		t.Fatalf("SetTrustScore(0.94): %v", err)
	}
	score, err := reg.GetTrustScore(ctx, fullFeaturedRef)
	if err != nil {
		t.Fatalf("GetTrustScore: %v", err)
	}
	if score != 0.94 {
		t.Errorf("trust_score = %v, want 0.94", score)
	}
	skill, err := reg.GetSkill(ctx, fullFeaturedRef)
	if err != nil {
		t.Fatalf("GetSkill: %v", err)
	}
	if skill.TrustScore != 0.94 {
		t.Errorf("GetSkill().TrustScore = %v, want 0.94", skill.TrustScore)
	}
}

// Scenario: 越界 trust_score 被拒绝。
func TestTrustScoreOutOfRange(t *testing.T) {
	reg := newRegistry(t)
	ctx := context.Background()
	registerOK(t, reg, loadFullFeatured(t))

	for _, bad := range []float64{1.2, -0.1} {
		if err := reg.SetTrustScore(ctx, fullFeaturedRef, bad); !errors.Is(err, registry.ErrTrustScoreRange) {
			t.Errorf("SetTrustScore(%v) err = %v, want ErrTrustScoreRange", bad, err)
		}
	}
	// 越界写入不得污染已有值。
	if score, err := reg.GetTrustScore(ctx, fullFeaturedRef); err != nil || score != 0 {
		t.Errorf("trust_score after rejected writes = (%v, %v), want (0, nil)", score, err)
	}

	if err := reg.SetTrustScore(ctx, "unknown@nowhere", 0.5); !errors.Is(err, registry.ErrSkillNotFound) {
		t.Errorf("SetTrustScore(unknown skill) err = %v, want ErrSkillNotFound", err)
	}
	if _, err := reg.GetTrustScore(ctx, "unknown@nowhere"); !errors.Is(err, registry.ErrSkillNotFound) {
		t.Errorf("GetTrustScore(unknown skill) err = %v, want ErrSkillNotFound", err)
	}
}

// ---- 版本状态机 ----

// Scenario: 影子回放通过后发布（合法迁移全路径 draft→trialing→published→deprecated
// 与 trialing→draft 回退）。
func TestStatusMachineLegalTransitions(t *testing.T) {
	reg := newRegistry(t)
	registerOK(t, reg, loadFullFeatured(t))
	ref, ver := fullFeaturedRef, "1.1.1"

	steps := []struct {
		to skillpkg.Status
		ev *registry.ShadowReplayEvidence
	}{
		{skillpkg.StatusTrialing, nil},
		{skillpkg.StatusDraft, nil}, // trialing→draft 回退（回结晶）
		{skillpkg.StatusTrialing, nil},
		{skillpkg.StatusPublished, passingEvidence()},
		{skillpkg.StatusDeprecated, nil},
	}
	for _, s := range steps {
		mustTransition(t, reg, ref, ver, s.to, s.ev)
		if got := statusOf(t, reg, ref, ver); got != s.to {
			t.Fatalf("status after transition = %s, want %s", got, s.to)
		}
	}
}

// Scenario: 跳过影子回放的发布被拒绝（draft→published 跳级）+ 全部非法迁移矩阵。
func TestStatusMachineIllegalTransitions(t *testing.T) {
	all := []skillpkg.Status{
		skillpkg.StatusDraft, skillpkg.StatusTrialing,
		skillpkg.StatusPublished, skillpkg.StatusDeprecated,
	}
	legal := map[skillpkg.Status]map[skillpkg.Status]bool{
		skillpkg.StatusDraft:     {skillpkg.StatusTrialing: true},
		skillpkg.StatusTrialing:  {skillpkg.StatusPublished: true, skillpkg.StatusDraft: true},
		skillpkg.StatusPublished: {skillpkg.StatusDeprecated: true},
		// deprecated 是终态：任意迁出均非法。
	}

	for _, from := range all {
		for _, to := range all {
			if legal[from][to] {
				continue
			}
			t.Run(string(from)+"_to_"+string(to), func(t *testing.T) {
				reg := newRegistry(t)
				registerOK(t, reg, loadFullFeatured(t))
				walkToStatus(t, reg, fullFeaturedRef, "1.1.1", from)

				err := reg.TransitionStatus(context.Background(), fullFeaturedRef, "1.1.1", to, passingEvidence())
				if !errors.Is(err, registry.ErrIllegalTransition) {
					t.Fatalf("transition %s -> %s err = %v, want ErrIllegalTransition", from, to, err)
				}
				if got := statusOf(t, reg, fullFeaturedRef, "1.1.1"); got != from {
					t.Errorf("status after rejected transition = %s, want unchanged %s", got, from)
				}
			})
		}
	}
}

func TestTransitionUnknownVersion(t *testing.T) {
	reg := newRegistry(t)
	err := reg.TransitionStatus(context.Background(), "unknown@nowhere", "1.0.0", skillpkg.StatusTrialing, nil)
	if !errors.Is(err, registry.ErrVersionNotFound) {
		t.Fatalf("TransitionStatus(unknown version) err = %v, want ErrVersionNotFound", err)
	}
}

// ---- SiteMemory 关联 ----

// Scenario: SiteMemory 写入与按域查询（含 upsert 与未知 domain）。
func TestSiteMemoryPutGet(t *testing.T) {
	reg := newRegistry(t)
	ctx := context.Background()

	mem := registry.SiteMemory{Domain: "ecom-x.example", BestTier: "T2", BestIdentity: "profile-7"}
	if err := reg.PutSiteMemory(ctx, mem); err != nil {
		t.Fatalf("PutSiteMemory: %v", err)
	}
	got, err := reg.GetSiteMemory(ctx, "ecom-x.example")
	if err != nil {
		t.Fatalf("GetSiteMemory: %v", err)
	}
	if *got != mem {
		t.Errorf("GetSiteMemory = %+v, want %+v", *got, mem)
	}

	// 同 domain 重写为 upsert 更新。
	mem2 := registry.SiteMemory{Domain: "ecom-x.example", BestTier: "T1", BestIdentity: "profile-9"}
	if err := reg.PutSiteMemory(ctx, mem2); err != nil {
		t.Fatalf("PutSiteMemory(upsert): %v", err)
	}
	got, err = reg.GetSiteMemory(ctx, "ecom-x.example")
	if err != nil {
		t.Fatalf("GetSiteMemory after upsert: %v", err)
	}
	if *got != mem2 {
		t.Errorf("GetSiteMemory after upsert = %+v, want %+v", *got, mem2)
	}

	if _, err := reg.GetSiteMemory(ctx, "unknown.example"); !errors.Is(err, registry.ErrSiteMemoryNotFound) {
		t.Errorf("GetSiteMemory(unknown domain) err = %v, want ErrSiteMemoryNotFound", err)
	}
}

// Scenario: 按技能站点关联查询（manifest.site → SITE_MEMORY）。
func TestSiteMemoryForSkill(t *testing.T) {
	reg := newRegistry(t)
	ctx := context.Background()
	registerOK(t, reg, loadFullFeatured(t)) // manifest.site = ecom-x.example

	// 站点记忆尚未写入 → ErrSiteMemoryNotFound。
	if _, err := reg.GetSiteMemoryForSkill(ctx, fullFeaturedRef); !errors.Is(err, registry.ErrSiteMemoryNotFound) {
		t.Errorf("GetSiteMemoryForSkill before put err = %v, want ErrSiteMemoryNotFound", err)
	}

	mem := registry.SiteMemory{Domain: fullFeaturedSite, BestTier: "T2", BestIdentity: "profile-7"}
	if err := reg.PutSiteMemory(ctx, mem); err != nil {
		t.Fatalf("PutSiteMemory: %v", err)
	}
	got, err := reg.GetSiteMemoryForSkill(ctx, fullFeaturedRef)
	if err != nil {
		t.Fatalf("GetSiteMemoryForSkill: %v", err)
	}
	if *got != mem {
		t.Errorf("GetSiteMemoryForSkill = %+v, want %+v", *got, mem)
	}

	if _, err := reg.GetSiteMemoryForSkill(ctx, "unknown@nowhere"); !errors.Is(err, registry.ErrSkillNotFound) {
		t.Errorf("GetSiteMemoryForSkill(unknown skill) err = %v, want ErrSkillNotFound", err)
	}
}

// ---- 查询未知实体的哨兵错误 ----

func TestGetUnknownSkillAndVersion(t *testing.T) {
	reg := newRegistry(t)
	ctx := context.Background()
	registerOK(t, reg, loadFullFeatured(t))

	if _, err := reg.GetSkill(ctx, "unknown@nowhere"); !errors.Is(err, registry.ErrSkillNotFound) {
		t.Errorf("GetSkill(unknown) err = %v, want ErrSkillNotFound", err)
	}
	if _, err := reg.GetVersion(ctx, fullFeaturedRef, "9.9.9"); !errors.Is(err, registry.ErrVersionNotFound) {
		t.Errorf("GetVersion(unknown version) err = %v, want ErrVersionNotFound", err)
	}
	if _, err := reg.ListVersions(ctx, "unknown@nowhere"); !errors.Is(err, registry.ErrSkillNotFound) {
		t.Errorf("ListVersions(unknown) err = %v, want ErrSkillNotFound", err)
	}
}
