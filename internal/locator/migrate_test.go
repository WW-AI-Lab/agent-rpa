package locator_test

// 迁移兼容与回滚验证（任务 3.1 完成标准 + 6.7，spec「不触碰既有注册表结构」、
// design Migration Plan）。结构与数据快照经测试自持的裸 SQL 连接读取，
// 生产路径仍只经 Registry / Store 接口。辅助符号带 mig 前缀。

import (
	"context"
	"database/sql"
	"fmt"
	"path/filepath"
	"reflect"
	"sort"
	"strings"
	"testing"

	"github.com/WW-AI-Lab/Agent-RPA/internal/locator"
	"github.com/WW-AI-Lab/Agent-RPA/internal/registry"
)

const migLocatorSchemaQuery = `SELECT name, COALESCE(sql, '') FROM sqlite_master
	WHERE name LIKE 'locator%' ORDER BY name`

// migQueryLines 把查询结果按行格式化为字符串序列，供快照逐字节比对。
func migQueryLines(t *testing.T, raw *sql.DB, query string) []string {
	t.Helper()
	rows, err := raw.Query(query)
	if err != nil {
		t.Fatalf("query %q: %v", query, err)
	}
	defer rows.Close()

	cols, err := rows.Columns()
	if err != nil {
		t.Fatalf("columns of %q: %v", query, err)
	}
	var out []string
	for rows.Next() {
		vals := make([]any, len(cols))
		ptrs := make([]any, len(cols))
		for i := range vals {
			ptrs[i] = &vals[i]
		}
		if err := rows.Scan(ptrs...); err != nil {
			t.Fatalf("scan %q: %v", query, err)
		}
		parts := make([]string, len(vals))
		for i, v := range vals {
			if b, ok := v.([]byte); ok {
				v = string(b)
			}
			parts[i] = fmt.Sprintf("%v", v)
		}
		out = append(out, strings.Join(parts, " | "))
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("iterate %q: %v", query, err)
	}
	return out
}

// migRegistrySnapshot 快照 registry 三表的结构（sqlite_master 的 name+sql）
// 与全部数据行，用于「迁移前后逐字节不变」断言。
func migRegistrySnapshot(t *testing.T, raw *sql.DB) [][]string {
	t.Helper()
	return [][]string{
		migQueryLines(t, raw, `SELECT name, sql FROM sqlite_master
			WHERE name IN ('skill', 'skill_version', 'site_memory') ORDER BY name`),
		migQueryLines(t, raw, `SELECT skill_ref, site, trust_score FROM skill ORDER BY skill_ref`),
		migQueryLines(t, raw, `SELECT skill_ref, version, status, diff_from_prev, document
			FROM skill_version ORDER BY skill_ref, version`),
		migQueryLines(t, raw, `SELECT domain, best_tier, best_identity FROM site_memory ORDER BY domain`),
	}
}

func migTableNames(t *testing.T, raw *sql.DB) []string {
	t.Helper()
	return migQueryLines(t, raw, `SELECT name FROM sqlite_master WHERE type = 'table' ORDER BY name`)
}

func migObjectNames(t *testing.T, raw *sql.DB) []string {
	t.Helper()
	return migQueryLines(t, raw, `SELECT name FROM sqlite_master ORDER BY name`)
}

// migNewNames 返回 after 相对 before 新增的名字集合（排序输出）。
func migNewNames(before, after []string) []string {
	seen := map[string]bool{}
	for _, n := range before {
		seen[n] = true
	}
	var out []string
	for _, n := range after {
		if !seen[n] {
			out = append(out, n)
		}
	}
	sort.Strings(out)
	return out
}

// TestMigrateEmptyDatabaseIdempotent 覆盖任务 3.1 完成标准之空库迁移 + 幂等：
// 重复 OpenSQLite 与显式二次 Migrate 均不报错，locator 表结构不变。
func TestMigrateEmptyDatabaseIdempotent(t *testing.T) {
	dsn := filepath.Join(t.TempDir(), "praxis.db")

	// 迁移路径不触 DocumentSource，nil 足够——本测试只验证 schema 演进。
	st, err := locator.OpenSQLite(dsn, nil)
	if err != nil {
		t.Fatalf("first OpenSQLite (migrate on empty db): %v", err)
	}
	raw := storeOpenRaw(t, dsn)
	first := migQueryLines(t, raw, migLocatorSchemaQuery)
	if err := st.Close(); err != nil {
		t.Fatalf("close: %v", err)
	}

	for _, tbl := range []string{"locator_index", "locator_stats", "locator_schema_migrations"} {
		found := false
		for _, line := range first {
			if strings.HasPrefix(line, tbl+" |") {
				found = true
			}
		}
		if !found {
			t.Errorf("迁移后缺表 %s（schema 快照: %v）", tbl, first)
		}
	}

	st2, err := locator.OpenSQLite(dsn, nil)
	if err != nil {
		t.Fatalf("second OpenSQLite (migrate must be idempotent): %v", err)
	}
	t.Cleanup(func() { st2.Close() })
	second := migQueryLines(t, raw, migLocatorSchemaQuery)
	if !reflect.DeepEqual(first, second) {
		t.Errorf("重复 OpenSQLite 后 schema 变化:\nfirst  %v\nsecond %v", first, second)
	}

	// 显式再跑一次迁移（版本跳过路径）。
	if err := locator.Migrate(raw); err != nil {
		t.Fatalf("explicit re-migrate: %v", err)
	}
	third := migQueryLines(t, raw, migLocatorSchemaQuery)
	if !reflect.DeepEqual(first, third) {
		t.Errorf("显式二次迁移后 schema 变化:\nfirst %v\nthird %v", first, third)
	}
}

