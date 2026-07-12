package policy

import (
	"database/sql"
	"fmt"
)

// 带版本号迁移（tasks 3.1，design D13）。只用可移植标准 SQL
// （TEXT/REAL/INTEGER、PRIMARY KEY、CHECK），不用 SQLite 专有特性，
// 服务化换 Postgres 时 DDL 近乎不变（蓝图 05 §8）。
//
// 迁移版本域独立于 registry/locator/runmodel：多组件共用同一数据库文件
// 但各自演进 schema，各用自有 *_schema_migrations 记账，互不触碰对方表结构
// ——共用一张版本表会让各方版本序列互相踩踏，组件回滚也无法只清自己的记录。

type policyMigration struct {
	version    int
	statements []string
}

var policyMigrations = []policyMigration{
	{
		version: 1,
		statements: []string{
			// forbidden_zones 存 JSON 数组文本：模式集合无独立查询面
			// （判定总是整包读出后逐条匹配），拆子表只增加读写往返。
			// CHECK 与 SitePolicy.Validate 一致，把坏数据挡在库外。
			`CREATE TABLE site_policy (
				domain          TEXT PRIMARY KEY,
				rate_per_sec    REAL NOT NULL CHECK (rate_per_sec >= 0),
				max_concurrency INTEGER NOT NULL CHECK (max_concurrency >= 0),
				forbidden_zones TEXT NOT NULL,
				allow_high_risk INTEGER NOT NULL CHECK (allow_high_risk IN (0, 1)),
				budget_tokens   INTEGER NOT NULL CHECK (budget_tokens >= 0),
				updated_at      TEXT NOT NULL
			)`,
		},
	},
}

// Migrate 将 policy 自有表演进到最新 schema 版本，可重复执行（幂等）。
// 绝不 CREATE/ALTER/DROP registry/runmodel/locator 的任何表。
func Migrate(db *sql.DB) error {
	if _, err := db.Exec(`CREATE TABLE IF NOT EXISTS policy_schema_migrations (
		version INTEGER PRIMARY KEY
	)`); err != nil {
		return fmt.Errorf("policy: create policy_schema_migrations: %w", err)
	}

	for _, m := range policyMigrations {
		applied, err := policyMigrationApplied(db, m.version)
		if err != nil {
			return err
		}
		if applied {
			continue
		}
		if err := applyPolicyMigration(db, m); err != nil {
			return err
		}
	}
	return nil
}

func policyMigrationApplied(db *sql.DB, version int) (bool, error) {
	var n int
	err := db.QueryRow(`SELECT COUNT(*) FROM policy_schema_migrations WHERE version = ?`, version).Scan(&n)
	if err != nil {
		return false, fmt.Errorf("policy: query policy_schema_migrations: %w", err)
	}
	return n > 0, nil
}

// applyPolicyMigration 在单事务内执行迁移全部语句并记录版本号：
// 任一语句失败则整体回滚，不留半套 schema。
func applyPolicyMigration(db *sql.DB, m policyMigration) error {
	tx, err := db.Begin()
	if err != nil {
		return fmt.Errorf("policy: begin migration v%d: %w", m.version, err)
	}
	defer tx.Rollback()

	for _, stmt := range m.statements {
		if _, err := tx.Exec(stmt); err != nil {
			return fmt.Errorf("policy: migration v%d: %w", m.version, err)
		}
	}
	if _, err := tx.Exec(`INSERT INTO policy_schema_migrations (version) VALUES (?)`, m.version); err != nil {
		return fmt.Errorf("policy: record migration v%d: %w", m.version, err)
	}
	return tx.Commit()
}
