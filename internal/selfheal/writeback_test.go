// writeback_test.go 覆盖回写升版编排与状态处置 scenario（tasks 2.2/2.3/2.4；
// design D6/D7，spec「回写升版与审计」「回写版本状态处置」）：patch 级快速
// 发布、L3 门禁分支、统计知会步级语义、版本号纯函数与脱敏留痕。
package selfheal

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/WW-AI-Lab/Agent-RPA/internal/cognition"
	"github.com/WW-AI-Lab/Agent-RPA/pkg/skillpkg"
)

func TestWritebackL1PatchVersionPublished(t *testing.T) {
	base := wbBasePackage(t)
	store := newFakeStore()
	store.seed(t, mustMarshal(t, base), skillpkg.StatusPublished)
	c := newWBCoordinator(Deps{Registry: store})

	f := wbFailure(base)
	out := &levelOutcome{
		Plan:   rankPromotionPlan(),
		Change: "promote css locator #submit",
	}
	version, err := c.writeBack(context.Background(), f, LevelL1, out)
	if err != nil {
		t.Fatalf("writeBack err = %v", err)
	}
	// 仅 rank 变化 → RequiredBump = patch → 至少 patch 递增。
	if version != "1.2.4" {
		t.Fatalf("version = %q，want 1.2.4", version)
	}

	sv := store.mustGet(t, wbSkillRef, version)
	// patch 版以修复 Run 为影子回放等价凭据快速发布（design D7）。
	if sv.ver.Status != skillpkg.StatusPublished {
		t.Fatalf("状态 = %s，want published", sv.ver.Status)
	}
	if sv.evidence == nil || sv.evidence.RunRef != c.RunID() || !sv.evidence.AllAssertions {
		t.Fatalf("evidence = %+v，want RunRef == %q 且全断言通过", sv.evidence, c.RunID())
	}

	next, perr := skillpkg.Parse(sv.ver.Document)
	if perr != nil {
		t.Fatalf("解析回写文档: %v", perr)
	}
	hist := next.Provenance.HealHistory
	if len(hist) != 1 {
		t.Fatalf("heal_history 条数 = %d，want 1", len(hist))
	}
	rec := hist[0]
	if rec.Level != "L1" || rec.Step != "n2" {
		t.Fatalf("heal record = %+v", rec)
	}
	// hasHealEntryFor 的机器强制后缀规则（semver.go）。
	if !strings.HasSuffix(rec.Version, "-> "+version) || rec.Version != "1.2.3 -> 1.2.4" {
		t.Fatalf("record.Version = %q，want \"1.2.3 -> 1.2.4\"", rec.Version)
	}
	if rec.At != "2026-07-11T08:30:00Z" {
		t.Fatalf("record.At = %q，want 注入时钟的 RFC3339", rec.At)
	}
}

// wbL3Outcome 构造 L3 回写载荷：insert n3 的 patch 应用产物（diff 含节点新增）。
func wbL3Outcome(t *testing.T, base *skillpkg.SkillPackage) *levelOutcome {
	t.Helper()
	res, err := applyPatchTransactional(base, insertConfirmPatch())
	if err != nil {
		t.Fatalf("构造 L3 产物: %v", err)
	}
	return &levelOutcome{Patched: res.Next, Change: "插入确认步骤 n3"}
}

