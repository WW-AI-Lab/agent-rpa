// pg.go 是 Store 的 Postgres 后端（service-mode 任务 4.1，design D4，
// spec service-mode「控制面存储演进为 Postgres（schema 不变）」）。
//
// 架构约束（design D4 / Risks「存储后端切换正确性」）：
//   - schema 单源：MigratePostgres 迭代 migrate.go 共享 locatorMigrations
//     变量执行同一 DDL，绝不复制 DDL 文本；记账表 locator_schema_migrations
//     同名同构，记账查询按 Postgres 占位符（$N）书写。
//   - 唯一的 DDL 方言适配：`window` 是 Postgres 保留关键字（SQLite 中仅在
//     窗口函数上下文保留），共享 DDL 中该列名不加引号无法在 Postgres 执行。
//     pgQuoteWindow 对共享语句做机械的标识符加引号改写（列名逐字仍是
//     window，表结构不变）——这是词法适配而非另一份 schema。
//   - 行为单源：各方法 SQL 以 sqlite.go 为真理源逐条对应（经 rebind 把 '?'
//     依序改写为 $N；引用 window 列处加引号）；事务边界、fire-and-forget
//     统计降级、排序确定性、重建不清统计等语义一致。
//   - 上层零改动：调用方只经 Store 接口访问，本文件之外不出现 Postgres
//     专有 API；缺省装配仍是 SQLite（OpenSQLite 与默认路径未动）。
//
// 已知类型差异（与 registry/pg.go 同）：Postgres 的 REAL 是 float4，
// rank 经 float4 存储读回有超出 float32 精度的尾差。CheckConsistency 的
// rank 比对因此在 float32 精度上进行（见 pgStore.CheckConsistency 注释）；
// schema 逐字不变优先于精度（D4，不改列类型）。
package locator

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"regexp"
	"sort"
	"strconv"
	"strings"

	"github.com/WW-AI-Lab/Agent-RPA/pkg/skillpkg"

	_ "github.com/jackc/pgx/v5/stdlib" // Postgres driver 仅在服务化装配路径使用（design D10）
)

// rebind 把 SQLite 参考实现的 '?' 占位符依序改写为 Postgres 的 $1..$N。
// 前提：本包 SQL 不存在含 '?' 的字符串字面量（与 registry/pg.go 同约定）。
func rebind(query string) string {
	var b strings.Builder
	b.Grow(len(query) + 8)
	n := 0
	for _, r := range query {
		if r == '?' {
			n++
			b.WriteByte('$')
			b.WriteString(strconv.Itoa(n))
			continue
		}
		b.WriteRune(r)
	}
	return b.String()
}

// pgWindowIdentRe 匹配独立的 window 标识符（词边界）。前提：共享 DDL 中
// window 只作为 locator_stats 的列名出现，语句无含该词的字符串字面量。
var pgWindowIdentRe = regexp.MustCompile(`\bwindow\b`)

// pgQuoteWindow 把共享迁移语句中的保留关键字列名 window 加双引号，
// 使同一 DDL 可在 Postgres 执行；加引号不改变列名本身（仍是小写 window），
// information_schema 读出的列名与 SQLite 逐字一致。
func pgQuoteWindow(stmt string) string {
	return pgWindowIdentRe.ReplaceAllString(stmt, `"window"`)
}

type pgStore struct {
	db   *sql.DB
	docs DocumentSource
}

var _ Store = (*pgStore)(nil)

// OpenPostgres 打开 Postgres 连接并执行 locator 自有迁移（对称 OpenSQLite）。
// DSN 凭据的 %vault:...% 占位解引用发生在装配层（I-5 边界）。
//
// 与 SQLite 版差异：不设 SetMaxOpenConns(1) 与 busy_timeout——二者是
// SQLite 单写锁与内存库特性的补偿，Postgres 天然多连接并发（MVCC）。
func OpenPostgres(dsn string, docs DocumentSource) (Store, error) {
	db, err := sql.Open("pgx", dsn)
	if err != nil {
		return nil, fmt.Errorf("locator: open postgres: %w", err)
	}
	if err := MigratePostgres(db); err != nil {
		db.Close()
		return nil, err
	}
	return &pgStore{db: db, docs: docs}, nil
}

