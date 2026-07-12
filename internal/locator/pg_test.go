package locator

// pg_test.go 覆盖 Store 的 Postgres 后端（service-mode 任务 4.1/4.3，
// spec service-mode「控制面存储演进为 Postgres（schema 不变）」与
// design D4 / Risks「存储后端切换正确性」）。
//
// 诚实性声明：本文件全部用例都跑在**真实 Postgres**上（经
// PRAXIS_TEST_POSTGRES_DSN 注入），不是 fake/内存后端；环境变量未设置时
// t.Skip。双后端对照用例中的 SQLite 侧是临时文件库（与 store_test.go 的
// 生产形态一致）。内部测试包：表结构等价断言需要读同包共享的
// locatorMigrations 变量（DDL 单源）。
//
// 测试隔离：每个用例经 CREATE SCHEMA + search_path 使用独立随机 schema
// （registry 与 locator 两个连接共享同一 search_path，即共库装配形态），
// cleanup 时 DROP SCHEMA CASCADE。

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/WW-AI-Lab/Agent-RPA/internal/registry"
	"github.com/WW-AI-Lab/Agent-RPA/pkg/skillpkg"
)

const (
	pgLocSkillRef1 = "login-search-compare@ecom-x"
	pgLocSkillRef2 = "checkout-flow@ecom-y"
)

func pgLocTestDSN(t *testing.T) string {
	t.Helper()
	dsn := os.Getenv("PRAXIS_TEST_POSTGRES_DSN")
	if dsn == "" {
		t.Skip("未设置 PRAXIS_TEST_POSTGRES_DSN，跳过真实 Postgres 用例。本地启动方式：\n" +
			`  docker run -d --rm -p 15432:5432 -e POSTGRES_PASSWORD=praxis -e POSTGRES_DB=praxis --name praxis-pg-test postgres:16-alpine` + "\n" +
			`  export PRAXIS_TEST_POSTGRES_DSN="postgres://postgres:praxis@127.0.0.1:15432/praxis?sslmode=disable"`)
	}
	return dsn
}

func pgLocNewSchema(t *testing.T) (dsn, schema string) {
	t.Helper()
	base := pgLocTestDSN(t)
	schema = fmt.Sprintf("praxis_loc_%d_%d", os.Getpid(), time.Now().UnixNano())

	admin, err := sql.Open("pgx", base)
	if err != nil {
		t.Fatalf("open admin postgres: %v", err)
	}
	if _, err := admin.Exec(`CREATE SCHEMA ` + schema); err != nil {
		admin.Close()
		t.Fatalf("create schema %s: %v", schema, err)
	}
	t.Cleanup(func() {
		if _, err := admin.Exec(`DROP SCHEMA ` + schema + ` CASCADE`); err != nil {
			t.Errorf("drop schema %s: %v", schema, err)
		}
		admin.Close()
	})

	sep := "?"
	if strings.Contains(base, "?") {
		sep = "&"
	}
	return base + sep + "search_path=" + schema, schema
}

// pgLocEnv 是共库装配形态的 Postgres 测试环境：registry 与 locator 各持
// 连接指向同一 schema（对照 store_test.go 的 storeEnv 双连接共库形态）。
type pgLocEnv struct {
	dsn    string
	schema string
	reg    registry.Registry
	store  Store
}

func pgLocNewEnv(t *testing.T) *pgLocEnv {
	t.Helper()
	dsn, schema := pgLocNewSchema(t)
	reg, err := registry.OpenPostgres(dsn)
	if err != nil {
		t.Fatalf("registry.OpenPostgres: %v", err)
	}
	t.Cleanup(func() { reg.Close() })
	st, err := OpenPostgres(dsn, reg)
	if err != nil {
		t.Fatalf("locator.OpenPostgres: %v", err)
	}
	t.Cleanup(func() { st.Close() })
	return &pgLocEnv{dsn: dsn, schema: schema, reg: reg, store: st}
}

