// migrate.go 是 locator 自有表的版本化迁移（任务 3.1，design D3，
// spec「定位器派生索引与节点级查询」：索引与统计表 MUST 经 internal/locator
// 自有版本化迁移脚本管理，MUST NOT 修改 SKILL / SKILL_VERSION / SITE_MEMORY）。
//
// 风格对齐 internal/registry/migrate.go：只用可移植标准 SQL
// （TEXT/REAL/INTEGER、PRIMARY KEY、UNIQUE、CHECK），不用 SQLite 专有特性，
// 服务化换 Postgres 时 DDL 近乎不变。
package locator

import (
	"database/sql"
	"fmt"
)

// locatorMigration 是一个带版本号的迁移单元；statements 顺序执行于同一事务。
type locatorMigration struct {
	version    int
	statements []string
}

var locatorMigrations = []locatorMigration{
	{
		version: 1,
		statements: []string{
			// 派生索引：来源是技能包文档的交互节点 target_locators，可全量重建。
			// rank 的 [0,1] CHECK 与 skillpkg 校验一致，把坏数据挡在库外。
			`CREATE TABLE locator_index (
				skill_ref TEXT NOT NULL,
				version   TEXT NOT NULL,
				node_id   TEXT NOT NULL,
				kind      TEXT NOT NULL,
				value     TEXT NOT NULL,
				rank      REAL NOT NULL CHECK (rank >= 0 AND rank <= 1),
				UNIQUE (skill_ref, version, node_id, kind, value)
			)`,
			// 双查询面（design：性能）：按 (kind, value) 查使用方、
			// 按 (skill_ref, node_id) 列节点定位器。
			`CREATE INDEX locator_index_by_kind_value ON locator_index (kind, value)`,
			`CREATE INDEX locator_index_by_skill_node ON locator_index (skill_ref, node_id)`,
			// 运行统计与索引分离存储（design D5）：统计身份不含 version——
			// 统计是跨版本运行事实，patch 重排不重置计数（stats.go LocatorIdentity 契约）。
			// window 存 EncodeWindow 产出的 '1'/'0' 序列（最旧在前），
			// 滚动/淘汰语义单源在 stats.go，存储层不复制一份。
			`CREATE TABLE locator_stats (
				skill_ref TEXT NOT NULL,
				node_id   TEXT NOT NULL,
				kind      TEXT NOT NULL,
				value     TEXT NOT NULL,
				window    TEXT NOT NULL,
				PRIMARY KEY (skill_ref, node_id, kind, value)
			)`,
		},
	},
}

// Migrate 将 locator 自有表演进到最新 schema 版本，可重复执行（幂等）。
//
// 迁移版本域独立于 registry 的 schema_migrations：两个组件共用同一数据库文件
// 但各自演进 schema、互不感知对方的版本号——若共用一张版本表，双方的版本序列
// 会互相踩踏（registry v2 与 locator v2 无法区分），组件删除/回滚也无法只清
// 自己的版本记录。故 locator 用 locator_schema_migrations 独立记账。
// 本迁移绝不 CREATE/ALTER/DROP registry 的任何表。
func Migrate(db *sql.DB) error {
	if _, err := db.Exec(`CREATE TABLE IF NOT EXISTS locator_schema_migrations (
		version INTEGER PRIMARY KEY
	)`); err != nil {
		return fmt.Errorf("locator: create locator_schema_migrations: %w", err)
	}

	for _, m := range locatorMigrations {
		applied, err := locatorMigrationApplied(db, m.version)
		if err != nil {
			return err
		}
		if applied {
			continue
		}
		if err := applyLocatorMigration(db, m); err != nil {
			return err
		}
	}
	return nil
}

func locatorMigrationApplied(db *sql.DB, version int) (bool, error) {
	var n int
	err := db.QueryRow(`SELECT COUNT(*) FROM locator_schema_migrations WHERE version = ?`, version).Scan(&n)
	if err != nil {
		return false, fmt.Errorf("locator: query locator_schema_migrations: %w", err)
	}
	return n > 0, nil
}

// applyLocatorMigration 在单事务内执行迁移全部语句并记录版本号：
// 任一语句失败则整体回滚，不留半套 schema。
func applyLocatorMigration(db *sql.DB, m locatorMigration) error {
	tx, err := db.Begin()
	if err != nil {
		return fmt.Errorf("locator: begin migration v%d: %w", m.version, err)
	}
	defer tx.Rollback()

	for _, stmt := range m.statements {
		if _, err := tx.Exec(stmt); err != nil {
			return fmt.Errorf("locator: migration v%d: %w", m.version, err)
		}
	}
	if _, err := tx.Exec(`INSERT INTO locator_schema_migrations (version) VALUES (?)`, m.version); err != nil {
		return fmt.Errorf("locator: record migration v%d: %w", m.version, err)
	}
	return tx.Commit()
}