// MigratePostgres 将 locator 自有表在 Postgres 上演进到最新 schema 版本，
// 幂等可重复执行。版本域独立于 registry（locator_schema_migrations 独立
// 记账，理由见 migrate.go）；绝不 CREATE/ALTER/DROP registry 的任何表。
func MigratePostgres(db *sql.DB) error {
	if _, err := db.Exec(`CREATE TABLE IF NOT EXISTS locator_schema_migrations (
		version INTEGER PRIMARY KEY
	)`); err != nil {
		return fmt.Errorf("locator: create locator_schema_migrations: %w", err)
	}

	for _, m := range locatorMigrations {
		var n int
		if err := db.QueryRow(
			`SELECT COUNT(*) FROM locator_schema_migrations WHERE version = $1`, m.version,
		).Scan(&n); err != nil {
			return fmt.Errorf("locator: query locator_schema_migrations: %w", err)
		}
		if n > 0 {
			continue
		}
		if err := applyLocatorMigrationPostgres(db, m); err != nil {
			return err
		}
	}
	return nil
}

// applyLocatorMigrationPostgres 在单事务内执行共享迁移单元的全部语句
// （经 pgQuoteWindow 词法适配）并记录版本号：任一语句失败整体回滚。
func applyLocatorMigrationPostgres(db *sql.DB, m locatorMigration) error {
	tx, err := db.Begin()
	if err != nil {
		return fmt.Errorf("locator: begin migration v%d: %w", m.version, err)
	}
	defer tx.Rollback()

	for _, stmt := range m.statements {
		if _, err := tx.Exec(pgQuoteWindow(stmt)); err != nil {
			return fmt.Errorf("locator: migration v%d: %w", m.version, err)
		}
	}
	if _, err := tx.Exec(`INSERT INTO locator_schema_migrations (version) VALUES ($1)`, m.version); err != nil {
		return fmt.Errorf("locator: record migration v%d: %w", m.version, err)
	}
	return tx.Commit()
}

func (s *pgStore) Close() error { return s.db.Close() }

// pgInsertIndexRows 与 insertIndexRows 同源（sqlite.go），仅占位符方言不同。
func pgInsertIndexRows(ctx context.Context, tx *sql.Tx, rows []indexRow) error {
	for _, r := range rows {
		if _, err := tx.ExecContext(ctx, rebind(
			`INSERT INTO locator_index (skill_ref, version, node_id, kind, value, rank)
			 VALUES (?, ?, ?, ?, ?, ?)`),
			r.skillRef, r.version, r.nodeID, r.kind, r.value, r.rank); err != nil {
			return fmt.Errorf("locator: insert index row %s@%s/%s: %w", r.skillRef, r.version, r.nodeID, err)
		}
	}
	return nil
}

func (s *pgStore) IndexVersion(ctx context.Context, skillRef, version string) error {
	sv, err := s.docs.GetVersion(ctx, skillRef, version)
	if err != nil {
		return fmt.Errorf("locator: load document %s@%s: %w", skillRef, version, err)
	}
	rows, err := rowsFromDocument(sv)
	if err != nil {
		return err
	}

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("locator: begin index version: %w", err)
	}
	defer tx.Rollback()

	// 先整体删除旧行再插入：重索引即全量替换，重复调用幂等（同参考实现）。
	if _, err := tx.ExecContext(ctx, rebind(
		`DELETE FROM locator_index WHERE skill_ref = ? AND version = ?`),
		skillRef, version); err != nil {
		return fmt.Errorf("locator: clear old index rows %s@%s: %w", skillRef, version, err)
	}
	if err := pgInsertIndexRows(ctx, tx, rows); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("locator: commit index version: %w", err)
	}
	return nil
}

func (s *pgStore) FindUsages(ctx context.Context, kind skillpkg.LocatorKind, value string) ([]Usage, error) {
	rows, err := s.db.QueryContext(ctx, rebind(
		`SELECT skill_ref, version, node_id FROM locator_index
		 WHERE kind = ? AND value = ?
		 ORDER BY skill_ref, version, node_id`), string(kind), value)
	if err != nil {
		return nil, fmt.Errorf("locator: find usages: %w", err)
	}
	defer rows.Close()

	var out []Usage
	for rows.Next() {
		var u Usage
		if err := rows.Scan(&u.SkillRef, &u.Version, &u.NodeID); err != nil {
			return nil, fmt.Errorf("locator: scan usage: %w", err)
		}
		out = append(out, u)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("locator: find usages: %w", err)
	}
	return out, nil
}

