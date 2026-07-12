package registry

import (
	"database/sql"
	"fmt"
)

// 带版本号迁移（任务 4.2，spec：存储 schema 可移植）。
// 只用可移植标准 SQL（TEXT/REAL/INTEGER、PRIMARY KEY、UNIQUE、CHECK、外键），
// 不用 SQLite 专有特性（WITHOUT ROWID / AUTOINCREMENT / json_*），
// 保证服务化换 Postgres 时 DDL 近乎不变（蓝图 05 §8）。

// migration 是一个带版本号的迁移单元；statements 顺序执行于同一事务。
type migration struct {
	version    int
	statements []string
}

var migrations = []migration{
	{
		version: 1,
		statements: []string{
			`CREATE TABLE skill (
				skill_ref   TEXT PRIMARY KEY,
				site        TEXT NOT NULL,
				trust_score REAL NOT NULL DEFAULT 0 CHECK (trust_score >= 0 AND trust_score <= 1)
			)`,
			`CREATE TABLE skill_version (
				skill_ref      TEXT NOT NULL REFERENCES skill(skill_ref),
				version        TEXT NOT NULL,
				status         TEXT NOT NULL CHECK (status IN ('draft','trialing','published','deprecated')),
				diff_from_prev TEXT NOT NULL,
				document       TEXT NOT NULL,
				UNIQUE (skill_ref, version)
			)`,
			`CREATE TABLE site_memory (
				domain        TEXT PRIMARY KEY,
				best_tier     TEXT NOT NULL,
				best_identity TEXT NOT NULL
			)`,
		},
	},
	{
		version: 2,
		statements: []string{
			`ALTER TABLE skill_version ADD COLUMN evidence_run_ref TEXT NULL`,
			`ALTER TABLE skill_version ADD COLUMN evidence_all_assertions INTEGER NULL`,
			`ALTER TABLE skill_version ADD COLUMN evidence_summary TEXT NULL`,
			`ALTER TABLE skill_version ADD COLUMN evidence_recorded_at TEXT NULL`,
		},
	},
}

// Migrate 将数据库演进到最新 schema 版本。可重复执行：
// schema_migrations 记录已应用版本号，已应用的版本直接跳过（幂等）。
func Migrate(db *sql.DB) error {
	if _, err := db.Exec(`CREATE TABLE IF NOT EXISTS schema_migrations (
		version INTEGER PRIMARY KEY
	)`); err != nil {
		return fmt.Errorf("registry: create schema_migrations: %w", err)
	}

	for _, m := range migrations {
		applied, err := migrationApplied(db, m.version)
		if err != nil {
			return err
		}
		if applied {
			continue
		}
		if err := applyMigration(db, m); err != nil {
			return err
		}
	}
	return nil
}

func migrationApplied(db *sql.DB, version int) (bool, error) {
	var n int
	err := db.QueryRow(`SELECT COUNT(*) FROM schema_migrations WHERE version = ?`, version).Scan(&n)
	if err != nil {
		return false, fmt.Errorf("registry: query schema_migrations: %w", err)
	}
	return n > 0, nil
}

// applyMigration 在单事务内执行迁移全部语句并记录版本号：
// 任一语句失败则整体回滚，不留半套 schema。
func applyMigration(db *sql.DB, m migration) error {
	tx, err := db.Begin()
	if err != nil {
		return fmt.Errorf("registry: begin migration v%d: %w", m.version, err)
	}
	defer tx.Rollback()

	for _, stmt := range m.statements {
		if _, err := tx.Exec(stmt); err != nil {
			return fmt.Errorf("registry: migration v%d: %w", m.version, err)
		}
	}
	if _, err := tx.Exec(`INSERT INTO schema_migrations (version) VALUES (?)`, m.version); err != nil {
		return fmt.Errorf("registry: record migration v%d: %w", m.version, err)
	}
	return tx.Commit()
}