// TestMigrateOnExistingRegistryDataUntouched 覆盖 spec「不触碰既有注册表结构」
// scenario（任务 6.7 前半）：在已有 registry 数据的库上执行 locator 迁移，
// SKILL / SKILL_VERSION / SITE_MEMORY 结构与数据逐字节不变，仅新增 locator 自有对象。
func TestMigrateOnExistingRegistryDataUntouched(t *testing.T) {
	dsn := filepath.Join(t.TempDir(), "praxis.db")
	ctx := context.Background()

	reg, err := registry.OpenSQLite(dsn)
	if err != nil {
		t.Fatalf("registry.OpenSQLite: %v", err)
	}
	t.Cleanup(func() { reg.Close() })
	if _, err := reg.RegisterVersion(ctx, storeLoadFullFeatured(t)); err != nil {
		t.Fatalf("RegisterVersion: %v", err)
	}
	mem := registry.SiteMemory{Domain: "ecom-x.example", BestTier: "T2", BestIdentity: "profile-7"}
	if err := reg.PutSiteMemory(ctx, mem); err != nil {
		t.Fatalf("PutSiteMemory: %v", err)
	}

	raw := storeOpenRaw(t, dsn)
	beforeSnap := migRegistrySnapshot(t, raw)
	beforeTables := migTableNames(t, raw)
	beforeObjects := migObjectNames(t, raw)

	st, err := locator.OpenSQLite(dsn, reg)
	if err != nil {
		t.Fatalf("locator.OpenSQLite on registry db: %v", err)
	}
	t.Cleanup(func() { st.Close() })

	if afterSnap := migRegistrySnapshot(t, raw); !reflect.DeepEqual(beforeSnap, afterSnap) {
		t.Errorf("registry 结构或数据在 locator 迁移后改变:\nbefore %v\nafter  %v", beforeSnap, afterSnap)
	}

	wantTables := []string{"locator_index", "locator_schema_migrations", "locator_stats"}
	if newTables := migNewNames(beforeTables, migTableNames(t, raw)); !reflect.DeepEqual(newTables, wantTables) {
		t.Errorf("新增表 = %v, want %v", newTables, wantTables)
	}
	// 索引与自动索引也必须全部归属 locator（不在 registry 表上建任何对象）。
	for _, name := range migNewNames(beforeObjects, migObjectNames(t, raw)) {
		if !strings.Contains(name, "locator_") {
			t.Errorf("迁移新增了非 locator 对象: %s", name)
		}
	}
}

// TestRollbackDropLocatorTablesRegistryUnaffected 覆盖任务 6.7 回滚验证
// （design Migration Plan：回滚 = 删除两张 locator 表与 internal/locator 包，
// registry 零影响）。本测试自动化"删表"半边；"删包"半边由 registry 不 import
// locator（无反向依赖）在编译期保证，无需运行时测试。
func TestRollbackDropLocatorTablesRegistryUnaffected(t *testing.T) {
	env := storeNewEnv(t)
	ctx := context.Background()
	sv := storeRegisterAndIndex(t, env, storeLoadFullFeatured(t))
	// 写入统计，使回滚场景覆盖两张表都有数据的形态。
	if err := env.store.RecordHit(ctx, locator.LocatorIdentity{
		SkillRef: sv.SkillRef, NodeID: "n5", Kind: "ax", Value: "role=combobox,name~=搜索",
	}); err != nil {
		t.Fatalf("RecordHit: %v", err)
	}

	raw := storeOpenRaw(t, env.dsn)
	before := migRegistrySnapshot(t, raw)

	if err := env.store.Close(); err != nil {
		t.Fatalf("close locator store: %v", err)
	}
	for _, tbl := range []string{"locator_index", "locator_stats", "locator_schema_migrations"} {
		if _, err := raw.Exec(`DROP TABLE ` + tbl); err != nil {
			t.Fatalf("drop %s: %v", tbl, err)
		}
	}

	// 既有数据逐字节不变。
	if after := migRegistrySnapshot(t, raw); !reflect.DeepEqual(before, after) {
		t.Errorf("registry 数据在删除 locator 表后改变:\nbefore %v\nafter  %v", before, after)
	}

	// registry 读写功能全部正常。
	skill, err := env.reg.GetSkill(ctx, storeSkillRef1)
	if err != nil {
		t.Fatalf("GetSkill after rollback: %v", err)
	}
	if skill.Site != "ecom-x.example" {
		t.Errorf("GetSkill.Site = %q, want %q", skill.Site, "ecom-x.example")
	}
	got111, err := env.reg.GetVersion(ctx, storeSkillRef1, "1.1.1")
	if err != nil {
		t.Fatalf("GetVersion after rollback: %v", err)
	}
	if !reflect.DeepEqual(got111.Document, storeLoadFullFeatured(t)) {
		t.Error("1.1.1 文档在回滚后与原文档不一致")
	}
	if _, err := env.reg.RegisterVersion(ctx, storePatchRankVariant(t)); err != nil {
		t.Fatalf("RegisterVersion after rollback: %v", err)
	}
	versions, err := env.reg.ListVersions(ctx, storeSkillRef1)
	if err != nil {
		t.Fatalf("ListVersions after rollback: %v", err)
	}
	if len(versions) != 2 || versions[0].Version != "1.1.1" || versions[1].Version != "1.1.2" {
		t.Errorf("ListVersions = %d 个版本, want [1.1.1 1.1.2]", len(versions))
	}
}