func (s *pgStore) ListNodeLocators(ctx context.Context, skillRef, nodeID string) ([]IndexedLocator, error) {
	// join 条件不含 version（统计是跨版本运行事实，同参考实现）；
	// window 列名按 Postgres 保留字规则加引号（见文件头注释）。
	rows, err := s.db.QueryContext(ctx, rebind(
		`SELECT i.version, i.kind, i.value, i.rank, COALESCE(st."window", '')
		 FROM locator_index i
		 LEFT JOIN locator_stats st
		   ON st.skill_ref = i.skill_ref AND st.node_id = i.node_id
		  AND st.kind = i.kind AND st.value = i.value
		 WHERE i.skill_ref = ? AND i.node_id = ?
		 ORDER BY i.version, i.rank DESC, i.kind, i.value`), skillRef, nodeID)
	if err != nil {
		return nil, fmt.Errorf("locator: list node locators: %w", err)
	}
	defer rows.Close()

	var out []IndexedLocator
	for rows.Next() {
		var (
			l       IndexedLocator
			kind    string
			encoded string
		)
		if err := rows.Scan(&l.Version, &kind, &l.Value, &l.Rank, &encoded); err != nil {
			return nil, fmt.Errorf("locator: scan node locator: %w", err)
		}
		l.Kind = skillpkg.LocatorKind(kind)
		l.Stats = DecodeWindow(encoded).Snapshot()
		out = append(out, l)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("locator: list node locators: %w", err)
	}
	return out, nil
}

func (s *pgStore) RecordHit(ctx context.Context, id LocatorIdentity) error {
	return s.record(ctx, id, true)
}

func (s *pgStore) RecordMiss(ctx context.Context, id LocatorIdentity) error {
	return s.record(ctx, id, false)
}

// record 与参考实现同语义：读窗口 → 内存滚动（单源在 stats.go）→ 回写；
// 任何失败 wrap 后返回（fire-and-forget，错误可忽略），绝不 panic。
func (s *pgStore) record(ctx context.Context, id LocatorIdentity, hit bool) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("locator: begin record: %w", err)
	}
	defer tx.Rollback()

	var encoded string
	err = tx.QueryRowContext(ctx, rebind(
		`SELECT "window" FROM locator_stats
		 WHERE skill_ref = ? AND node_id = ? AND kind = ? AND value = ?`),
		id.SkillRef, id.NodeID, string(id.Kind), id.Value).Scan(&encoded)
	if errors.Is(err, sql.ErrNoRows) {
		encoded = ""
	} else if err != nil {
		return fmt.Errorf("locator: read window: %w", err)
	}

	w := DecodeWindow(encoded)
	w.Push(hit)

	if _, err := tx.ExecContext(ctx, rebind(
		`INSERT INTO locator_stats (skill_ref, node_id, kind, value, "window")
		 VALUES (?, ?, ?, ?, ?)
		 ON CONFLICT (skill_ref, node_id, kind, value) DO UPDATE SET "window" = excluded."window"`),
		id.SkillRef, id.NodeID, string(id.Kind), id.Value, EncodeWindow(w)); err != nil {
		return fmt.Errorf("locator: write window: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("locator: commit record: %w", err)
	}
	return nil
}

