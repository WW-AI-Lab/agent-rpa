package locator_test

// 存储行为单测（任务 3.2/3.3，spec「定位器派生索引与节点级查询」
// 「命中率统计接收」）。外部测试包 + 只经 Store 接口访问生产路径；
// 裸 SQL 连接（storeOpenRaw）只用于测试侧的注入与行级断言。
// 辅助函数带 store 前缀，避免与同包其他测试文件符号冲突。

import (
	"context"
	"database/sql"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/WW-AI-Lab/Agent-RPA/internal/locator"
	"github.com/WW-AI-Lab/Agent-RPA/internal/registry"
	"github.com/WW-AI-Lab/Agent-RPA/pkg/skillpkg"

	_ "modernc.org/sqlite"
)

const (
	storeSkillRef1 = "login-search-compare@ecom-x"
	storeSkillRef2 = "checkout-flow@ecom-y"
)

// storeEnv 是双连接共库的测试环境：registry 与 locator 各持独立连接打开
// 同一数据库文件——正是生产形态（design D3 同 DSN 独立连接方案）。
// 内存库每个连接是独立数据库、双连接不共享数据，故必须用临时文件 DSN。
type storeEnv struct {
	dsn   string
	reg   registry.Registry
	store locator.Store
}

func storeNewEnv(t *testing.T) *storeEnv {
	t.Helper()
	dsn := filepath.Join(t.TempDir(), "praxis.db")
	reg, err := registry.OpenSQLite(dsn)
	if err != nil {
		t.Fatalf("registry.OpenSQLite(%s): %v", dsn, err)
	}
	t.Cleanup(func() { reg.Close() })
	st, err := locator.OpenSQLite(dsn, reg)
	if err != nil {
		t.Fatalf("locator.OpenSQLite(%s): %v", dsn, err)
	}
	t.Cleanup(func() { st.Close() })
	return &storeEnv{dsn: dsn, reg: reg, store: st}
}

// storeOpenRaw 打开测试自持的第三个连接：漂移注入与行级断言专用，
// 生产代码不走这条路。
func storeOpenRaw(t *testing.T, dsn string) *sql.DB {
	t.Helper()
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		t.Fatalf("open raw sqlite %s: %v", dsn, err)
	}
	db.SetMaxOpenConns(1)
	if _, err := db.Exec(`PRAGMA busy_timeout = 5000`); err != nil {
		t.Fatalf("raw busy_timeout: %v", err)
	}
	t.Cleanup(func() { db.Close() })
	return db
}

func storeLoadFullFeatured(t *testing.T) []byte {
	t.Helper()
	path := filepath.Join("..", "..", "pkg", "skillpkg", "testdata", "valid", "full-featured.json")
	doc, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read testdata %s: %v", path, err)
	}
	return doc
}

func storeDocToMap(t *testing.T, doc []byte) map[string]any {
	t.Helper()
	var m map[string]any
	if err := json.Unmarshal(doc, &m); err != nil {
		t.Fatalf("unmarshal doc: %v", err)
	}
	return m
}

func storeMapToDoc(t *testing.T, m map[string]any) []byte {
	t.Helper()
	doc, err := json.Marshal(m)
	if err != nil {
		t.Fatalf("marshal doc: %v", err)
	}
	return doc
}

func storeSetVersion(t *testing.T, m map[string]any, version string) {
	t.Helper()
	m["manifest"].(map[string]any)["version"] = version
}

func storeGraphNodes(t *testing.T, m map[string]any) map[string]any {
	t.Helper()
	return m["action_graph"].(map[string]any)["nodes"].(map[string]any)
}

