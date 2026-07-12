package registry

// pg_test.go 覆盖 Registry 的 Postgres 后端（service-mode 任务 4.1/4.3，
// spec service-mode「控制面存储演进为 Postgres（schema 不变）」三个 scenario
// 与 design D4 / Risks「存储后端切换正确性」）。
//
// 诚实性声明：本文件全部用例都跑在**真实 Postgres**上（经
// PRAXIS_TEST_POSTGRES_DSN 注入），不是 fake/内存后端；环境变量未设置时
// t.Skip。双后端对照用例中的 SQLite 侧是内存库（与既有单测同形态）。
// 内部测试包：表结构等价断言需要读同包共享的 migrations 变量（DDL 单源）。
//
// 测试隔离：每个用例经 CREATE SCHEMA + search_path 使用独立随机 schema，
// 共享 DSN 下互不污染，cleanup 时 DROP SCHEMA CASCADE。

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/WW-AI-Lab/Agent-RPA/pkg/skillpkg"
)

const (
	pgFullFeaturedRef  = "login-search-compare@ecom-x"
	pgFullFeaturedSite = "ecom-x.example"
)

// pgTestDSN 返回真实 Postgres DSN，未配置时跳过（保持默认 SQLite 路径的
// 测试零外部依赖，design D10 本地优先）。
func pgTestDSN(t *testing.T) string {
	t.Helper()
	dsn := os.Getenv("PRAXIS_TEST_POSTGRES_DSN")
	if dsn == "" {
		t.Skip("未设置 PRAXIS_TEST_POSTGRES_DSN，跳过真实 Postgres 用例。本地启动方式：\n" +
			`  docker run -d --rm -p 15432:5432 -e POSTGRES_PASSWORD=praxis -e POSTGRES_DB=praxis --name praxis-pg-test postgres:16-alpine` + "\n" +
			`  export PRAXIS_TEST_POSTGRES_DSN="postgres://postgres:praxis@127.0.0.1:15432/praxis?sslmode=disable"`)
	}
	return dsn
}

// pgNewSchema 创建随机 schema 并返回带 search_path 的 DSN（隔离手段，
// 见文件头注释）。
func pgNewSchema(t *testing.T) (dsn, schema string) {
	t.Helper()
	base := pgTestDSN(t)
	schema = fmt.Sprintf("praxis_reg_%d_%d", os.Getpid(), time.Now().UnixNano())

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

func pgNewRegistry(t *testing.T) Registry {
	t.Helper()
	dsn, _ := pgNewSchema(t)
	reg, err := OpenPostgres(dsn)
	if err != nil {
		t.Fatalf("OpenPostgres: %v", err)
	}
	t.Cleanup(func() { reg.Close() })
	return reg
}

// ---- 测试文档构造（形态参照 registry_test.go，内部包故独立实现） ----

func pgLoadFullFeatured(t *testing.T) []byte {
	t.Helper()
	path := filepath.Join("..", "..", "pkg", "skillpkg", "testdata", "valid", "full-featured.json")
	doc, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read testdata %s: %v", path, err)
	}
	return doc
}

func pgDocToMap(t *testing.T, doc []byte) map[string]any {
	t.Helper()
	var m map[string]any
	if err := json.Unmarshal(doc, &m); err != nil {
		t.Fatalf("unmarshal doc: %v", err)
	}
	return m
}

func pgMapToDoc(t *testing.T, m map[string]any) []byte {
	t.Helper()
	doc, err := json.Marshal(m)
	if err != nil {
		t.Fatalf("marshal doc: %v", err)
	}
	return doc
}

func pgVersionOnlyVariant(t *testing.T, version string) []byte {
	t.Helper()
	m := pgDocToMap(t, pgLoadFullFeatured(t))
	m["manifest"].(map[string]any)["version"] = version
	return pgMapToDoc(t, m)
}

// pgPatchRankVariant 构造 1.1.2 patch 变体（n2 的 ax 定位器 rank 0.9→0.95，
// 附 heal_history），供 diff 持久化与 GetDiff 用例。
func pgPatchRankVariant(t *testing.T) []byte {
	t.Helper()
	m := pgDocToMap(t, pgLoadFullFeatured(t))
	m["manifest"].(map[string]any)["version"] = "1.1.2"
	nodes := m["action_graph"].(map[string]any)["nodes"].(map[string]any)
	locs := nodes["n2"].(map[string]any)["target_locators"].([]any)
	locs[0].(map[string]any)["rank"] = 0.95
	prov := m["provenance"].(map[string]any)
	hist, _ := prov["heal_history"].([]any)
	prov["heal_history"] = append(hist, map[string]any{
		"at":      "2026-07-11T10:00:00Z",
		"step":    "n2",
		"level":   "L1",
		"change":  "promote locator rank after heal",
		"version": "1.1.1 -> 1.1.2",
	})
	return pgMapToDoc(t, m)
}

func pgRegisterOK(t *testing.T, reg Registry, doc []byte) *SkillVersion {
	t.Helper()
	v, err := reg.RegisterVersion(context.Background(), doc)
	if err != nil {
		t.Fatalf("RegisterVersion: %v", err)
	}
	return v
}

