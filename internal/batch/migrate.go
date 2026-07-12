// migrate.go 是 batch 自有表的版本化迁移（tasks 4.1，spec batch-execution
// 「批次簿记与断点续跑」迁移 scenario，design D3）：BATCH/BATCH_ROW 复用
// skill-registry 同一 SQLite 数据库，但绝不 CREATE/ALTER/DROP registry /
// locator / run-model 的任何既有表。
//
// 风格对齐 internal/registry/migrate.go 与 internal/locator/migrate.go：
// 只用可移植标准 SQL（TEXT/INTEGER、PRIMARY KEY、UNIQUE、CHECK、外键），
// 不用 SQLite 专有特性，服务化换 Postgres 时 DDL 近乎不变（蓝图 05 §8）。
package batch

import (
	"database/sql"
	"fmt"
)

// batchMigration 是一个带版本号的迁移单元；statements 顺序执行于同一事务。
type batchMigration struct {
	version    int
	statements []string
}

var batchMigrations = []batchMigration{
	{
		version: 1,
		statements: []string{
			// BATCH 实体（design D3）：批次元数据与批量流控声明。
			// key_columns/identities 存 JSON 文本——它们是随批次整存整取的
			// 声明快照，无逐元素查询诉求，不值得为其建关联表。
			`CREATE TABLE batch (
				batch_id           TEXT PRIMARY KEY,
				skill_ref          TEXT NOT NULL,
				fingerprint        TEXT NOT NULL DEFAULT '',
				status             TEXT NOT NULL CHECK (status IN
					('created','dry_run','running','paused','stopped','completed')),
				dry_run_rows       INTEGER NOT NULL DEFAULT 0,
				key_columns        TEXT NOT NULL,
				identities         TEXT NOT NULL,
				heal_budget_tokens INTEGER NOT NULL DEFAULT 0,
				created_at         TEXT NOT NULL
			)`,
			// BATCH_ROW 实体：行终态唯一真理源（队列重入队/Run 重试不改变
			// 已终态行）。status 的 CHECK 与 RowStatus 枚举一致，把坏数据
			// 挡在库外；inputs/outputs 存 JSON（机密只以 %vault:...% 占位
			// 形态经过，I-5）；duration_ms 用整数毫秒承载耗时（可移植）。
			`CREATE TABLE batch_row (
				batch_id     TEXT NOT NULL REFERENCES batch(batch_id),
				row_id       TEXT NOT NULL,
				line         INTEGER NOT NULL DEFAULT 0,
				inputs       TEXT NOT NULL,
				outputs      TEXT NOT NULL,
				identity     TEXT NOT NULL DEFAULT '',
				business_key TEXT NOT NULL DEFAULT '',
				status       TEXT NOT NULL CHECK (status IN
					('pending','running','success','failed','skipped')),
				run_id       TEXT NOT NULL DEFAULT '',
				version      TEXT NOT NULL DEFAULT '',
				reason       TEXT NOT NULL DEFAULT '',
				duration_ms  INTEGER NOT NULL DEFAULT 0,
				UNIQUE (batch_id, row_id)
			)`,
			// 双查询面：按批次查全部行（汇聚/断点续跑）、按批次+状态查
			// 非终态行（对账）。
			`CREATE INDEX idx_batch_row_batch ON batch_row(batch_id)`,
			`CREATE INDEX idx_batch_row_status ON batch_row(batch_id, status)`,
		},
	},
}

// Migrate 将 batch 自有表演进到最新 schema 版本，可重复执行（幂等）。
//
// 迁移版本域独立于 registry/locator/runmodel：多个组件共用同一数据库文件
// 但各自演进 schema、互不感知对方版本号——共用一张版本表会让双方版本序列
// 互相踩踏，组件回滚也无法只清自己的记录（同 locator 先例论证），故 batch
// 用 batch_schema_migrations 独立记账。
func Migrate(db *sql.DB) error {
	if _, err := db.Exec(`CREATE TABLE IF NOT EXISTS batch_schema_migrations (
		version INTEGER PRIMARY KEY
	)`); err != nil {
		return fmt.Errorf("batch: create batch_schema_migrations: %w", err)
	}

	for _, m := range batchMigrations {
		applied, err := batchMigrationApplied(db, m.version)
		if err != nil {
			return err
		}
		if applied {
			continue
		}
		if err := applyBatchMigration(db, m); err != nil {
			return err
		}
	}
	return nil
}

func batchMigrationApplied(db *sql.DB, version int) (bool, error) {
	var n int
	err := db.QueryRow(`SELECT COUNT(*) FROM batch_schema_migrations WHERE version = ?`, version).Scan(&n)
	if err != nil {
		return false, fmt.Errorf("batch: query batch_schema_migrations: %w", err)
	}
	return n > 0, nil
}

// applyBatchMigration 在单事务内执行迁移全部语句并记录版本号：
// 任一语句失败则整体回滚，不留半套 schema。
func applyBatchMigration(db *sql.DB, m batchMigration) error {
	tx, err := db.Begin()
	if err != nil {
		return fmt.Errorf("batch: begin migration v%d: %w", m.version, err)
	}
	defer tx.Rollback()

	for _, stmt := range m.statements {
		if _, err := tx.Exec(stmt); err != nil {
			return fmt.Errorf("batch: migration v%d: %w", m.version, err)
		}
	}
	if _, err := tx.Exec(`INSERT INTO batch_schema_migrations (version) VALUES (?)`, m.version); err != nil {
		return fmt.Errorf("batch: record migration v%d: %w", m.version, err)
	}
	return tx.Commit()
}