// pgListSkillRefs 与 listSkillRefs 同一边界例外论证（sqlite.go）：只读枚举
// skill 表主键列表，绝不直读 skill_version 表消费文档语义。
func (s *pgStore) pgListSkillRefs(ctx context.Context) ([]string, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT skill_ref FROM skill ORDER BY skill_ref`)
	if err != nil {
		return nil, fmt.Errorf("locator: list skill refs: %w", err)
	}
	defer rows.Close()

	var refs []string
	for rows.Next() {
		var ref string
		if err := rows.Scan(&ref); err != nil {
			return nil, fmt.Errorf("locator: scan skill ref: %w", err)
		}
		refs = append(refs, ref)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("locator: list skill refs: %w", err)
	}
	return refs, nil
}

// expectedIndexRows 与参考实现共享同一真理源读取路径语义：
// 枚举 skill → ListVersions → 解析文档（rowsFromDocument 复用 sqlite.go）。
func (s *pgStore) expectedIndexRows(ctx context.Context) ([]indexRow, error) {
	refs, err := s.pgListSkillRefs(ctx)
	if err != nil {
		return nil, err
	}
	var all []indexRow
	for _, ref := range refs {
		versions, err := s.docs.ListVersions(ctx, ref)
		if err != nil {
			return nil, fmt.Errorf("locator: list versions of %s: %w", ref, err)
		}
		for _, sv := range versions {
			rows, err := rowsFromDocument(sv)
			if err != nil {
				return nil, err
			}
			all = append(all, rows...)
		}
	}
	return all, nil
}

func (s *pgStore) RebuildIndex(ctx context.Context) error {
	all, err := s.expectedIndexRows(ctx)
	if err != nil {
		return err
	}

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("locator: begin rebuild: %w", err)
	}
	defer tx.Rollback()

	// 全量重建只清 locator_index，MUST NOT 触碰 locator_stats（同参考实现）。
	if _, err := tx.ExecContext(ctx, `DELETE FROM locator_index`); err != nil {
		return fmt.Errorf("locator: clear index: %w", err)
	}
	if err := pgInsertIndexRows(ctx, tx, all); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("locator: commit rebuild: %w", err)
	}
	return nil
}

func (s *pgStore) CheckConsistency(ctx context.Context) (*ConsistencyReport, error) {
	expectedRows, err := s.expectedIndexRows(ctx)
	if err != nil {
		return nil, err
	}
	expected := make(map[rowKey]float64, len(expectedRows))
	for _, r := range expectedRows {
		expected[rowKey{r.skillRef, r.version, r.nodeID, r.kind, r.value}] = r.rank
	}

	rows, err := s.db.QueryContext(ctx,
		`SELECT skill_ref, version, node_id, kind, value, rank FROM locator_index`)
	if err != nil {
		return nil, fmt.Errorf("locator: read index for consistency check: %w", err)
	}
	defer rows.Close()

	actual := map[rowKey]float64{}
	for rows.Next() {
		var (
			k    rowKey
			rank float64
		)
		if err := rows.Scan(&k.skillRef, &k.version, &k.nodeID, &k.kind, &k.value, &rank); err != nil {
			return nil, fmt.Errorf("locator: scan index row: %w", err)
		}
		actual[k] = rank
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("locator: read index for consistency check: %w", err)
	}

	var drifts []DriftEntry
	for k, rank := range actual {
		docRank, ok := expected[k]
		if !ok {
			drifts = append(drifts, driftEntry(k, DriftExtraRow, rank, 0))
			continue
		}
		// rank 比对在 float32 精度上进行：REAL 在 Postgres 是 float4，文档
		// 中的 float64 rank 经存储读回带尾差；直接 != 会把每一行都误报为
		// rank_mismatch。真实漂移（如自愈把 0.9 调到 0.95）远超 float32
		// 精度，判定语义不受影响；schema 逐字不变优先于列类型加宽（D4）。
		if float32(docRank) != float32(rank) {
			drifts = append(drifts, driftEntry(k, DriftRankMismatch, rank, docRank))
		}
	}
	for k, docRank := range expected {
		if _, ok := actual[k]; !ok {
			drifts = append(drifts, driftEntry(k, DriftMissingRow, 0, docRank))
		}
	}

	// 报告确定性排序（同参考实现）。
	sort.Slice(drifts, func(i, j int) bool {
		a, b := drifts[i], drifts[j]
		if a.SkillRef != b.SkillRef {
			return a.SkillRef < b.SkillRef
		}
		if a.Version != b.Version {
			return a.Version < b.Version
		}
		if a.NodeID != b.NodeID {
			return a.NodeID < b.NodeID
		}
		if a.Kind != b.Kind {
			return a.Kind < b.Kind
		}
		return a.Value < b.Value
	})
	return &ConsistencyReport{Drifts: drifts}, nil
}