func pgPublish(t *testing.T, reg Registry, ref, version string) {
	t.Helper()
	ctx := context.Background()
	if err := reg.TransitionStatus(ctx, ref, version, skillpkg.StatusTrialing, nil); err != nil {
		t.Fatalf("transition %s@%s -> trialing: %v", ref, version, err)
	}
	ev := &ShadowReplayEvidence{RunRef: "run-shadow-001", AllAssertions: true, Summary: "all assertions passed"}
	if err := reg.TransitionStatus(ctx, ref, version, skillpkg.StatusPublished, ev); err != nil {
		t.Fatalf("transition %s@%s -> published: %v", ref, version, err)
	}
}

// ---- 4.3 存储可移植契约测试 ----

// TestStoragePortabilityRegistryDualBackendRoundTrip 覆盖 scenario
// 「同 schema 双后端」的读写一致半边：同一份技能包/版本链/站点记忆/信任分
// 写入 SQLite（内存）与真实 Postgres，双后端回查逐字段一致。
//
// trust_score 的已知类型差异：Postgres REAL 是 float4（SQLite REAL 是 8 字节
// 浮点），读回带超出 float32 的尾差——schema 逐字不变优先于列类型加宽
// （design D4），故数值字段在 float32 精度上断言相等，其余字段逐字比较。
func TestStoragePortabilityRegistryDualBackendRoundTrip(t *testing.T) {
	ctx := context.Background()
	lite, err := OpenSQLite(":memory:")
	if err != nil {
		t.Fatalf("OpenSQLite(:memory:): %v", err)
	}
	t.Cleanup(func() { lite.Close() })
	pg := pgNewRegistry(t)

	docs := [][]byte{pgLoadFullFeatured(t), pgPatchRankVariant(t)}
	mem := SiteMemory{Domain: pgFullFeaturedSite, BestTier: "T2", BestIdentity: "profile-7"}
	for _, reg := range []Registry{lite, pg} {
		for _, doc := range docs {
			pgRegisterOK(t, reg, doc)
		}
		pgPublish(t, reg, pgFullFeaturedRef, "1.1.1")
		if err := reg.SetTrustScore(ctx, pgFullFeaturedRef, 0.94); err != nil {
			t.Fatalf("SetTrustScore: %v", err)
		}
		if err := reg.PutSiteMemory(ctx, mem); err != nil {
			t.Fatalf("PutSiteMemory: %v", err)
		}
	}

	// SKILL 实体逐字段一致（trust_score 按 float32 精度）。
	sLite, err := lite.GetSkill(ctx, pgFullFeaturedRef)
	if err != nil {
		t.Fatalf("sqlite GetSkill: %v", err)
	}
	sPG, err := pg.GetSkill(ctx, pgFullFeaturedRef)
	if err != nil {
		t.Fatalf("postgres GetSkill: %v", err)
	}
	if sLite.SkillRef != sPG.SkillRef || sLite.Site != sPG.Site {
		t.Errorf("skill mismatch: sqlite=%+v postgres=%+v", sLite, sPG)
	}
	if float32(sLite.TrustScore) != float32(sPG.TrustScore) {
		t.Errorf("trust_score mismatch beyond float32: sqlite=%v postgres=%v", sLite.TrustScore, sPG.TrustScore)
	}

	// 版本链逐字段一致（含状态、diff、文档字节与 semver 排序）。
	vLite, err := lite.ListVersions(ctx, pgFullFeaturedRef)
	if err != nil {
		t.Fatalf("sqlite ListVersions: %v", err)
	}
	vPG, err := pg.ListVersions(ctx, pgFullFeaturedRef)
	if err != nil {
		t.Fatalf("postgres ListVersions: %v", err)
	}
	if len(vLite) != len(vPG) {
		t.Fatalf("ListVersions length mismatch: sqlite=%d postgres=%d", len(vLite), len(vPG))
	}
	for i := range vLite {
		liteCopy, pgCopy := *vLite[i], *vPG[i]
		liteEvidence, pgEvidence := liteCopy.Evidence, pgCopy.Evidence
		liteCopy.Evidence, pgCopy.Evidence = nil, nil
		if !reflect.DeepEqual(liteCopy, pgCopy) {
			t.Errorf("ListVersions[%d] mismatch:\nsqlite=%+v\npostgres=%+v", i, liteCopy, pgCopy)
		}
		if (liteEvidence == nil) != (pgEvidence == nil) {
			t.Errorf("ListVersions[%d] evidence presence mismatch: sqlite=%+v postgres=%+v", i, liteEvidence, pgEvidence)
			continue
		}
		if liteEvidence != nil {
			// Each backend commits independently, so recorded_at is expected to
			// differ. The portable contract is UTC RFC3339 semantics plus equal
			// stable evidence fields, not identical wall-clock instants.
			if liteEvidence.RunRef != pgEvidence.RunRef || liteEvidence.AllAssertions != pgEvidence.AllAssertions || liteEvidence.Summary != pgEvidence.Summary || liteEvidence.RecordedAt.IsZero() || pgEvidence.RecordedAt.IsZero() || liteEvidence.RecordedAt.Location() != time.UTC || pgEvidence.RecordedAt.Location() != time.UTC {
				t.Errorf("ListVersions[%d] evidence mismatch: sqlite=%+v postgres=%+v", i, liteEvidence, pgEvidence)
			}
		}
	}

	// 枚举面与站点记忆一致。
	lLite, err := lite.ListSkills(ctx, SkillListFilter{})
	if err != nil {
		t.Fatalf("sqlite ListSkills: %v", err)
	}
	lPG, err := pg.ListSkills(ctx, SkillListFilter{})
	if err != nil {
		t.Fatalf("postgres ListSkills: %v", err)
	}
	if len(lLite) != 1 || len(lPG) != 1 ||
		lLite[0].PublishedVersion != lPG[0].PublishedVersion ||
		lLite[0].SkillRef != lPG[0].SkillRef || lLite[0].Site != lPG[0].Site {
		t.Errorf("ListSkills mismatch: sqlite=%+v postgres=%+v", lLite, lPG)
	}
	mLite, err := lite.GetSiteMemory(ctx, mem.Domain)
	if err != nil {
		t.Fatalf("sqlite GetSiteMemory: %v", err)
	}
	mPG, err := pg.GetSiteMemory(ctx, mem.Domain)
	if err != nil {
		t.Fatalf("postgres GetSiteMemory: %v", err)
	}
	if *mLite != *mPG {
		t.Errorf("site memory mismatch: sqlite=%+v postgres=%+v", *mLite, *mPG)
	}
}

