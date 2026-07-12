package runmodel

import (
	"database/sql"
	"fmt"
)

// 带版本号迁移（tasks 1.3，spec「RUN 持久化与存储可移植」，design D13）。
// 只用可移植标准 SQL（TEXT/INTEGER、PRIMARY KEY、UNIQUE、CHECK、外键），
// 不用 SQLite 专有特性，保证服务化换 Postgres 时 DDL 近乎不变（蓝图 05 §8）。
//
// 迁移版本域独立于 registry/locator：三个组件共用同一数据库文件（design D13），
// 各用自有 *_schema_migrations 记账，互不触碰对方表结构。

type migration struct {
	version    int
	statements []string
}

var migrations = []migration{
	{
		version: 1,
		statements: []string{
			`CREATE TABLE run (
				run_id           TEXT PRIMARY KEY,
				mode             TEXT NOT NULL CHECK (mode IN ('explore','replay')),
				skill_ref        TEXT NOT NULL,
				inputs           TEXT NOT NULL,
				tier             TEXT NOT NULL,
				identity_profile TEXT NOT NULL,
				identity_seed    TEXT NOT NULL,
				token_cost       INTEGER NOT NULL DEFAULT 0,
				status           TEXT NOT NULL CHECK (status IN
					('queued','admitted','rejected','running','healing','needs_human','succeeded','failed')),
				artifacts        TEXT NOT NULL,
				checkpoint       TEXT NOT NULL DEFAULT '',
				created_at       TEXT NOT NULL,
				updated_at       TEXT NOT NULL
			)`,
			`CREATE TABLE run_transition (
				run_id      TEXT NOT NULL REFERENCES run(run_id),
				seq         INTEGER NOT NULL,
				from_status TEXT NOT NULL,
				to_status   TEXT NOT NULL,
				reason      TEXT NOT NULL,
				at          TEXT NOT NULL,
				UNIQUE (run_id, seq)
			)`,
			`CREATE TABLE heal_event (
				id               TEXT PRIMARY KEY,
				run_id           TEXT NOT NULL REFERENCES run(run_id),
				step             TEXT NOT NULL,
				level            TEXT NOT NULL CHECK (level IN ('L1','L2','L3')),
				outcome          TEXT NOT NULL CHECK (outcome IN ('success','failed','escalated')),
				token_cost       INTEGER NOT NULL DEFAULT 0,
				at               TEXT NOT NULL,
				skill_change_ref TEXT NOT NULL DEFAULT ''
			)`,
			`CREATE TABLE escalation (
				id          TEXT PRIMARY KEY,
				run_id      TEXT NOT NULL REFERENCES run(run_id),
				kind        TEXT NOT NULL CHECK (kind IN ('needs_human','needs_approval')),
				reason      TEXT NOT NULL,
				context_ref TEXT NOT NULL DEFAULT '',
				at          TEXT NOT NULL,
				disposition TEXT NOT NULL CHECK (disposition IN ('pending','resumed','rejected')),
				disposed_at TEXT
			)`,
			`CREATE INDEX idx_run_skill ON run(skill_ref)`,
			`CREATE INDEX idx_run_status ON run(status)`,
			`CREATE INDEX idx_heal_event_run ON heal_event(run_id)`,
			`CREATE INDEX idx_escalation_run ON escalation(run_id)`,
		},
	},
}

// Migrate 将 run-model 自有表演进到最新 schema 版本，可重复执行（幂等）。
// 不触及 skill-registry 的 SKILL/SKILL_VERSION/SITE_MEMORY 与 locator 表。
func Migrate(db *sql.DB) error {
	if _, err := db.Exec(`CREATE TABLE IF NOT EXISTS runmodel_schema_migrations (
		version INTEGER PRIMARY KEY
	)`); err != nil {
		return fmt.Errorf("runmodel: create runmodel_schema_migrations: %w", err)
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
	err := db.QueryRow(`SELECT COUNT(*) FROM runmodel_schema_migrations WHERE version = ?`, version).Scan(&n)
	if err != nil {
		return false, fmt.Errorf("runmodel: query runmodel_schema_migrations: %w", err)
	}
	return n > 0, nil
}

// applyMigration 在单事务内执行迁移全部语句并记录版本号：
// 任一语句失败则整体回滚，不留半套 schema。
func applyMigration(db *sql.DB, m migration) error {
	tx, err := db.Begin()
	if err != nil {
		return fmt.Errorf("runmodel: begin migration v%d: %w", m.version, err)
	}
	defer tx.Rollback()

	for _, stmt := range m.statements {
		if _, err := tx.Exec(stmt); err != nil {
			return fmt.Errorf("runmodel: migration v%d: %w", m.version, err)
		}
	}
	if _, err := tx.Exec(`INSERT INTO runmodel_schema_migrations (version) VALUES (?)`, m.version); err != nil {
		return fmt.Errorf("runmodel: record migration v%d: %w", m.version, err)
	}
	return tx.Commit()
}