// pgLocOpenRaw 打开测试自持的裸连接：漂移注入与行级断言专用。
func pgLocOpenRaw(t *testing.T, dsn string) *sql.DB {
	t.Helper()
	db, err := sql.Open("pgx", dsn)
	if err != nil {
		t.Fatalf("open raw postgres: %v", err)
	}
	t.Cleanup(func() { db.Close() })
	return db
}

func pgLocLoadFullFeatured(t *testing.T) []byte {
	t.Helper()
	path := filepath.Join("..", "..", "pkg", "skillpkg", "testdata", "valid", "full-featured.json")
	doc, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read testdata %s: %v", path, err)
	}
	return doc
}

// pgLocSecondSkillVariant 把 full-featured 改写为第二个技能（与
// store_test.go 的 storeSecondSkillVariant 同形态：n4/n6 天然与第一个技能
// 共用 {css, button[type=submit]}）。
func pgLocSecondSkillVariant(t *testing.T) []byte {
	t.Helper()
	var m map[string]any
	if err := json.Unmarshal(pgLocLoadFullFeatured(t), &m); err != nil {
		t.Fatalf("unmarshal doc: %v", err)
	}
	man := m["manifest"].(map[string]any)
	man["skill_ref"] = pgLocSkillRef2
	man["site"] = "ecom-y.example"
	doc, err := json.Marshal(m)
	if err != nil {
		t.Fatalf("marshal doc: %v", err)
	}
	return doc
}

func pgLocRegisterAndIndex(t *testing.T, reg registry.Registry, st Store, doc []byte) *registry.SkillVersion {
	t.Helper()
	ctx := context.Background()
	sv, err := reg.RegisterVersion(ctx, doc)
	if err != nil {
		t.Fatalf("RegisterVersion: %v", err)
	}
	if err := st.IndexVersion(ctx, sv.SkillRef, sv.Version); err != nil {
		t.Fatalf("IndexVersion(%s@%s): %v", sv.SkillRef, sv.Version, err)
	}
	return sv
}

// pgLocStatsOf 经 ListNodeLocators 取某身份的统计快照（走生产查询面）。
func pgLocStatsOf(t *testing.T, st Store, id LocatorIdentity) Stats {
	t.Helper()
	locs, err := st.ListNodeLocators(context.Background(), id.SkillRef, id.NodeID)
	if err != nil {
		t.Fatalf("ListNodeLocators: %v", err)
	}
	for _, l := range locs {
		if l.Kind == id.Kind && l.Value == id.Value {
			return l.Stats
		}
	}
	t.Fatalf("locator (%s, %q) not found on node %s", id.Kind, id.Value, id.NodeID)
	return Stats{}
}

// pgLocLocatorsEqual 比较 IndexedLocator 列表：rank 在 float32 精度上比较
// （Postgres REAL=float4 的类型差异，论证见 pg.go 文件头），其余字段逐字。
func pgLocLocatorsEqual(a, b []IndexedLocator) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i].Version != b[i].Version || a[i].Kind != b[i].Kind ||
			a[i].Value != b[i].Value || a[i].Stats != b[i].Stats {
			return false
		}
		if float32(a[i].Rank) != float32(b[i].Rank) {
			return false
		}
	}
	return true
}

// ---- 4.3 存储可移植契约测试 ----

