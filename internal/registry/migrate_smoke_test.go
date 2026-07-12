package registry

import (
	"context"
	"database/sql"
	"path/filepath"
	"testing"
)

// 迁移冒烟测试：同一库文件上两次 OpenSQLite（各触发一次 Migrate）断言幂等——
// 迁移无版本跳过逻辑时第二次 CREATE TABLE 会直接失败。
// 只经 Registry 接口访问，不 import SQLite 驱动（任务 6.4 的 grep 断言前提）。
func TestMigrateIdempotent(t *testing.T) {
	dsn := filepath.Join(t.TempDir(), "registry.db")

	reg, err := OpenSQLite(dsn)
	if err != nil {
		t.Fatalf("first open (migrate): %v", err)
	}
	if err := reg.Close(); err != nil {
		t.Fatalf("close: %v", err)
	}

	reg, err = OpenSQLite(dsn)
	if err != nil {
		t.Fatalf("second open (migrate must be idempotent): %v", err)
	}
	defer reg.Close()

	// 三张表可用性经接口验证：site_memory 写读、skill/skill_version 查询
	// 走到表触达路径（未命中返回哨兵错误而非表缺失错误）。
	ctx := context.Background()
	mem := SiteMemory{Domain: "ecom-x.example", BestTier: "T2", BestIdentity: "profile-7"}
	if err := reg.PutSiteMemory(ctx, mem); err != nil {
		t.Fatalf("put site memory: %v", err)
	}
	got, err := reg.GetSiteMemory(ctx, mem.Domain)
	if err != nil {
		t.Fatalf("get site memory: %v", err)
	}
	if *got != mem {
		t.Errorf("site memory round-trip = %+v, want %+v", *got, mem)
	}

	if _, err := reg.GetSkill(ctx, "no-such@skill"); err == nil {
		t.Error("GetSkill on empty skill table should fail with ErrSkillNotFound")
	}
	if _, err := reg.GetVersion(ctx, "no-such@skill", "1.0.0"); err == nil {
		t.Error("GetVersion on empty skill_version table should fail with ErrVersionNotFound")
	}
}

func TestMigrateV1RowsGainNullableEvidenceColumns(t *testing.T) {
	db, err := OpenSQLiteDB(filepath.Join(t.TempDir(), "registry-v1.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.Exec(`CREATE TABLE schema_migrations (version INTEGER PRIMARY KEY)`); err != nil {
		t.Fatal(err)
	}
	for _, stmt := range migrations[0].statements {
		if _, err := db.Exec(stmt); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := db.Exec(`INSERT INTO schema_migrations(version) VALUES (1)`); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO skill(skill_ref, site) VALUES (?, ?)`, "old@site", "site"); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO skill_version(skill_ref, version, status, diff_from_prev, document) VALUES (?, ?, ?, ?, ?)`, "old@site", "1.0.0", "published", `{}`, `{}`); err != nil {
		t.Fatal(err)
	}
	if err := Migrate(db); err != nil {
		t.Fatal(err)
	}
	var runRef, assertions, summary, recordedAt sql.NullString
	if err := db.QueryRow(`SELECT evidence_run_ref, evidence_all_assertions, evidence_summary, evidence_recorded_at FROM skill_version WHERE skill_ref = ?`, "old@site").Scan(&runRef, &assertions, &summary, &recordedAt); err != nil {
		t.Fatal(err)
	}
	if runRef.Valid || assertions.Valid || summary.Valid || recordedAt.Valid {
		t.Fatalf("old row evidence must remain absent: %v %v %v %v", runRef, assertions, summary, recordedAt)
	}
	if err := Migrate(db); err != nil {
		t.Fatalf("repeated v2 migrate: %v", err)
	}
}
