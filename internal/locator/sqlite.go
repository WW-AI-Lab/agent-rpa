// sqlite.go 是 Store 的 SQLite 参考实现（任务 3.2/3.3/3.4，design D3/D5）。
// 生产代码只经 Store 接口访问，本文件之外不出现裸 SQL 与驱动 API。
package locator

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"sort"

	"github.com/WW-AI-Lab/Agent-RPA/internal/registry"
	"github.com/WW-AI-Lab/Agent-RPA/pkg/skillpkg"

	_ "modernc.org/sqlite" // 复用 registry 已引入的纯 Go 驱动，不新增依赖
)

type sqliteStore struct {
	db   *sql.DB
	docs DocumentSource
}

var _ Store = (*sqliteStore)(nil)

// OpenSQLite 以同 DSN 独立连接打开数据库并执行 locator 自有迁移（design D3
// 的连接策略选择）：与 registry 连接并存于同一数据库文件，锁竞争由
// busy_timeout + 最小事务控制（design Risks「同库双连接的 SQLite 锁竞争」）。
// 注意：内存库每连接一个独立库，双连接共库必须用文件 DSN。
func OpenSQLite(dsn string, docs DocumentSource) (Store, error) {
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, fmt.Errorf("locator: open sqlite: %w", err)
	}
	// 单连接串行化（对齐 registry）：本包写事务天然互斥且 PRAGMA 只需设一次；
	// busy_timeout 让 registry 持写锁时本包等待重试而非立即 SQLITE_BUSY。
	db.SetMaxOpenConns(1)
	if _, err := db.Exec(`PRAGMA busy_timeout = 5000`); err != nil {
		db.Close()
		return nil, fmt.Errorf("locator: set busy_timeout: %w", err)
	}

	if err := Migrate(db); err != nil {
		db.Close()
		return nil, err
	}
	return &sqliteStore{db: db, docs: docs}, nil
}

func (s *sqliteStore) Close() error { return s.db.Close() }

// indexRow 是一条索引行的内存形态（IndexVersion / RebuildIndex / CheckConsistency 共用）。
type indexRow struct {
	skillRef string
	version  string
	nodeID   string
	kind     string
	value    string
	rank     float64
}

// rowsFromDocument 从版本文档提取应入索引的行：只取交互节点的 target_locators
// （M2 范围，design Open Questions：extract 字段级 LocatorRef 与 loop.over 留 M4）。
func rowsFromDocument(sv *registry.SkillVersion) ([]indexRow, error) {
	pkg, err := skillpkg.Parse(sv.Document)
	if err != nil {
		return nil, fmt.Errorf("locator: parse document %s@%s: %w", sv.SkillRef, sv.Version, err)
	}
	var rows []indexRow
	for nodeID, node := range pkg.ActionGraph.Nodes {
		if !skillpkg.InteractiveNodeTypes[node.Type] {
			continue
		}
		for _, loc := range node.TargetLocators {
			rows = append(rows, indexRow{
				skillRef: sv.SkillRef,
				version:  sv.Version,
				nodeID:   nodeID,
				kind:     string(loc.Kind),
				value:    loc.Value,
				rank:     loc.Rank,
			})
		}
	}
	return rows, nil
}

func insertIndexRows(ctx context.Context, tx *sql.Tx, rows []indexRow) error {
	for _, r := range rows {
		if _, err := tx.ExecContext(ctx,
			`INSERT INTO locator_index (skill_ref, version, node_id, kind, value, rank)
			 VALUES (?, ?, ?, ?, ?, ?)`,
			r.skillRef, r.version, r.nodeID, r.kind, r.value, r.rank); err != nil {
			return fmt.Errorf("locator: insert index row %s@%s/%s: %w", r.skillRef, r.version, r.nodeID, err)
		}
	}
	return nil
}

func (s *sqliteStore) IndexVersion(ctx context.Context, skillRef, version string) error {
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

	// 先整体删除该 (skill_ref, version) 的旧行再插入：重索引即全量替换，
	// 重复调用幂等且不会因 UNIQUE 冲突半途失败。
	if _, err := tx.ExecContext(ctx,
		`DELETE FROM locator_index WHERE skill_ref = ? AND version = ?`,
		skillRef, version); err != nil {
		return fmt.Errorf("locator: clear old index rows %s@%s: %w", skillRef, version, err)
	}
	if err := insertIndexRows(ctx, tx, rows); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("locator: commit index version: %w", err)
	}
	return nil
}

func (s *sqliteStore) FindUsages(ctx context.Context, kind skillpkg.LocatorKind, value string) ([]Usage, error) {
	rows, err := s.db.QueryContext(ctx,
		`SELECT skill_ref, version, node_id FROM locator_index
		 WHERE kind = ? AND value = ?
		 ORDER BY skill_ref, version, node_id`, string(kind), value)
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

func (s *sqliteStore) ListNodeLocators(ctx context.Context, skillRef, nodeID string) ([]IndexedLocator, error) {
	// join 条件不含 version：统计身份是跨版本运行事实（stats.go 契约），
	// 同一 (kind, value) 的多版本索引行共享同一份窗口统计。
	rows, err := s.db.QueryContext(ctx,
		`SELECT i.version, i.kind, i.value, i.rank, COALESCE(st.window, '')
		 FROM locator_index i
		 LEFT JOIN locator_stats st
		   ON st.skill_ref = i.skill_ref AND st.node_id = i.node_id
		  AND st.kind = i.kind AND st.value = i.value
		 WHERE i.skill_ref = ? AND i.node_id = ?
		 ORDER BY i.version, i.rank DESC, i.kind, i.value`, skillRef, nodeID)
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
		// 无统计行时 encoded 为空串，Snapshot 即零计数（spec：无统计时计数为零）。
		l.Stats = DecodeWindow(encoded).Snapshot()
		out = append(out, l)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("locator: list node locators: %w", err)
	}
	return out, nil
}