func TestWritebackL3MinorGatePublished(t *testing.T) {
	base := wbBasePackage(t)
	store := newFakeStore()
	store.seed(t, mustMarshal(t, base), skillpkg.StatusPublished)
	gate := &fakeGate{published: true}
	c := newWBCoordinator(Deps{Registry: store, Gate: gate})

	version, err := c.writeBack(context.Background(), wbFailure(base), LevelL3, wbL3Outcome(t, base))
	if err != nil {
		t.Fatalf("writeBack err = %v", err)
	}
	// 节点新增 → RequiredBump = minor（spec「L3 修复按 RequiredBump 升版」）。
	if version != "1.3.0" {
		t.Fatalf("version = %q，want 1.3.0", version)
	}
	if len(gate.calls) != 1 || gate.calls[0] != (gateCall{wbSkillRef, "1.3.0"}) {
		t.Fatalf("gate.calls = %+v，want 一次 (demo@site, 1.3.0)", gate.calls)
	}

	sv := store.mustGet(t, wbSkillRef, version)
	if len(sv.ver.DiffFromPrev.Added) != 1 || sv.ver.DiffFromPrev.Added[0] != "n3" {
		t.Fatalf("持久化 diff.Added = %v，want [n3]", sv.ver.DiffFromPrev.Added)
	}
	next, _ := skillpkg.Parse(sv.ver.Document)
	if got := next.Provenance.HealHistory[len(next.Provenance.HealHistory)-1].Level; got != "L3" {
		t.Fatalf("heal record level = %q，want L3", got)
	}
}

func TestWritebackL3GateFailedEscalates(t *testing.T) {
	base := wbBasePackage(t)
	store := newFakeStore()
	store.seed(t, mustMarshal(t, base), skillpkg.StatusPublished)
	gate := &fakeGate{published: false}
	var events []cognition.EscalationEvent
	c := newWBCoordinator(Deps{
		Registry:     store,
		Gate:         gate,
		OnEscalation: func(ev cognition.EscalationEvent) { events = append(events, ev) },
	})

	version, err := c.writeBack(context.Background(), wbFailure(base), LevelL3, wbL3Outcome(t, base))
	var gerr *GateFailedError
	if !errors.As(err, &gerr) {
		t.Fatalf("err = %v，want *GateFailedError", err)
	}
	if version != "1.3.0" || gerr.Version != "1.3.0" {
		t.Fatalf("version = %q / gerr.Version = %q，want 1.3.0", version, gerr.Version)
	}

	// fake gate 不迁移状态：版本停留 draft（真实 Gate 契约自管
	// trialing→draft 回退，本函数不补偿——design D7）。
	if sv := store.mustGet(t, wbSkillRef, version); sv.ver.Status != skillpkg.StatusDraft {
		t.Fatalf("状态 = %s，want draft", sv.ver.Status)
	}

	if len(events) != 1 {
		t.Fatalf("升级事件数 = %d，want 1", len(events))
	}
	ev := events[0]
	if ev.RunID != c.RunID() || ev.RequestType != cognition.RequestRepairSubflow {
		t.Fatalf("event = %+v", ev)
	}
	if !strings.Contains(ev.Reason, "1.3.0") || !strings.Contains(ev.Reason, "门禁") {
		t.Fatalf("event.Reason = %q，want 含版本与门禁失败原因", ev.Reason)
	}
	if !ev.At.Equal(wbClock()) {
		t.Fatalf("event.At = %v，want 注入时钟", ev.At)
	}
}

func TestWritebackL3GateMissingLeavesDraft(t *testing.T) {
	base := wbBasePackage(t)
	store := newFakeStore()
	store.seed(t, mustMarshal(t, base), skillpkg.StatusPublished)
	c := newWBCoordinator(Deps{Registry: store}) // Gate 未注入

	version, err := c.writeBack(context.Background(), wbFailure(base), LevelL3, wbL3Outcome(t, base))
	var werr *WritebackError
	if !errors.As(err, &werr) || !errors.Is(err, ErrDependencyMissing) {
		t.Fatalf("err = %v，want *WritebackError wrapping ErrDependencyMissing", err)
	}
	// 版本已入库（返回非空）但停留 draft，等待人工/门禁补齐。
	if version != "1.3.0" {
		t.Fatalf("version = %q，want 1.3.0", version)
	}
	if sv := store.mustGet(t, wbSkillRef, version); sv.ver.Status != skillpkg.StatusDraft {
		t.Fatalf("状态 = %s，want draft", sv.ver.Status)
	}
}