// storeAppendHealEntry 追加指向新版本的 heal_history 条目
// （patch 版本 + 非空 diff 时 CheckVersionIncrement 强制要求）。
func storeAppendHealEntry(t *testing.T, m map[string]any, step, fromVer, toVer string) {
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

// storePatchRankVariant 构造 full-featured 的 1.1.2 patch 变体：
// 仅调整节点 n2 的 ax 定位器 rank（0.9 → 0.95），附 heal_history 条目
// （参考 registry_test.go 的 patchRankVariant 模式）。
func storePatchRankVariant(t *testing.T) []byte {
	t.Helper()
	m := storeDocToMap(t, storeLoadFullFeatured(t))
	storeSetVersion(t, m, "1.1.2")
	locs := storeGraphNodes(t, m)["n2"].(map[string]any)["target_locators"].([]any)
	locs[0].(map[string]any)["rank"] = 0.95 // ax 定位器
	storeAppendHealEntry(t, m, "n2", "1.1.1", "1.1.2")
	return storeMapToDoc(t, m)
}

// storeSecondSkillVariant 把 full-featured 改写为第二个技能（改 skill_ref 与
// site）：其 n4/n6 天然与第一个技能共用 {css, button[type=submit]}，
// 正是 spec「按 kind/value 检索使用方」需要的双技能共用定位器形态。
func storeSecondSkillVariant(t *testing.T) []byte {
	t.Helper()
	m := storeDocToMap(t, storeLoadFullFeatured(t))
	man := m["manifest"].(map[string]any)
	man["skill_ref"] = storeSkillRef2
	man["site"] = "ecom-y.example"
	return storeMapToDoc(t, m)
}

func storeRegisterAndIndex(t *testing.T, env *storeEnv, doc []byte) *registry.SkillVersion {
	t.Helper()
	ctx := context.Background()
	sv, err := env.reg.RegisterVersion(ctx, doc)
	if err != nil {
		t.Fatalf("RegisterVersion: %v", err)
	}
	if err := env.store.IndexVersion(ctx, sv.SkillRef, sv.Version); err != nil {
		t.Fatalf("IndexVersion(%s@%s): %v", sv.SkillRef, sv.Version, err)
	}
	return sv
}

// TestStoreFindUsagesAcrossSkills 覆盖 spec「按 kind/value 检索使用方」scenario：
// 两个技能都使用 {css, button[type=submit]}（full-featured 的 n4/n6），
// 入索引后按该 (kind, value) 查询返回覆盖两个 skill_ref 的全部使用方。
func TestStoreFindUsagesAcrossSkills(t *testing.T) {
	env := storeNewEnv(t)
	storeRegisterAndIndex(t, env, storeLoadFullFeatured(t))
	storeRegisterAndIndex(t, env, storeSecondSkillVariant(t))

	got, err := env.store.FindUsages(context.Background(), skillpkg.LocatorCSS, "button[type=submit]")
	if err != nil {
		t.Fatalf("FindUsages: %v", err)
	}
	want := []locator.Usage{
		{SkillRef: storeSkillRef2, Version: "1.1.1", NodeID: "n4"},
		{SkillRef: storeSkillRef2, Version: "1.1.1", NodeID: "n6"},
		{SkillRef: storeSkillRef1, Version: "1.1.1", NodeID: "n4"},
		{SkillRef: storeSkillRef1, Version: "1.1.1", NodeID: "n6"},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("FindUsages = %+v, want %+v", got, want)
	}
}

// TestStoreListNodeLocatorsAfterIndexVersion 覆盖 spec「版本入索引后节点级可见」
// scenario：IndexVersion 后按 (skill_ref, node_id) 查询返回 n5 全部
// target_locators 的 kind/value/rank，无统计时计数为零。
func TestStoreListNodeLocatorsAfterIndexVersion(t *testing.T) {
	env := storeNewEnv(t)
	storeRegisterAndIndex(t, env, storeLoadFullFeatured(t))

	got, err := env.store.ListNodeLocators(context.Background(), storeSkillRef1, "n5")
	if err != nil {
		t.Fatalf("ListNodeLocators: %v", err)
	}
	// Stats 保持零值即「无统计时计数为零」。
	want := []locator.IndexedLocator{
		{Version: "1.1.1", Kind: skillpkg.LocatorAX, Value: "role=combobox,name~=搜索", Rank: 0.9},
		{Version: "1.1.1", Kind: skillpkg.LocatorCSS, Value: "input#search", Rank: 0.6},
		{Version: "1.1.1", Kind: skillpkg.LocatorVisual, Value: "anchor:magnifier-left-input", Rank: 0.3},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("ListNodeLocators(n5) = %+v, want %+v", got, want)
	}
}

// TestStoreRecordHitAccumulates 覆盖 spec「命中反馈被累积」scenario：
// 对某身份连续 RecordHit 三次后，窗口内命中/尝试计数各为 3。
func TestStoreRecordHitAccumulates(t *testing.T) {
	env := storeNewEnv(t)
	storeRegisterAndIndex(t, env, storeLoadFullFeatured(t))
	ctx := context.Background()

	id := locator.LocatorIdentity{
		SkillRef: storeSkillRef1,
		NodeID:   "n5",
		Kind:     skillpkg.LocatorAX,
		Value:    "role=combobox,name~=搜索",
	}
	for i := 0; i < 3; i++ {
		if err := env.store.RecordHit(ctx, id); err != nil {
			t.Fatalf("RecordHit #%d: %v", i+1, err)
		}
	}

	got := storeStatsOf(t, env, id)
	if want := (locator.Stats{Hits: 3, Attempts: 3}); got != want {
		t.Errorf("Stats after 3 hits = %+v, want %+v", got, want)
	}
}

// TestStoreRecordWindowRolling 覆盖窗口滚动（spec「滑动窗口淘汰旧样本」的
// 存储面）：共 WindowSize+5 次上报（前 5 次 hit 其余 miss）后，
// 计数只反映窗口内样本——最旧的 5 个 hit 被淘汰。
func TestStoreRecordWindowRolling(t *testing.T) {
	env := storeNewEnv(t)
	storeRegisterAndIndex(t, env, storeLoadFullFeatured(t))
	ctx := context.Background()

	id := locator.LocatorIdentity{
		SkillRef: storeSkillRef1,
		NodeID:   "n2",
		Kind:     skillpkg.LocatorAX,
		Value:    "role=textbox,name~=用户名",
	}
	for i := 0; i < 5; i++ {
		if err := env.store.RecordHit(ctx, id); err != nil {
			t.Fatalf("RecordHit #%d: %v", i+1, err)
		}
	}
	for i := 0; i < locator.WindowSize; i++ {
		if err := env.store.RecordMiss(ctx, id); err != nil {
			t.Fatalf("RecordMiss #%d: %v", i+1, err)
		}
	}

	got := storeStatsOf(t, env, id)
	if got.Attempts != locator.WindowSize {
		t.Errorf("Attempts = %d, want 窗口容量 %d", got.Attempts, locator.WindowSize)
	}
	if got.Hits != 0 {
		t.Errorf("Hits = %d, want 0（最旧 5 个 hit 已被淘汰）", got.Hits)
	}
}

// TestStoreRecordUnavailableDegrades 覆盖 spec「仓库不可用时馈入失败不影响
// 调用方」scenario：存储关闭后 RecordHit/RecordMiss 返回可忽略的错误——
// 测试本体正常走完即证明无 panic、调用方流程可继续。
func TestStoreRecordUnavailableDegrades(t *testing.T) {
	env := storeNewEnv(t)
	storeRegisterAndIndex(t, env, storeLoadFullFeatured(t))
	if err := env.store.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}

	id := locator.LocatorIdentity{
		SkillRef: storeSkillRef1,
		NodeID:   "n5",
		Kind:     skillpkg.LocatorAX,
		Value:    "role=combobox,name~=搜索",
	}
	if err := env.store.RecordHit(context.Background(), id); err == nil {
		t.Error("RecordHit on closed store: want error, got nil")
	}
	if err := env.store.RecordMiss(context.Background(), id); err == nil {
		t.Error("RecordMiss on closed store: want error, got nil")
	}
}

