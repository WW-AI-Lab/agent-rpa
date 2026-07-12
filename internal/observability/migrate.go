package observability

import (
	"database/sql"
	"fmt"
)

// 带版本号迁移（tasks 5.1，spec「Run Store 留痕」「Metrics 与 Trace 可移植
// 留痕」）。只用可移植标准 SQL（TEXT/INTEGER、UNIQUE、索引），不用 SQLite
// 专有特性，保证服务化换 Postgres 时 DDL 近乎不变（蓝图 05 §8）。
//
// 迁移版本域独立于 registry/runmodel/locator：多组件共用同一数据库文件
// （design D13），各用自有 *_schema_migrations 记账，互不触碰对方表结构。

type migration struct {
	version    int
	statements []string
}

var migrations = []migration{
	{
		version: 1,
		statements: []string{
			// locator_attempts/assertions 以 JSON 文本承载：动作级明细是
			// 只读回看数据，不参与关系查询，嵌套表会放大写入面与迁移面。
			`CREATE TABLE obs_step_trace (
				run_id           TEXT NOT NULL,
				seq              INTEGER NOT NULL,
				node_id          TEXT NOT NULL,
				node_type        TEXT NOT NULL,
				intent           TEXT NOT NULL,
				status           TEXT NOT NULL,
				duration_ms      INTEGER NOT NULL DEFAULT 0,
				locator_attempts TEXT NOT NULL,
				assertions       TEXT NOT NULL,
				artifact_uri     TEXT NOT NULL DEFAULT '',
				UNIQUE (run_id, seq)
			)`,
			// 网络摘要只落元数据列：schema 层面就不存在 body/header 的
			// 容身之处，"默认脱敏"由表结构而非纪律保证（I-5）。
			`CREATE TABLE obs_network_summary (
				run_id      TEXT NOT NULL,
				seq         INTEGER NOT NULL,
				domain      TEXT NOT NULL,
				method      TEXT NOT NULL,
				status_code INTEGER NOT NULL,
				duration_ms INTEGER NOT NULL DEFAULT 0,
				at          TEXT NOT NULL
			)`,
			// Run 级指标快照：Run 终态时一次性采集（计数/耗时/token/自愈），
			// 汇总在查询期聚合——写少读多，预聚合表会锁死汇总口径。
			`CREATE TABLE obs_run_metric (
				run_id      TEXT PRIMARY KEY,
				skill_ref   TEXT NOT NULL,
				mode        TEXT NOT NULL,
				status      TEXT NOT NULL,
				duration_ms INTEGER NOT NULL DEFAULT 0,
				token_cost  INTEGER NOT NULL DEFAULT 0,
				heal_events INTEGER NOT NULL DEFAULT 0,
				at          TEXT NOT NULL
			)`,
			`CREATE INDEX idx_obs_step_trace_run ON obs_step_trace(run_id)`,
			`CREATE INDEX idx_obs_network_summary_run ON obs_network_summary(run_id)`,
			`CREATE INDEX idx_obs_run_metric_skill ON obs_run_metric(skill_ref)`,
		},
	},
}

// Migrate 将 observability 自有表演进到最新 schema 版本，可重复执行（幂等）。
// 不触及 registry/runmodel/locator 的任何既有表。
func Migrate(db *sql.DB) error {
	if _, err := db.Exec(`CREATE TABLE IF NOT EXISTS observability_schema_migrations (
		version INTEGER PRIMARY KEY
	)`); err != nil {
		return fmt.Errorf("observability: create observability_schema_migrations: %w", err)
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
	err := db.QueryRow(`SELECT COUNT(*) FROM observability_schema_migrations WHERE version = ?`, version).Scan(&n)
	if err != nil {
		return false, fmt.Errorf("observability: query observability_schema_migrations: %w", err)
	}
	return n > 0, nil
}

// applyMigration 在单事务内执行迁移全部语句并记录版本号：
// 任一语句失败则整体回滚，不留半套 schema。
func applyMigration(db *sql.DB, m migration) error {
	tx, err := db.Begin()
	if err != nil {
		return fmt.Errorf("observability: begin migration v%d: %w", m.version, err)
	}
	defer tx.Rollback()

	for _, stmt := range m.statements {
		if _, err := tx.Exec(stmt); err != nil {
			return fmt.Errorf("observability: migration v%d: %w", m.version, err)
		}
	}
	if _, err := tx.Exec(`INSERT INTO observability_schema_migrations (version) VALUES (?)`, m.version); err != nil {
		return fmt.Errorf("observability: record migration v%d: %w", m.version, err)
	}
	return tx.Commit()
}