func TestWritebackStatsStepLevelSemantics(t *testing.T) {
	base := wbBasePackage(t)
	store := newFakeStore()
	store.seed(t, mustMarshal(t, base), skillpkg.StatusPublished)
	stats := &recStats{}
	c := newWBCoordinator(Deps{Registry: store, Stats: stats})

	f := wbFailure(base) // 束内 2 个定位器全 miss
	hit := skillpkg.Locator{Kind: skillpkg.LocatorVisual, Value: "anchor:submit-btn", Rank: 0.3}
	out := &levelOutcome{
		Plan:       rankPromotionPlan(),
		HitLocator: &hit, // 束外修复命中：不在原束 → 原束全部计 miss
		Change:     "束外 visual 锚点修复",
	}
	if _, err := c.writeBack(context.Background(), f, LevelL1, out); err != nil {
		t.Fatalf("writeBack err = %v", err)
	}
	c.waitStats()

	// 步级语义：底层重试不重复计数——每个非命中定位器恰一次 miss、
	// 命中定位器恰一次 hit。
	if len(stats.misses) != 2 {
		t.Fatalf("miss 数 = %d，want 2", len(stats.misses))
	}
	for _, m := range stats.misses {
		if m.SkillRef != wbSkillRef || m.NodeID != "n2" {
			t.Fatalf("miss identity = %+v", m)
		}
	}
	if len(stats.hits) != 1 {
		t.Fatalf("hit 数 = %d，want 1", len(stats.hits))
	}
	h := stats.hits[0]
	if h.SkillRef != wbSkillRef || h.NodeID != "n2" || h.Kind != skillpkg.LocatorVisual || h.Value != hit.Value {
		t.Fatalf("hit identity = %+v", h)
	}
}

func TestWritebackStatsFailureIgnored(t *testing.T) {
	base := wbBasePackage(t)
	store := newFakeStore()
	store.seed(t, mustMarshal(t, base), skillpkg.StatusPublished)
	stats := &recStats{err: errors.New("stats store unavailable")}
	c := newWBCoordinator(Deps{Registry: store, Stats: stats})

	hit := skillpkg.Locator{Kind: skillpkg.LocatorCSS, Value: "#submit", Rank: 0.95}
	out := &levelOutcome{Plan: rankPromotionPlan(), HitLocator: &hit, Change: "promote"}
	version, err := c.writeBack(context.Background(), wbFailure(base), LevelL1, out)
	c.waitStats()
	// 馈入失败降级忽略：回写结果不受影响（spec 统计 scenario）。
	if err != nil || version != "1.2.4" {
		t.Fatalf("(version, err) = (%q, %v)，want 统计失败不影响回写", version, err)
	}
	// hit 与原束定位器同身份：原束 2 个中 1 个命中 → miss 仅 1 次。
	if len(stats.misses) != 1 || len(stats.hits) != 1 {
		t.Fatalf("(miss, hit) = (%d, %d)，want (1, 1)", len(stats.misses), len(stats.hits))
	}
}

func TestWritebackMissingPayloadFails(t *testing.T) {
	base := wbBasePackage(t)
	store := newFakeStore()
	store.seed(t, mustMarshal(t, base), skillpkg.StatusPublished)
	c := newWBCoordinator(Deps{Registry: store})

	_, err := c.writeBack(context.Background(), wbFailure(base), LevelL2, &levelOutcome{})
	var werr *WritebackError
	if !errors.As(err, &werr) || !errors.Is(err, ErrDependencyMissing) {
		t.Fatalf("err = %v，want *WritebackError wrapping ErrDependencyMissing", err)
	}
	if n := store.versionCount(wbSkillRef); n != 1 {
		t.Fatalf("store 版本数 = %d，want 1（失败路径零写入）", n)
	}
}