// TestStoragePortabilityRegistryMigrateIdempotent 覆盖迁移幂等：
// MigratePostgres 在同一 schema 上重复执行无错（版本记账跳过已应用迁移）。
func TestStoragePortabilityRegistryMigrateIdempotent(t *testing.T) {
	dsn, _ := pgNewSchema(t)
	db, err := sql.Open("pgx", dsn)
	if err != nil {
		t.Fatalf("open postgres: %v", err)
	}
	t.Cleanup(func() { db.Close() })

	for i := 0; i < 3; i++ {
		if err := MigratePostgres(db); err != nil {
			t.Fatalf("MigratePostgres 第 %d 次执行: %v", i+1, err)
		}
	}
	// v1/v2 各恰好一条记录（重复 migrate 不得重复记账）。
	for _, version := range []int{1, 2} {
		var n int
		if err := db.QueryRow(`SELECT COUNT(*) FROM schema_migrations WHERE version = $1`, version).Scan(&n); err != nil {
			t.Fatalf("query schema_migrations v%d: %v", version, err)
		}
		if n != 1 {
			t.Errorf("schema_migrations v%d 记录数 = %d, want 1", version, n)
		}
	}
}

// TestPGMigrateV1RowsGainNullableEvidenceColumns 覆盖真实 Postgres 的 v1→v2
// 升级：旧 published 行保留原状态且四列为 NULL，Registry 必须返回 absent，
// 不得依据 published 状态合成历史 evidence。
func TestPGMigrateV1RowsGainNullableEvidenceColumns(t *testing.T) {
	dsn, _ := pgNewSchema(t)
	db, err := sql.Open("pgx", dsn)
	if err != nil {
		t.Fatalf("open postgres: %v", err)
	}
	t.Cleanup(func() { db.Close() })

	if _, err := db.Exec(`CREATE TABLE schema_migrations (version INTEGER PRIMARY KEY)`); err != nil {
		t.Fatal(err)
	}
	if err := applyMigrationPostgres(db, migrations[0]); err != nil {
		t.Fatalf("apply v1: %v", err)
	}
	if _, err := db.Exec(`INSERT INTO skill(skill_ref, site) VALUES ($1, $2)`, "old@site", "site"); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(
		`INSERT INTO skill_version(skill_ref, version, status, diff_from_prev, document)
		 VALUES ($1, $2, $3, $4, $5)`,
		"old@site", "1.0.0", "published", `{}`, `{}`,
	); err != nil {
		t.Fatal(err)
	}
	if err := MigratePostgres(db); err != nil {
		t.Fatalf("migrate v1 to v2: %v", err)
	}

	v, err := (&pgRegistry{db: db}).GetVersion(context.Background(), "old@site", "1.0.0")
	if err != nil {
		t.Fatalf("GetVersion old published row: %v", err)
	}
	if v.Status != skillpkg.StatusPublished || v.Evidence != nil {
		t.Fatalf("old row = status %s evidence %+v, want published with absent evidence", v.Status, v.Evidence)
	}
	var runRef, summary, recordedAt sql.NullString
	var assertions sql.NullInt64
	if err := db.QueryRow(
		`SELECT evidence_run_ref, evidence_all_assertions, evidence_summary, evidence_recorded_at
		 FROM skill_version WHERE skill_ref = $1`, "old@site",
	).Scan(&runRef, &assertions, &summary, &recordedAt); err != nil {
		t.Fatal(err)
	}
	if runRef.Valid || assertions.Valid || summary.Valid || recordedAt.Valid {
		t.Fatalf("old row evidence columns must remain NULL: %v %v %v %v", runRef, assertions, summary, recordedAt)
	}
}