// TestStoragePortabilityLocatorDualBackendRoundTrip 覆盖 scenario
// 「同 schema 双后端」的 locator 半边：同一份技能包在 SQLite（临时文件）
// 与真实 Postgres 各自入库入索引 + 上报同样的命中序列后，FindUsages /
// ListNodeLocators（含统计快照）双后端一致（rank 按 float32 精度比较）。
func TestStoragePortabilityLocatorDualBackendRoundTrip(t *testing.T) {
	ctx := context.Background()

	// SQLite 侧（参考实现，生产双连接共库形态）。
	liteDSN := filepath.Join(t.TempDir(), "praxis.db")
	liteReg, err := registry.OpenSQLite(liteDSN)
	if err != nil {
		t.Fatalf("registry.OpenSQLite: %v", err)
	}
	t.Cleanup(func() { liteReg.Close() })
	liteStore, err := OpenSQLite(liteDSN, liteReg)
	if err != nil {
		t.Fatalf("locator.OpenSQLite: %v", err)
	}
	t.Cleanup(func() { liteStore.Close() })

	// Postgres 侧。
	env := pgLocNewEnv(t)

	id := LocatorIdentity{
		SkillRef: pgLocSkillRef1,
		NodeID:   "n5",
		Kind:     skillpkg.LocatorAX,
		Value:    "role=combobox,name~=搜索",
	}
	type side struct {
		reg registry.Registry
		st  Store
	}
	for _, s := range []side{{liteReg, liteStore}, {env.reg, env.store}} {
		pgLocRegisterAndIndex(t, s.reg, s.st, pgLocLoadFullFeatured(t))
		pgLocRegisterAndIndex(t, s.reg, s.st, pgLocSecondSkillVariant(t))
		for i := 0; i < 3; i++ {
			if err := s.st.RecordHit(ctx, id); err != nil {
				t.Fatalf("RecordHit: %v", err)
			}
		}
		if err := s.st.RecordMiss(ctx, id); err != nil {
			t.Fatalf("RecordMiss: %v", err)
		}
	}

	uLite, err := liteStore.FindUsages(ctx, skillpkg.LocatorCSS, "button[type=submit]")
	if err != nil {
		t.Fatalf("sqlite FindUsages: %v", err)
	}
	uPG, err := env.store.FindUsages(ctx, skillpkg.LocatorCSS, "button[type=submit]")
	if err != nil {
		t.Fatalf("postgres FindUsages: %v", err)
	}
	if !reflect.DeepEqual(uLite, uPG) {
		t.Errorf("FindUsages mismatch:\nsqlite=%+v\npostgres=%+v", uLite, uPG)
	}

	lLite, err := liteStore.ListNodeLocators(ctx, pgLocSkillRef1, "n5")
	if err != nil {
		t.Fatalf("sqlite ListNodeLocators: %v", err)
	}
	lPG, err := env.store.ListNodeLocators(ctx, pgLocSkillRef1, "n5")
	if err != nil {
		t.Fatalf("postgres ListNodeLocators: %v", err)
	}
	if !pgLocLocatorsEqual(lLite, lPG) {
		t.Errorf("ListNodeLocators mismatch:\nsqlite=%+v\npostgres=%+v", lLite, lPG)
	}
	if got := pgLocStatsOf(t, env.store, id); got != (Stats{Hits: 3, Attempts: 4}) {
		t.Errorf("postgres stats = %+v, want {Hits:3 Attempts:4}", got)
	}
}

// TestStoragePortabilityLocatorMigrateIdempotent 覆盖迁移幂等：
// MigratePostgres 在同一 schema 上重复执行无错、记账不重复。
func TestStoragePortabilityLocatorMigrateIdempotent(t *testing.T) {
	dsn, _ := pgLocNewSchema(t)
	db := pgLocOpenRaw(t, dsn)

	for i := 0; i < 3; i++ {
		if err := MigratePostgres(db); err != nil {
			t.Fatalf("MigratePostgres 第 %d 次执行: %v", i+1, err)
		}
	}
	var n int
	if err := db.QueryRow(`SELECT COUNT(*) FROM locator_schema_migrations WHERE version = 1`).Scan(&n); err != nil {
		t.Fatalf("query locator_schema_migrations: %v", err)
	}
	if n != 1 {
		t.Errorf("locator_schema_migrations v1 记录数 = %d, want 1", n)
	}
}