func (s *sqliteStore) RecordHit(ctx context.Context, id LocatorIdentity) error {
	return s.record(ctx, id, true)
}

func (s *sqliteStore) RecordMiss(ctx context.Context, id LocatorIdentity) error {
	return s.record(ctx, id, false)
}

// record 是统计馈入的最小事务（design Risks：锁竞争控制）：
// 读现有窗口 → 内存滚动（滚动/淘汰语义单源在 stats.go）→ 回写。
// 任何失败 wrap 后返回（接口约定错误可忽略），绝不 panic。
func (s *sqliteStore) record(ctx context.Context, id LocatorIdentity, hit bool) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("locator: begin record: %w", err)
	}
	defer tx.Rollback()

	var encoded string
	err = tx.QueryRowContext(ctx,
		`SELECT window FROM locator_stats
		 WHERE skill_ref = ? AND node_id = ? AND kind = ? AND value = ?`,
		id.SkillRef, id.NodeID, string(id.Kind), id.Value).Scan(&encoded)
	if errors.Is(err, sql.ErrNoRows) {
		encoded = ""
	} else if err != nil {
		return fmt.Errorf("locator: read window: %w", err)
	}

	w := DecodeWindow(encoded)
	w.Push(hit)

	// ON CONFLICT ... DO UPDATE 是 SQLite/Postgres 通用语法（可移植约束）。
	if _, err := tx.ExecContext(ctx,
		`INSERT INTO locator_stats (skill_ref, node_id, kind, value, window)
		 VALUES (?, ?, ?, ?, ?)
		 ON CONFLICT (skill_ref, node_id, kind, value) DO UPDATE SET window = excluded.window`,
		id.SkillRef, id.NodeID, string(id.Kind), id.Value, EncodeWindow(w)); err != nil {
		return fmt.Errorf("locator: write window: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("locator: commit record: %w", err)
	}
	return nil
}

// listSkillRefs 枚举注册表中全部 skill_ref。直读 registry 的 skill 表是一次
// 显式论证过的边界例外：Registry 接口没有 ListSkills，且 design D3 明文禁止
// 为此扩接口（扩它需要 skill-registry spec 的 MODIFIED delta，并把定位器语义
// 泄漏进注册表职责）；同库选址（design D3）的直接收益正是允许这种只读枚举。
// 边界底线不变：技能包文档本身仍 MUST 经 DocumentSource 读取，
// 绝不直读 skill_version 表——本查询只取主键列表，不消费任何文档语义。
func (s *sqliteStore) listSkillRefs(ctx context.Context) ([]string, error) {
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

// expectedIndexRows 按「枚举 skill → ListVersions → 解析文档」计算索引的
// 期望行集，是 RebuildIndex 与 CheckConsistency 的共同真理源读取路径——
// 两者共享同一路径保证"校验判定漂移 ⇔ 重建能恢复"语义一致。
func (s *sqliteStore) expectedIndexRows(ctx context.Context) ([]indexRow, error) {
	refs, err := s.listSkillRefs(ctx)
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

func (s *sqliteStore) RebuildIndex(ctx context.Context) error {
	all, err := s.expectedIndexRows(ctx)
	if err != nil {
		return err
	}

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("locator: begin rebuild: %w", err)
	}
	defer tx.Rollback()

	// 全量重建只清 locator_index：统计是不可再生的运行事实，
	// 重建 MUST NOT 触碰 locator_stats（spec「重建保留统计」，design D5）。
	if _, err := tx.ExecContext(ctx, `DELETE FROM locator_index`); err != nil {
		return fmt.Errorf("locator: clear index: %w", err)
	}
	if err := insertIndexRows(ctx, tx, all); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("locator: commit rebuild: %w", err)
	}
	return nil
}

// rowKey 是索引行的身份（rank 之外的全部列），一致性比对的 map 键。
type rowKey struct {
	skillRef, version, nodeID, kind, value string
}

func (s *sqliteStore) CheckConsistency(ctx context.Context) (*ConsistencyReport, error) {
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
		if docRank != rank {
			drifts = append(drifts, driftEntry(k, DriftRankMismatch, rank, docRank))
		}
	}
	for k, docRank := range expected {
		if _, ok := actual[k]; !ok {
			drifts = append(drifts, driftEntry(k, DriftMissingRow, 0, docRank))
		}
	}

	// map 遍历序随机，按身份排序保证报告确定性（可审计、可比对）。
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

func driftEntry(k rowKey, reason DriftReason, indexRank, docRank float64) DriftEntry {
	return DriftEntry{
		SkillRef:     k.skillRef,
		Version:      k.version,
		NodeID:       k.nodeID,
		Kind:         skillpkg.LocatorKind(k.kind),
		Value:        k.value,
		IndexRank:    indexRank,
		DocumentRank: docRank,
		Reason:       reason,
	}
}