func TestWritebackInvalidLevelAndMissingRegistry(t *testing.T) {
	base := wbBasePackage(t)
	store := newFakeStore()
	store.seed(t, mustMarshal(t, base), skillpkg.StatusPublished)

	var werr *WritebackError
	c := newWBCoordinator(Deps{Registry: store})
	if _, err := c.writeBack(context.Background(), wbFailure(base), Level("L9"), &levelOutcome{Plan: rankPromotionPlan()}); !errors.As(err, &werr) {
		t.Fatalf("非法级别 err = %v，want *WritebackError", err)
	}

	noReg := newWBCoordinator(Deps{})
	_, err := noReg.writeBack(context.Background(), wbFailure(base), LevelL1, &levelOutcome{Plan: rankPromotionPlan()})
	if !errors.As(err, &werr) || !errors.Is(err, ErrDependencyMissing) {
		t.Fatalf("无 registry err = %v，want *WritebackError wrapping ErrDependencyMissing", err)
	}
}

func TestWritebackChangeKeepsVaultPlaceholder(t *testing.T) {
	base := wbBasePackage(t) // io.secrets 已声明 %vault:site.password%
	store := newFakeStore()
	store.seed(t, mustMarshal(t, base), skillpkg.StatusPublished)
	c := newWBCoordinator(Deps{Registry: store})

	change := "更新登录输入定位器；输入值保持 %vault:site.password% 占位"
	out := &levelOutcome{Plan: rankPromotionPlan(), Change: change}
	version, err := c.writeBack(context.Background(), wbFailure(base), LevelL2, out)
	if err != nil {
		t.Fatalf("writeBack err = %v", err)
	}

	sv := store.mustGet(t, wbSkillRef, version)
	next, perr := skillpkg.Parse(sv.ver.Document)
	if perr != nil {
		t.Fatalf("解析回写文档: %v", perr)
	}
	rec := next.Provenance.HealHistory[len(next.Provenance.HealHistory)-1]
	// I-5：留痕原样保留占位，本包不解引用（spec「自愈留痕脱敏」）。
	if rec.Change != change {
		t.Fatalf("record.Change = %q，want 原样保留 %q", rec.Change, change)
	}
	if rec.Level != "L2" {
		t.Fatalf("record.Level = %q，want L2", rec.Level)
	}
}

func TestBumpVersionTable(t *testing.T) {
	cases := []struct {
		base string
		bump skillpkg.BumpKind
		want string
	}{
		{"1.2.3", skillpkg.BumpPatch, "1.2.4"},
		{"1.2.3", skillpkg.BumpMinor, "1.3.0"},
		{"1.2.3", skillpkg.BumpMajor, "2.0.0"},
		{"0.0.9", skillpkg.BumpPatch, "0.0.10"},
	}
	for _, tc := range cases {
		got, err := bumpVersion(tc.base, tc.bump)
		if err != nil || got != tc.want {
			t.Fatalf("bumpVersion(%q, %s) = (%q, %v)，want %q", tc.base, tc.bump, got, err, tc.want)
		}
	}

	for _, bad := range []struct {
		base string
		bump skillpkg.BumpKind
	}{
		{"1.2", skillpkg.BumpPatch},
		{"1.2.x", skillpkg.BumpPatch},
		{"1.2.3", skillpkg.BumpNone},
	} {
		if _, err := bumpVersion(bad.base, bad.bump); err == nil {
			t.Fatalf("bumpVersion(%q, %s) 应当报错", bad.base, bad.bump)
		}
	}

	// 自愈回写下限：none 钳到 patch，minor/major 保持（writeBack 第 4 步）。
	if atLeastPatch(skillpkg.BumpNone) != skillpkg.BumpPatch ||
		atLeastPatch(skillpkg.BumpMinor) != skillpkg.BumpMinor ||
		atLeastPatch(skillpkg.BumpMajor) != skillpkg.BumpMajor {
		t.Fatal("atLeastPatch 档位钳制不符合预期")
	}
}