// pgLocDDLTableColumns 从共享 locatorMigrations DDL 提取各表的有序列名清单
// （解析逻辑与 registry/pg_test.go 同构；DDL 本体已因共享变量逐字一致，
// 本解析只为把实际表结构与 DDL 声明的一致变成机器断言）。
func pgLocDDLTableColumns(t *testing.T, statements []string) map[string][]string {
	t.Helper()
	tables := map[string][]string{}
	for _, stmt := range statements {
		s := strings.TrimSpace(stmt)
		if !strings.HasPrefix(s, "CREATE TABLE") {
			continue
		}
		open := strings.Index(s, "(")
		closeIdx := strings.LastIndex(s, ")")
		if open < 0 || closeIdx < open {
			t.Fatalf("无法解析 DDL: %s", s)
		}
		name := strings.TrimSpace(s[len("CREATE TABLE"):open])
		var defs []string
		depth := 0
		var cur strings.Builder
		for _, r := range s[open+1 : closeIdx] {
			switch r {
			case '(':
				depth++
			case ')':
				depth--
			case ',':
				if depth == 0 {
					defs = append(defs, cur.String())
					cur.Reset()
					continue
				}
			}
			cur.WriteRune(r)
		}
		defs = append(defs, cur.String())

		var cols []string
		for _, def := range defs {
			fields := strings.Fields(def)
			if len(fields) == 0 {
				continue
			}
			switch strings.ToUpper(fields[0]) {
			case "UNIQUE", "PRIMARY", "CHECK", "FOREIGN", "CONSTRAINT":
				continue
			}
			cols = append(cols, fields[0])
		}
		tables[name] = cols
	}
	return tables
}

// TestStoragePortabilityLocatorTableStructure 断言 Postgres 实际表结构与
// 共享 locatorMigrations DDL 声明一致（locator_index / locator_stats 的
// 有序列名，含保留字列 window——加引号只是词法适配，列名逐字不变）。
func TestStoragePortabilityLocatorTableStructure(t *testing.T) {
	dsn, schema := pgLocNewSchema(t)
	db := pgLocOpenRaw(t, dsn)
	if err := MigratePostgres(db); err != nil {
		t.Fatalf("MigratePostgres: %v", err)
	}

	var allStatements []string
	for _, m := range locatorMigrations {
		allStatements = append(allStatements, m.statements...)
	}
	want := pgLocDDLTableColumns(t, allStatements)
	if len(want) != 2 {
		t.Fatalf("DDL 声明的表数 = %d, want 2（locator_index/locator_stats）", len(want))
	}

	for table, wantCols := range want {
		rows, err := db.Query(
			`SELECT column_name FROM information_schema.columns
			 WHERE table_schema = $1 AND table_name = $2
			 ORDER BY ordinal_position`, schema, table)
		if err != nil {
			t.Fatalf("query information_schema for %s: %v", table, err)
		}
		var got []string
		for rows.Next() {
			var c string
			if err := rows.Scan(&c); err != nil {
				t.Fatalf("scan column of %s: %v", table, err)
			}
			got = append(got, c)
		}
		if err := rows.Err(); err != nil {
			t.Fatalf("iterate columns of %s: %v", table, err)
		}
		rows.Close()
		if !reflect.DeepEqual(got, wantCols) {
			t.Errorf("表 %s 列集合 = %v, want %v（与共享 DDL 声明逐字一致）", table, got, wantCols)
		}
	}
}

// ---- Store 各方法在 Postgres 后端的行为用例（对照 store_test.go） ----