// pgDDLTableColumns 从共享 migrations DDL 提取各表的有序列名清单。
// DDL 本体已因共享变量在双后端逐字一致（migrate.go 单源）；本解析只为把
// 「Postgres 实际建出的表结构 = DDL 声明」变成机器断言（scenario
// 「同 schema 双后端」的表结构半边）。
func pgDDLTableColumns(t *testing.T, statements []string) map[string][]string {
	t.Helper()
	tables := map[string][]string{}
	for _, stmt := range statements {
		s := strings.TrimSpace(stmt)
		if strings.HasPrefix(s, "ALTER TABLE") {
			fields := strings.Fields(s)
			if len(fields) < 6 || fields[0] != "ALTER" || fields[1] != "TABLE" || fields[3] != "ADD" || fields[4] != "COLUMN" {
				t.Fatalf("无法解析 ALTER DDL: %s", s)
			}
			tables[fields[2]] = append(tables[fields[2]], fields[5])
			continue
		}
		if !strings.HasPrefix(s, "CREATE TABLE") {
			continue
		}
		open := strings.Index(s, "(")
		closeIdx := strings.LastIndex(s, ")")
		if open < 0 || closeIdx < open {
			t.Fatalf("无法解析 DDL: %s", s)
		}
		name := strings.TrimSpace(s[len("CREATE TABLE"):open])
		// 顶层逗号切分列/约束定义（括号深度感知：CHECK/UNIQUE 内的逗号不切）。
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
				continue // 表级约束，非列定义
			}
			cols = append(cols, fields[0])
		}
		tables[name] = cols
	}
	return tables
}

