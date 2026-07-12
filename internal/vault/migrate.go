package vault

import (
	"database/sql"
	"fmt"
)

// 带版本号迁移（tasks 4.1，design D13）。与 runmodel/registry 同模式：
// 可与它们共用同一 SQLite 文件，自有 vault_schema_migrations 记账、
// 互不触碰对方表结构；只用可移植标准 SQL，服务化换 Postgres 时 DDL 近乎不变。
//
// ciphertext 列存 base64 文本而非 BLOB：跨引擎可移植性优先（文本列在
// SQLite/Postgres/备份工具间行为一致），密文体量小、编码开销可忽略。

type migration struct {
	version    int
	statements []string
}

var migrations = []migration{
	{
		version: 1,
		statements: []string{
			`CREATE TABLE vault_secret (
				key        TEXT PRIMARY KEY,
				kind       TEXT NOT NULL CHECK (kind IN ('credential','identity_profile','proxy')),
				ciphertext TEXT NOT NULL,
				created_at TEXT NOT NULL,
				updated_at TEXT NOT NULL
			)`,
			`CREATE INDEX idx_vault_secret_kind ON vault_secret(kind)`,
		},
	},
}

// Migrate 将 vault 自有表演进到最新 schema 版本，可重复执行（幂等）。
func Migrate(db *sql.DB) error {
	if _, err := db.Exec(`CREATE TABLE IF NOT EXISTS vault_schema_migrations (
		version INTEGER PRIMARY KEY
	)`); err != nil {
		return fmt.Errorf("vault: create vault_schema_migrations: %w", err)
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
	err := db.QueryRow(`SELECT COUNT(*) FROM vault_schema_migrations WHERE version = ?`, version).Scan(&n)
	if err != nil {
		return false, fmt.Errorf("vault: query vault_schema_migrations: %w", err)
	}
	return n > 0, nil
}

// applyMigration 单事务执行迁移全部语句并记录版本号：任一失败整体回滚。
func applyMigration(db *sql.DB, m migration) error {
	tx, err := db.Begin()
	if err != nil {
		return fmt.Errorf("vault: begin migration v%d: %w", m.version, err)
	}
	defer tx.Rollback()

	for _, stmt := range m.statements {
		if _, err := tx.Exec(stmt); err != nil {
			return fmt.Errorf("vault: migration v%d: %w", m.version, err)
		}
	}
	if _, err := tx.Exec(`INSERT INTO vault_schema_migrations (version) VALUES (?)`, m.version); err != nil {
		return fmt.Errorf("vault: record migration v%d: %w", m.version, err)
	}
	return tx.Commit()
}