// IndexVersion 幂等（旧行整体替换）+ FindUsages 跨技能检索与确定性排序。
func TestPGStoreIndexVersionIdempotentAndFindUsages(t *testing.T) {
	env := pgLocNewEnv(t)
	ctx := context.Background()
	sv := pgLocRegisterAndIndex(t, env.reg, env.store, pgLocLoadFullFeatured(t))
	pgLocRegisterAndIndex(t, env.reg, env.store, pgLocSecondSkillVariant(t))

	if err := env.store.IndexVersion(ctx, sv.SkillRef, sv.Version); err != nil {
		t.Fatalf("second IndexVersion: %v", err)
	}
	raw := pgLocOpenRaw(t, env.dsn)
	var n int
	if err := raw.QueryRow(
		`SELECT COUNT(*) FROM locator_index WHERE skill_ref = $1 AND version = $2`,
		sv.SkillRef, sv.Version).Scan(&n); err != nil {
		t.Fatalf("count index rows: %v", err)
	}
	// full-featured 交互节点定位器数：n2:2 + n3:2 + n4:2 + n5:3 + n6:2 = 11。
	if want := 11; n != want {
		t.Errorf("index rows after double IndexVersion = %d, want %d", n, want)
	}

	got, err := env.store.FindUsages(ctx, skillpkg.LocatorCSS, "button[type=submit]")
	if err != nil {
		t.Fatalf("FindUsages: %v", err)
	}
	want := []Usage{
		{SkillRef: pgLocSkillRef2, Version: "1.1.1", NodeID: "n4"},
		{SkillRef: pgLocSkillRef2, Version: "1.1.1", NodeID: "n6"},
		{SkillRef: pgLocSkillRef1, Version: "1.1.1", NodeID: "n4"},
		{SkillRef: pgLocSkillRef1, Version: "1.1.1", NodeID: "n6"},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("FindUsages = %+v, want %+v", got, want)
	}
}

// ListNodeLocators：入索引后节点级可见、无统计时计数为零、排序确定。
func TestPGStoreListNodeLocators(t *testing.T) {
	env := pgLocNewEnv(t)
	pgLocRegisterAndIndex(t, env.reg, env.store, pgLocLoadFullFeatured(t))

	got, err := env.store.ListNodeLocators(context.Background(), pgLocSkillRef1, "n5")
	if err != nil {
		t.Fatalf("ListNodeLocators: %v", err)
	}
	want := []IndexedLocator{
		{Version: "1.1.1", Kind: skillpkg.LocatorAX, Value: "role=combobox,name~=搜索", Rank: 0.9},
		{Version: "1.1.1", Kind: skillpkg.LocatorCSS, Value: "input#search", Rank: 0.6},
		{Version: "1.1.1", Kind: skillpkg.LocatorVisual, Value: "anchor:magnifier-left-input", Rank: 0.3},
	}
	if !pgLocLocatorsEqual(got, want) {
		t.Errorf("ListNodeLocators(n5) = %+v, want %+v（rank 按 float32 精度）", got, want)
	}
}

// RecordHit/RecordMiss：累积、窗口滚动淘汰与关库降级（fire-and-forget）。
func TestPGStoreRecordHitMissRollingAndDegrade(t *testing.T) {
	env := pgLocNewEnv(t)
	pgLocRegisterAndIndex(t, env.reg, env.store, pgLocLoadFullFeatured(t))
	ctx := context.Background()

	id := LocatorIdentity{
		SkillRef: pgLocSkillRef1,
		NodeID:   "n2",
		Kind:     skillpkg.LocatorAX,
		Value:    "role=textbox,name~=用户名",
	}
	for i := 0; i < 5; i++ {
		if err := env.store.RecordHit(ctx, id); err != nil {
			t.Fatalf("RecordHit #%d: %v", i+1, err)
		}
	}
	for i := 0; i < WindowSize; i++ {
		if err := env.store.RecordMiss(ctx, id); err != nil {
			t.Fatalf("RecordMiss #%d: %v", i+1, err)
		}
	}
	got := pgLocStatsOf(t, env.store, id)
	if got.Attempts != WindowSize || got.Hits != 0 {
		t.Errorf("stats after rolling = %+v, want {Hits:0 Attempts:%d}（最旧 5 个 hit 被淘汰）", got, WindowSize)
	}

	if err := env.store.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	// 关库后上报返回可忽略错误、不 panic（统计是可失去数据）。
	if err := env.store.RecordHit(ctx, id); err == nil {
		t.Error("RecordHit on closed store: want error, got nil")
	}
	if err := env.store.RecordMiss(ctx, id); err == nil {
		t.Error("RecordMiss on closed store: want error, got nil")
	}
}