// TestStoragePortabilityRegistryTableStructure 断言 Postgres 实际表结构与
// 共享 migrations DDL 声明一致：对 skill/skill_version/site_memory 从
// information_schema 读出有序列名集合，与 DDL 逐字比对。
func TestStoragePortabilityRegistryTableStructure(t *testing.T) {
	dsn, schema := pgNewSchema(t)
	reg, err := OpenPostgres(dsn)
	if err != nil {
		t.Fatalf("OpenPostgres: %v", err)
	}
	t.Cleanup(func() { reg.Close() })

	db, err := sql.Open("pgx", dsn)
	if err != nil {
		t.Fatalf("open postgres: %v", err)
	}
	t.Cleanup(func() { db.Close() })

	var allStatements []string
	for _, m := range migrations {
		allStatements = append(allStatements, m.statements...)
	}
	want := pgDDLTableColumns(t, allStatements)
	if len(want) != 3 {
		t.Fatalf("DDL 声明的表数 = %d, want 3（skill/skill_version/site_memory）", len(want))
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

// ---- Registry 各方法在 Postgres 后端的行为用例（对照 registry_test.go） ----

// RegisterVersion/GetSkill/GetVersion/ListVersions 的正向往返 + draft 强制。
func TestPGRegisterAndGetRoundTrip(t *testing.T) {
	reg := pgNewRegistry(t)
	ctx := context.Background()
	doc := pgLoadFullFeatured(t)

	v := pgRegisterOK(t, reg, doc)
	if v.SkillRef != pgFullFeaturedRef || v.Version != "1.1.1" {
		t.Errorf("registered %s@%s, want %s@1.1.1", v.SkillRef, v.Version, pgFullFeaturedRef)
	}
	if v.Status != skillpkg.StatusDraft {
		t.Errorf("registered status = %s, want draft（行状态是唯一真源）", v.Status)
	}

	skill, err := reg.GetSkill(ctx, pgFullFeaturedRef)
	if err != nil {
		t.Fatalf("GetSkill: %v", err)
	}
	if skill.Site != pgFullFeaturedSite {
		t.Errorf("skill.Site = %q, want %q", skill.Site, pgFullFeaturedSite)
	}

	got, err := reg.GetVersion(ctx, pgFullFeaturedRef, "1.1.1")
	if err != nil {
		t.Fatalf("GetVersion: %v", err)
	}
	if string(got.Document) != string(doc) {
		t.Error("stored document differs from registered document（TEXT 应逐字节保真）")
	}
	if !got.DiffFromPrev.Empty() {
		t.Errorf("first version diff must be empty, got %+v", got.DiffFromPrev)
	}

	versions, err := reg.ListVersions(ctx, pgFullFeaturedRef)
	if err != nil {
		t.Fatalf("ListVersions: %v", err)
	}
	if len(versions) != 1 || versions[0].Version != "1.1.1" {
		t.Errorf("ListVersions = %d entries, want exactly [1.1.1]", len(versions))
	}
}

// 写入口门禁：校验失败零残留、重复版本冲突、版本回退拒绝。
func TestPGRegisterGates(t *testing.T) {
	reg := pgNewRegistry(t)
	ctx := context.Background()

	invalid, err := os.ReadFile(filepath.Join("..", "..", "pkg", "skillpkg", "testdata", "invalid", "i2-mouse-path-node.json"))
	if err != nil {
		t.Fatalf("read invalid testdata: %v", err)
	}
	if _, err := reg.RegisterVersion(ctx, invalid); !errors.Is(err, ErrValidationFailed) {
		t.Fatalf("RegisterVersion(invalid) err = %v, want ErrValidationFailed", err)
	}
	if _, err := reg.GetSkill(ctx, "case@ecom-x"); !errors.Is(err, ErrSkillNotFound) {
		t.Errorf("GetSkill after rejected register err = %v, want ErrSkillNotFound（零残留）", err)
	}

	doc := pgLoadFullFeatured(t)
	pgRegisterOK(t, reg, doc)
	if _, err := reg.RegisterVersion(ctx, doc); !errors.Is(err, ErrVersionConflict) {
		t.Fatalf("duplicate register err = %v, want ErrVersionConflict", err)
	}
	if _, err := reg.RegisterVersion(ctx, pgVersionOnlyVariant(t, "1.0.5")); !errors.Is(err, ErrVersionNotGreater) {
		t.Fatalf("rollback register err = %v, want ErrVersionNotGreater", err)
	}
}

// semver 递增规则与 diff 持久化 / GetDiff 相邻对约束。
func TestPGSemverAndGetDiff(t *testing.T) {
	reg := pgNewRegistry(t)
	ctx := context.Background()
	pgRegisterOK(t, reg, pgLoadFullFeatured(t)) // 1.1.1

	// 输出 schema 变化 + 仅 minor 递增 → ErrSemverViolation。
	m := pgDocToMap(t, pgLoadFullFeatured(t))
	m["manifest"].(map[string]any)["version"] = "1.2.0"
	m["io"].(map[string]any)["output_schema"].(map[string]any)["extra"] = "string"
	if _, err := reg.RegisterVersion(ctx, pgMapToDoc(t, m)); !errors.Is(err, ErrSemverViolation) {
		t.Fatalf("minor bump with output_schema change err = %v, want ErrSemverViolation", err)
	}

	v := pgRegisterOK(t, reg, pgPatchRankVariant(t)) // 1.1.2
	if len(v.DiffFromPrev.Modified) != 1 || v.DiffFromPrev.Modified[0].NodeID != "n2" {
		t.Fatalf("patch diff = %+v, want exactly one modified node n2", v.DiffFromPrev)
	}

	diff, err := reg.GetDiff(ctx, pgFullFeaturedRef, "1.1.1", "1.1.2")
	if err != nil {
		t.Fatalf("GetDiff(adjacent): %v", err)
	}
	if !reflect.DeepEqual(*diff, v.DiffFromPrev) {
		t.Errorf("GetDiff %+v != registered diff %+v", *diff, v.DiffFromPrev)
	}

	pgRegisterOK(t, reg, pgVersionOnlyVariant(t, "1.10.0"))
	// semver 排序在 Go 层：1.1.2 的直接前驱是 1.1.1，1.10.0 的是 1.1.2。
	versions, err := reg.ListVersions(ctx, pgFullFeaturedRef)
	if err != nil {
		t.Fatalf("ListVersions: %v", err)
	}
	var order []string
	for _, sv := range versions {
		order = append(order, sv.Version)
	}
	if want := []string{"1.1.1", "1.1.2", "1.10.0"}; !reflect.DeepEqual(order, want) {
		t.Errorf("ListVersions order = %v, want %v（semver 序而非字典序）", order, want)
	}
	if _, err := reg.GetDiff(ctx, pgFullFeaturedRef, "1.1.1", "1.10.0"); err == nil {
		t.Error("GetDiff on non-adjacent pair succeeded, want error")
	}
	if _, err := reg.GetDiff(ctx, pgFullFeaturedRef, "1.1.2", "9.9.9"); !errors.Is(err, ErrVersionNotFound) {
		t.Errorf("GetDiff to unknown version err = %v, want ErrVersionNotFound", err)
	}
}

// 状态机与影子回放发布门禁（TransitionStatus 全语义）。
func TestPGStatusMachineAndPublishGate(t *testing.T) {
	reg := pgNewRegistry(t)
	ctx := context.Background()
	pgRegisterOK(t, reg, pgLoadFullFeatured(t))
	ref, ver := pgFullFeaturedRef, "1.1.1"

	// 跳级 draft→published 非法。
	if err := reg.TransitionStatus(ctx, ref, ver, skillpkg.StatusPublished, nil); !errors.Is(err, ErrIllegalTransition) {
		t.Fatalf("draft->published err = %v, want ErrIllegalTransition", err)
	}
	if err := reg.TransitionStatus(ctx, ref, ver, skillpkg.StatusTrialing, nil); err != nil {
		t.Fatalf("draft->trialing: %v", err)
	}
	// trialing→published 无凭据 / 凭据失败均拒绝。
	if err := reg.TransitionStatus(ctx, ref, ver, skillpkg.StatusPublished, nil); !errors.Is(err, ErrEvidenceRequired) {
		t.Fatalf("publish without evidence err = %v, want ErrEvidenceRequired", err)
	}
	failing := &ShadowReplayEvidence{RunRef: "run-x", AllAssertions: false, Summary: "assertion n5 failed"}
	if err := reg.TransitionStatus(ctx, ref, ver, skillpkg.StatusPublished, failing); !errors.Is(err, ErrEvidenceFailed) {
		t.Fatalf("publish with failing evidence err = %v, want ErrEvidenceFailed", err)
	}
	beforePublish, err := reg.GetVersion(ctx, ref, ver)
	if err != nil {
		t.Fatalf("GetVersion after rejected evidence: %v", err)
	}
	if beforePublish.Status != skillpkg.StatusTrialing || beforePublish.Evidence != nil {
		t.Fatalf("rejected publish left status=%s evidence=%+v, want trialing/absent", beforePublish.Status, beforePublish.Evidence)
	}
	// trialing→draft 回退允许，随后走完整合法路径。
	if err := reg.TransitionStatus(ctx, ref, ver, skillpkg.StatusDraft, nil); err != nil {
		t.Fatalf("trialing->draft: %v", err)
	}
	started := time.Now().UTC()
	pgPublish(t, reg, ref, ver)
	published, err := reg.GetVersion(ctx, ref, ver)
	if err != nil {
		t.Fatalf("GetVersion published: %v", err)
	}
	if published.Evidence == nil {
		t.Fatal("published evidence is absent")
	}
	if published.Evidence.RunRef != "run-shadow-001" || !published.Evidence.AllAssertions || published.Evidence.Summary != "ALL_ASSERTIONS_PASSED" {
		t.Fatalf("published evidence = %+v, want stable passing summary", published.Evidence)
	}
	if published.Evidence.RecordedAt.Location() != time.UTC || published.Evidence.RecordedAt.Before(started) || published.Evidence.RecordedAt.After(time.Now().UTC().Add(time.Second)) {
		t.Fatalf("published evidence recorded_at = %s, want current UTC RFC3339Nano instant", published.Evidence.RecordedAt)
	}
	listed, err := reg.ListVersions(ctx, ref)
	if err != nil {
		t.Fatalf("ListVersions published: %v", err)
	}
	if len(listed) != 1 || !reflect.DeepEqual(listed[0].Evidence, published.Evidence) {
		t.Fatalf("ListVersions evidence = %+v, want %+v", listed, published.Evidence)
	}
	if err := reg.TransitionStatus(ctx, ref, ver, skillpkg.StatusDeprecated, nil); err != nil {
		t.Fatalf("published->deprecated: %v", err)
	}
	v, err := reg.GetVersion(ctx, ref, ver)
	if err != nil {
		t.Fatalf("GetVersion: %v", err)
	}
	if v.Status != skillpkg.StatusDeprecated {
		t.Errorf("final status = %s, want deprecated", v.Status)
	}
	if !reflect.DeepEqual(v.Evidence, published.Evidence) {
		t.Errorf("deprecated evidence = %+v, want preserved %+v", v.Evidence, published.Evidence)
	}
	if err := reg.TransitionStatus(ctx, "unknown@nowhere", "1.0.0", skillpkg.StatusTrialing, nil); !errors.Is(err, ErrVersionNotFound) {
		t.Errorf("TransitionStatus(unknown) err = %v, want ErrVersionNotFound", err)
	}
}

// TestPGPublishEvidenceFailureRollsBack 使用真实 Postgres trigger 注入 evidence
// 写失败，验证 status 与四项 evidence 同一 UPDATE/事务原子回滚。
func TestPGPublishEvidenceFailureRollsBack(t *testing.T) {
	dsn, _ := pgNewSchema(t)
	db, err := sql.Open("pgx", dsn)
	if err != nil {
		t.Fatalf("open postgres: %v", err)
	}
	reg, err := NewPostgresOn(db)
	if err != nil {
		t.Fatalf("NewPostgresOn: %v", err)
	}
	t.Cleanup(func() { reg.Close() })
	ctx := context.Background()
	pgRegisterOK(t, reg, pgLoadFullFeatured(t))
	if err := reg.TransitionStatus(ctx, pgFullFeaturedRef, "1.1.1", skillpkg.StatusTrialing, nil); err != nil {
		t.Fatalf("draft->trialing: %v", err)
	}
	if _, err := db.Exec(`
		CREATE FUNCTION reject_registry_evidence() RETURNS trigger LANGUAGE plpgsql AS $$
		BEGIN
			IF NEW.evidence_summary IS NOT NULL THEN
				RAISE EXCEPTION 'injected evidence failure';
			END IF;
			RETURN NEW;
		END $$;
		CREATE TRIGGER reject_registry_evidence
		BEFORE UPDATE ON skill_version
		FOR EACH ROW EXECUTE FUNCTION reject_registry_evidence()`); err != nil {
		t.Fatalf("install failure trigger: %v", err)
	}
	evidence := &ShadowReplayEvidence{RunRef: "run-fault", AllAssertions: true, Summary: "caller text must not persist"}
	if err := reg.TransitionStatus(ctx, pgFullFeaturedRef, "1.1.1", skillpkg.StatusPublished, evidence); err == nil {
		t.Fatal("publish with injected evidence failure succeeded")
	}
	v, err := reg.GetVersion(ctx, pgFullFeaturedRef, "1.1.1")
	if err != nil {
		t.Fatalf("GetVersion after rollback: %v", err)
	}
	if v.Status != skillpkg.StatusTrialing || v.Evidence != nil {
		t.Fatalf("after failed atomic publish status=%s evidence=%+v, want trialing/absent", v.Status, v.Evidence)
	}
}

// TestPGConcurrentPublishHasSingleWinner 通过 UPDATE trigger 延迟制造两个事务
// 均读到 trialing 的窗口；旧 status 条件与 RowsAffected 守护只能允许一个发布。
func TestPGConcurrentPublishHasSingleWinner(t *testing.T) {
	dsn, _ := pgNewSchema(t)
	db, err := sql.Open("pgx", dsn)
	if err != nil {
		t.Fatalf("open postgres: %v", err)
	}
	reg, err := NewPostgresOn(db)
	if err != nil {
		t.Fatalf("NewPostgresOn: %v", err)
	}
	t.Cleanup(func() { reg.Close() })
	ctx := context.Background()
	pgRegisterOK(t, reg, pgLoadFullFeatured(t))
	if err := reg.TransitionStatus(ctx, pgFullFeaturedRef, "1.1.1", skillpkg.StatusTrialing, nil); err != nil {
		t.Fatalf("draft->trialing: %v", err)
	}
	if _, err := db.Exec(`
		CREATE FUNCTION delay_registry_update() RETURNS trigger LANGUAGE plpgsql AS $$
		BEGIN
			PERFORM pg_sleep(0.25);
			RETURN NEW;
		END $$;
		CREATE TRIGGER delay_registry_update
		BEFORE UPDATE ON skill_version
		FOR EACH ROW EXECUTE FUNCTION delay_registry_update()`); err != nil {
		t.Fatalf("install delay trigger: %v", err)
	}

	start := make(chan struct{})
	errs := make(chan error, 2)
	for _, runRef := range []string{"run-race-a", "run-race-b"} {
		runRef := runRef
		go func() {
			<-start
			errs <- reg.TransitionStatus(ctx, pgFullFeaturedRef, "1.1.1", skillpkg.StatusPublished,
				&ShadowReplayEvidence{RunRef: runRef, AllAssertions: true, Summary: "ignored"})
		}()
	}
	close(start)
	var successes, conflicts int
	for range 2 {
		err := <-errs
		switch {
		case err == nil:
			successes++
		case errors.Is(err, ErrIllegalTransition):
			conflicts++
		default:
			t.Fatalf("concurrent publish unexpected error: %v", err)
		}
	}
	if successes != 1 || conflicts != 1 {
		t.Fatalf("concurrent publish successes=%d conflicts=%d, want 1/1", successes, conflicts)
	}
	v, err := reg.GetVersion(ctx, pgFullFeaturedRef, "1.1.1")
	if err != nil {
		t.Fatalf("GetVersion winner: %v", err)
	}
	if v.Status != skillpkg.StatusPublished || v.Evidence == nil ||
		(v.Evidence.RunRef != "run-race-a" && v.Evidence.RunRef != "run-race-b") {
		t.Fatalf("winner version = status %s evidence %+v", v.Status, v.Evidence)
	}
}

// trust_score 读写、越界拒绝与未知技能哨兵错误。
// 等值断言在 float32 精度上进行（REAL=float4 类型差异，见文件头与 pg.go 注释）。
func TestPGTrustScoreReadWrite(t *testing.T) {
	reg := pgNewRegistry(t)
	ctx := context.Background()
	pgRegisterOK(t, reg, pgLoadFullFeatured(t))

	if err := reg.SetTrustScore(ctx, pgFullFeaturedRef, 0.94); err != nil {
		t.Fatalf("SetTrustScore(0.94): %v", err)
	}
	score, err := reg.GetTrustScore(ctx, pgFullFeaturedRef)
	if err != nil {
		t.Fatalf("GetTrustScore: %v", err)
	}
	if float32(score) != float32(0.94) {
		t.Errorf("trust_score = %v, want 0.94（float32 精度）", score)
	}

	for _, bad := range []float64{1.2, -0.1} {
		if err := reg.SetTrustScore(ctx, pgFullFeaturedRef, bad); !errors.Is(err, ErrTrustScoreRange) {
			t.Errorf("SetTrustScore(%v) err = %v, want ErrTrustScoreRange", bad, err)
		}
	}
	if err := reg.SetTrustScore(ctx, "unknown@nowhere", 0.5); !errors.Is(err, ErrSkillNotFound) {
		t.Errorf("SetTrustScore(unknown) err = %v, want ErrSkillNotFound", err)
	}
	if _, err := reg.GetTrustScore(ctx, "unknown@nowhere"); !errors.Is(err, ErrSkillNotFound) {
		t.Errorf("GetTrustScore(unknown) err = %v, want ErrSkillNotFound", err)
	}
}

// SiteMemory 读写、upsert、按技能关联与未知实体哨兵错误。
func TestPGSiteMemoryPutGet(t *testing.T) {
	reg := pgNewRegistry(t)
	ctx := context.Background()
	pgRegisterOK(t, reg, pgLoadFullFeatured(t))

	if _, err := reg.GetSiteMemoryForSkill(ctx, pgFullFeaturedRef); !errors.Is(err, ErrSiteMemoryNotFound) {
		t.Errorf("GetSiteMemoryForSkill before put err = %v, want ErrSiteMemoryNotFound", err)
	}

	mem := SiteMemory{Domain: pgFullFeaturedSite, BestTier: "T2", BestIdentity: "profile-7"}
	if err := reg.PutSiteMemory(ctx, mem); err != nil {
		t.Fatalf("PutSiteMemory: %v", err)
	}
	mem2 := SiteMemory{Domain: pgFullFeaturedSite, BestTier: "T1", BestIdentity: "profile-9"}
	if err := reg.PutSiteMemory(ctx, mem2); err != nil {
		t.Fatalf("PutSiteMemory(upsert): %v", err)
	}
	got, err := reg.GetSiteMemory(ctx, pgFullFeaturedSite)
	if err != nil {
		t.Fatalf("GetSiteMemory: %v", err)
	}
	if *got != mem2 {
		t.Errorf("GetSiteMemory after upsert = %+v, want %+v", *got, mem2)
	}
	viaSkill, err := reg.GetSiteMemoryForSkill(ctx, pgFullFeaturedRef)
	if err != nil {
		t.Fatalf("GetSiteMemoryForSkill: %v", err)
	}
	if *viaSkill != mem2 {
		t.Errorf("GetSiteMemoryForSkill = %+v, want %+v", *viaSkill, mem2)
	}
	if _, err := reg.GetSiteMemory(ctx, "unknown.example"); !errors.Is(err, ErrSiteMemoryNotFound) {
		t.Errorf("GetSiteMemory(unknown) err = %v, want ErrSiteMemoryNotFound", err)
	}
}

// ListSkills 的 published 引用取 semver 最大者（守护 SQL 字典序陷阱）、
// site 过滤与 publishedOnly。
func TestPGListSkillsSemverAndFilters(t *testing.T) {
	reg := pgNewRegistry(t)
	ctx := context.Background()

	pgRegisterOK(t, reg, pgLoadFullFeatured(t))
	pgPublish(t, reg, pgFullFeaturedRef, "1.1.1")
	pgRegisterOK(t, reg, pgVersionOnlyVariant(t, "1.1.9"))
	pgPublish(t, reg, pgFullFeaturedRef, "1.1.9")
	pgRegisterOK(t, reg, pgVersionOnlyVariant(t, "1.1.10"))
	pgPublish(t, reg, pgFullFeaturedRef, "1.1.10")

	// 第二技能仅 draft（供过滤用例）。
	m := pgDocToMap(t, pgLoadFullFeatured(t))
	man := m["manifest"].(map[string]any)
	man["skill_ref"] = "checkout-flow@shop-y"
	man["site"] = "shop-y.example"
	pgRegisterOK(t, reg, pgMapToDoc(t, m))

	all, err := reg.ListSkills(ctx, SkillListFilter{})
	if err != nil {
		t.Fatalf("ListSkills: %v", err)
	}
	if len(all) != 2 {
		t.Fatalf("ListSkills 返回 %d 条，want 2", len(all))
	}
	for _, e := range all {
		if e.SkillRef == pgFullFeaturedRef && e.PublishedVersion != "1.1.10" {
			t.Errorf("PublishedVersion = %q, want 1.1.10（semver 序而非字典序）", e.PublishedVersion)
		}
		if e.SkillRef == "checkout-flow@shop-y" && e.PublishedVersion != "" {
			t.Errorf("仅 draft 技能的 PublishedVersion = %q, want 空", e.PublishedVersion)
		}
	}

	bySite, err := reg.ListSkills(ctx, SkillListFilter{Site: "shop-y.example"})
	if err != nil {
		t.Fatalf("ListSkills(site): %v", err)
	}
	if len(bySite) != 1 || bySite[0].SkillRef != "checkout-flow@shop-y" {
		t.Fatalf("site 过滤结果 = %+v, want 仅 checkout-flow@shop-y", bySite)
	}
	published, err := reg.ListSkills(ctx, SkillListFilter{PublishedOnly: true})
	if err != nil {
		t.Fatalf("ListSkills(publishedOnly): %v", err)
	}
	if len(published) != 1 || published[0].SkillRef != pgFullFeaturedRef {
		t.Fatalf("publishedOnly 结果 = %+v, want 仅 %s", published, pgFullFeaturedRef)
	}
}