// TestStoreIndexVersionIdempotent 守护 IndexVersion 的幂等语义：
// 同版本索引两次，行数不翻倍（旧行整体替换而非叠加）。
func TestStoreIndexVersionIdempotent(t *testing.T) {
	env := storeNewEnv(t)
	sv := storeRegisterAndIndex(t, env, storeLoadFullFeatured(t))
	if err := env.store.IndexVersion(context.Background(), sv.SkillRef, sv.Version); err != nil {
		t.Fatalf("second IndexVersion: %v", err)
	}

	raw := storeOpenRaw(t, env.dsn)
	var n int
	if err := raw.QueryRow(
		`SELECT COUNT(*) FROM locator_index WHERE skill_ref = ? AND version = ?`,
		sv.SkillRef, sv.Version).Scan(&n); err != nil {
		t.Fatalf("count index rows: %v", err)
	}
	// full-featured 交互节点定位器数：n2:2 + n3:2 + n4:2 + n5:3 + n6:2 = 11。
	if want := 11; n != want {
		t.Errorf("index rows after double IndexVersion = %d, want %d", n, want)
	}
}

// storeStatsOf 经 ListNodeLocators 取某身份的统计快照（走生产查询面）。
func storeStatsOf(t *testing.T, env *storeEnv, id locator.LocatorIdentity) locator.Stats {
	t.Helper()
	locs, err := env.store.ListNodeLocators(context.Background(), id.SkillRef, id.NodeID)
	if err != nil {
		t.Fatalf("ListNodeLocators: %v", err)
	}
	for _, l := range locs {
		if l.Kind == id.Kind && l.Value == id.Value {
			return l.Stats
		}
	}
	t.Fatalf("locator (%s, %q) not found on node %s", id.Kind, id.Value, id.NodeID)
	return locator.Stats{}
}