// CheckConsistency 三类漂移检出 + RebuildIndex 恢复且不清统计。
// 前置断言「刚入索引即零漂移」同时守护 float4 rank 读回不被误报为
// rank_mismatch（pg.go 的 float32 精度比对论证）。
func TestPGStoreCheckConsistencyAndRebuild(t *testing.T) {
	env := pgLocNewEnv(t)
	ctx := context.Background()
	pgLocRegisterAndIndex(t, env.reg, env.store, pgLocLoadFullFeatured(t))

	report, err := env.store.CheckConsistency(ctx)
	if err != nil {
		t.Fatalf("CheckConsistency: %v", err)
	}
	if !report.Consistent() {
		t.Fatalf("刚入索引应零漂移（float4 读回不得误报 rank_mismatch），got %+v", report.Drifts)
	}

	id := LocatorIdentity{
		SkillRef: pgLocSkillRef1,
		NodeID:   "n5",
		Kind:     skillpkg.LocatorAX,
		Value:    "role=combobox,name~=搜索",
	}
	if err := env.store.RecordHit(ctx, id); err != nil {
		t.Fatalf("RecordHit: %v", err)
	}

	// 注入三类漂移：rank 篡改 / 行删除 / 孤儿行。
	raw := pgLocOpenRaw(t, env.dsn)
	if _, err := raw.Exec(
		`UPDATE locator_index SET rank = 0.42 WHERE skill_ref = $1 AND node_id = $2 AND kind = $3`,
		pgLocSkillRef1, "n5", "ax"); err != nil {
		t.Fatalf("inject rank drift: %v", err)
	}
	if _, err := raw.Exec(
		`DELETE FROM locator_index WHERE skill_ref = $1 AND node_id = $2 AND kind = $3`,
		pgLocSkillRef1, "n5", "visual"); err != nil {
		t.Fatalf("inject missing row: %v", err)
	}
	if _, err := raw.Exec(
		`INSERT INTO locator_index (skill_ref, version, node_id, kind, value, rank)
		 VALUES ('ghost@nowhere', '9.9.9', 'nX', 'css', '#ghost', 0.5)`); err != nil {
		t.Fatalf("inject extra row: %v", err)
	}

	report, err = env.store.CheckConsistency(ctx)
	if err != nil {
		t.Fatalf("CheckConsistency after drift: %v", err)
	}
	found := map[DriftReason]bool{}
	for _, d := range report.Drifts {
		found[d.Reason] = true
	}
	for _, want := range []DriftReason{DriftRankMismatch, DriftMissingRow, DriftExtraRow} {
		if !found[want] {
			t.Errorf("漂移报告缺少 %s：%+v", want, report.Drifts)
		}
	}

	if err := env.store.RebuildIndex(ctx); err != nil {
		t.Fatalf("RebuildIndex: %v", err)
	}
	report, err = env.store.CheckConsistency(ctx)
	if err != nil {
		t.Fatalf("CheckConsistency after rebuild: %v", err)
	}
	if !report.Consistent() {
		t.Errorf("重建后应零漂移，got %+v", report.Drifts)
	}
	// 重建 MUST NOT 清统计（统计是不可再生的运行事实）。
	if got := pgLocStatsOf(t, env.store, id); got != (Stats{Hits: 1, Attempts: 1}) {
		t.Errorf("stats after rebuild = %+v, want {Hits:1 Attempts:1}", got)
	}
}
