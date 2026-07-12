// pg.go 是 Registry 的 Postgres 后端（service-mode 任务 4.1，design D4，
// spec service-mode「控制面存储演进为 Postgres（schema 不变）」，兑现
// skill-registry「存储 schema 可移植」requirement 的预留）。
//
// 架构约束（design D4 / Risks「存储后端切换正确性」）：
//   - schema 单源：MigratePostgres 逐字执行 migrate.go 共享 migrations 变量
//     的同一 DDL，绝不复制 DDL 文本——双后端表结构逐字一致由共享变量保证；
//     仅迁移记账查询的占位符按 Postgres 语法（$N）书写，记账表
//     schema_migrations 同名同构。
//   - 行为单源：各方法 SQL 以 store.go（SQLite 参考实现）为真理源逐条对应，
//     经 rebind 把 '?' 占位符依序改写为 $N；事务边界、错误包装、semver 排序
//     在 Go 层、draft 强制、GetDiff 相邻对约束等语义与参考实现一致。
//   - 上层零改动：本文件之外不出现 Postgres 专有 API；调用方只经 Registry
//     接口访问；缺省装配仍是 SQLite（OpenSQLite 与默认路径未动）。
//
// driver 选型（design Open Questions 收敛，主 agent 决策）：
// github.com/jackc/pgx/v5 的 database/sql stdlib 适配——成熟、纯 Go、MIT
// 许可；且本包只经 database/sql 标准接口使用它，不依赖 pgx 专有 API，
// driver 本身仍可替换。
//
// 已知类型差异：Postgres 的 REAL 是 float4（SQLite 的 REAL 是 8 字节浮点）。
// trust_score 经 float4 存储会损失超出约 7 位有效数字的精度——schema 逐字
// 不变优先于精度（D4，不改列类型），读回值如实返回存储精度；等值断言在
// float32 精度上进行（见 pg_test.go 的论证注释）。
package registry

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/WW-AI-Lab/Agent-RPA/pkg/skillpkg"

	_ "github.com/jackc/pgx/v5/stdlib" // Postgres driver 仅在服务化装配路径使用（design D10）
)

// rebind 把 SQLite 参考实现的 '?' 占位符依序改写为 Postgres 的 $1..$N。
// 前提：本仓库的 SQL（migrate.go DDL 与 store.go DML）不存在含 '?' 的字符串
// 字面量，故逐字符替换是安全的；若未来 SQL 引入此类字面量，须先改本函数。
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

// pgRegistry 是 Registry 的 Postgres 实现。除 SQL 占位符方言外，
// 全部行为语义与 sqliteRegistry（store.go）逐条对应。
type pgRegistry struct {
	db *sql.DB
}

var _ Registry = (*pgRegistry)(nil)

// OpenPostgres 打开 Postgres 连接并执行迁移（对称 OpenSQLite）。
// dsn 形如 postgres://user:pass@host:port/db?sslmode=...；连接凭据的
// %vault:...% 占位解引用发生在装配层，本函数只接受已解引用的 DSN（I-5 边界）。
func OpenPostgres(dsn string) (Registry, error) {
	db, err := sql.Open("pgx", dsn)
	if err != nil {
		return nil, fmt.Errorf("registry: open postgres: %w", err)
	}
	reg, err := NewPostgresOn(db)
	if err != nil {
		db.Close()
		return nil, err
	}
	return reg, nil
}

// NewPostgresOn 在既有数据库连接上构造 Registry 并确保 registry 自有迁移
// 已应用（对称 NewSQLiteOn 的共库装配入口）。Close 关闭该连接。
//
// 与 SQLite 版差异：不设 SetMaxOpenConns(1)——单连接串行化是 SQLite 内存库
// 与写锁的引擎特性补偿，Postgres 天然多连接；并发 RegisterVersion 的重复
// 版本由 skill_version 的 UNIQUE (skill_ref, version) 约束兜底（错误包装为
// insert 失败而非 ErrVersionConflict，本仓库低频写场景可接受）。
func NewPostgresOn(db *sql.DB) (Registry, error) {
	if err := MigratePostgres(db); err != nil {
		return nil, err
	}
	return &pgRegistry{db: db}, nil
}

// MigratePostgres 将 Postgres 数据库演进到最新 schema 版本，幂等可重复执行。
// DDL 逐字迭代共享 migrations 变量（单源，见文件头注释）；只有记账查询
// 因占位符方言差异以 $N 书写。
func MigratePostgres(db *sql.DB) error {
	if _, err := db.Exec(`CREATE TABLE IF NOT EXISTS schema_migrations (
		version INTEGER PRIMARY KEY
	)`); err != nil {
		return fmt.Errorf("registry: create schema_migrations: %w", err)
	}

	for _, m := range migrations {
		var n int
		if err := db.QueryRow(
			`SELECT COUNT(*) FROM schema_migrations WHERE version = $1`, m.version,
		).Scan(&n); err != nil {
			return fmt.Errorf("registry: query schema_migrations: %w", err)
		}
		if n > 0 {
			continue
		}
		if err := applyMigrationPostgres(db, m); err != nil {
			return err
		}
	}
	return nil
}

// applyMigrationPostgres 在单事务内逐字执行共享迁移单元的全部语句并记录
// 版本号：任一语句失败则整体回滚，不留半套 schema（对齐 applyMigration）。
func applyMigrationPostgres(db *sql.DB, m migration) error {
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
	if _, err := tx.Exec(`INSERT INTO schema_migrations (version) VALUES ($1)`, m.version); err != nil {
		return fmt.Errorf("registry: record migration v%d: %w", m.version, err)
	}
	return tx.Commit()
}

func (r *pgRegistry) Close() error { return r.db.Close() }

// RegisterVersion 与 store.go 参考实现逐条对应：校验 → semver/diff 门禁 →
// 同一事务写入；新版本一律 draft 入库（行状态是生命周期唯一真源）。
func (r *pgRegistry) RegisterVersion(ctx context.Context, doc []byte) (*SkillVersion, error) {
	pkg, report := skillpkg.Validate(doc)
	if !report.Valid() {
		return nil, fmt.Errorf("%w: %s", ErrValidationFailed, report.Error())
	}

	skillRef := pkg.Manifest.SkillRef
	newVersion := pkg.Manifest.Version

	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, fmt.Errorf("registry: begin: %w", err)
	}
	defer tx.Rollback()

	existing, err := pgListVersionRowsTx(ctx, tx, skillRef)
	if err != nil {
		return nil, err
	}

	var prevPkg *skillpkg.SkillPackage
	prevVersion := ""
	for _, row := range existing {
		if row.version == newVersion {
			return nil, fmt.Errorf("%w: %s@%s", ErrVersionConflict, skillRef, newVersion)
		}
		if prevVersion == "" || skillpkg.CompareVersions(row.version, prevVersion) > 0 {
			prevVersion = row.version
		}
	}

	diff := skillpkg.Diff{}
	if prevVersion != "" {
		if skillpkg.CompareVersions(newVersion, prevVersion) <= 0 {
			return nil, fmt.Errorf("%w: new %s <= current max %s", ErrVersionNotGreater, newVersion, prevVersion)
		}
		var prevDoc []byte
		for _, row := range existing {
			if row.version == prevVersion {
				prevDoc = row.document
			}
		}
		prevPkg, err = skillpkg.Parse(prevDoc)
		if err != nil {
			return nil, fmt.Errorf("registry: parse stored version %s@%s: %w", skillRef, prevVersion, err)
		}
		diff = skillpkg.ComputeDiff(prevPkg, pkg)
		if err := skillpkg.CheckVersionIncrement(prevPkg, pkg, diff); err != nil {
			return nil, fmt.Errorf("%w: %v", ErrSemverViolation, err)
		}
	}

	diffJSON, err := json.Marshal(diff)
	if err != nil {
		return nil, fmt.Errorf("registry: marshal diff: %w", err)
	}

	if _, err := tx.ExecContext(ctx, rebind(
		`INSERT INTO skill (skill_ref, site) VALUES (?, ?)
		 ON CONFLICT (skill_ref) DO UPDATE SET site = excluded.site`),
		skillRef, pkg.Manifest.Site); err != nil {
		return nil, fmt.Errorf("registry: upsert skill: %w", err)
	}

	if _, err := tx.ExecContext(ctx, rebind(
		`INSERT INTO skill_version (skill_ref, version, status, diff_from_prev, document)
		 VALUES (?, ?, ?, ?, ?)`),
		skillRef, newVersion, string(skillpkg.StatusDraft), string(diffJSON), string(doc)); err != nil {
		return nil, fmt.Errorf("registry: insert version: %w", err)
	}

	if err := tx.Commit(); err != nil {
		return nil, fmt.Errorf("registry: commit: %w", err)
	}

	return &SkillVersion{
		SkillRef:     skillRef,
		Version:      newVersion,
		Status:       skillpkg.StatusDraft,
		DiffFromPrev: diff,
		Document:     doc,
	}, nil
}

func (r *pgRegistry) GetSkill(ctx context.Context, skillRef string) (*Skill, error) {
	var s Skill
	err := r.db.QueryRowContext(ctx, rebind(
		`SELECT skill_ref, site, trust_score FROM skill WHERE skill_ref = ?`), skillRef).
		Scan(&s.SkillRef, &s.Site, &s.TrustScore)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, fmt.Errorf("%w: %s", ErrSkillNotFound, skillRef)
	}
	if err != nil {
		return nil, fmt.Errorf("registry: get skill: %w", err)
	}
	return &s, nil
}

// ListSkills 与参考实现一致：published 版本引用在 Go 层按 semver 取最大
// （版本号是 TEXT，SQL MAX 的字典序对 "1.10.0" 类版本会取错）。
func (r *pgRegistry) ListSkills(ctx context.Context, f SkillListFilter) ([]*SkillListing, error) {
	query := `SELECT s.skill_ref, s.site, s.trust_score, v.version
		 FROM skill s
		 LEFT JOIN skill_version v ON v.skill_ref = s.skill_ref AND v.status = ?`
	args := []any{string(skillpkg.StatusPublished)}
	if f.Site != "" {
		query += ` WHERE s.site = ?`
		args = append(args, f.Site)
	}
	rows, err := r.db.QueryContext(ctx, rebind(query), args...)
	if err != nil {
		return nil, fmt.Errorf("registry: list skills: %w", err)
	}
	defer rows.Close()

	byRef := map[string]*SkillListing{}
	var order []string
	for rows.Next() {
		var (
			entry   SkillListing
			version sql.NullString
		)
		if err := rows.Scan(&entry.SkillRef, &entry.Site, &entry.TrustScore, &version); err != nil {
			return nil, fmt.Errorf("registry: scan skill listing: %w", err)
		}
		existing, ok := byRef[entry.SkillRef]
		if !ok {
			byRef[entry.SkillRef] = &entry
			order = append(order, entry.SkillRef)
			existing = &entry
		}
		if version.Valid &&
			(existing.PublishedVersion == "" ||
				skillpkg.CompareVersions(version.String, existing.PublishedVersion) > 0) {
			existing.PublishedVersion = version.String
		}
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("registry: list skills: %w", err)
	}

	sort.Strings(order)
	out := make([]*SkillListing, 0, len(order))
	for _, ref := range order {
		entry := byRef[ref]
		if f.PublishedOnly && entry.PublishedVersion == "" {
			continue
		}
		out = append(out, entry)
	}
	return out, nil
}

func (r *pgRegistry) GetVersion(ctx context.Context, skillRef, version string) (*SkillVersion, error) {
	var (
		status             string
		diffJSON           string
		document           string
		evidenceRunRef     sql.NullString
		evidenceAssertions sql.NullInt64
		evidenceSummary    sql.NullString
		evidenceRecordedAt sql.NullString
	)
	err := r.db.QueryRowContext(ctx, rebind(
		`SELECT status, diff_from_prev, document,
		        evidence_run_ref, evidence_all_assertions, evidence_summary, evidence_recorded_at
		 FROM skill_version
		 WHERE skill_ref = ? AND version = ?`), skillRef, version).
		Scan(&status, &diffJSON, &document, &evidenceRunRef, &evidenceAssertions, &evidenceSummary, &evidenceRecordedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, fmt.Errorf("%w: %s@%s", ErrVersionNotFound, skillRef, version)
	}
	if err != nil {
		return nil, fmt.Errorf("registry: get version: %w", err)
	}

	var diff skillpkg.Diff
	if err := json.Unmarshal([]byte(diffJSON), &diff); err != nil {
		return nil, fmt.Errorf("registry: unmarshal stored diff %s@%s: %w", skillRef, version, err)
	}
	evidence, err := pgEvidenceSummary(evidenceRunRef, evidenceAssertions, evidenceSummary, evidenceRecordedAt)
	if err != nil {
		return nil, fmt.Errorf("registry: decode stored evidence %s@%s: %w", skillRef, version, err)
	}
	return &SkillVersion{
		SkillRef:     skillRef,
		Version:      version,
		Status:       skillpkg.Status(status),
		DiffFromPrev: diff,
		Document:     []byte(document),
		Evidence:     evidence,
	}, nil
}

func (r *pgRegistry) ListVersions(ctx context.Context, skillRef string) ([]*SkillVersion, error) {
	rows, err := r.db.QueryContext(ctx, rebind(
		`SELECT version, status, diff_from_prev, document,
		        evidence_run_ref, evidence_all_assertions, evidence_summary, evidence_recorded_at
		 FROM skill_version
		 WHERE skill_ref = ?`), skillRef)
	if err != nil {
		return nil, fmt.Errorf("registry: list versions: %w", err)
	}
	defer rows.Close()

	var out []*SkillVersion
	for rows.Next() {
		var (
			version            string
			status             string
			diffJSON           string
			document           string
			evidenceRunRef     sql.NullString
			evidenceAssertions sql.NullInt64
			evidenceSummary    sql.NullString
			evidenceRecordedAt sql.NullString
		)
		if err := rows.Scan(
			&version, &status, &diffJSON, &document,
			&evidenceRunRef, &evidenceAssertions, &evidenceSummary, &evidenceRecordedAt,
		); err != nil {
			return nil, fmt.Errorf("registry: scan version: %w", err)
		}
		var diff skillpkg.Diff
		if err := json.Unmarshal([]byte(diffJSON), &diff); err != nil {
			return nil, fmt.Errorf("registry: unmarshal stored diff %s@%s: %w", skillRef, version, err)
		}
		evidence, err := pgEvidenceSummary(evidenceRunRef, evidenceAssertions, evidenceSummary, evidenceRecordedAt)
		if err != nil {
			return nil, fmt.Errorf("registry: decode stored evidence %s@%s: %w", skillRef, version, err)
		}
		out = append(out, &SkillVersion{
			SkillRef:     skillRef,
			Version:      version,
			Status:       skillpkg.Status(status),
			DiffFromPrev: diff,
			Document:     []byte(document),
			Evidence:     evidence,
		})
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("registry: list versions: %w", err)
	}
	if len(out) == 0 {
		return nil, fmt.Errorf("%w: %s", ErrSkillNotFound, skillRef)
	}
	// semver 升序排序放 Go 层（与参考实现一致的可移植取舍）。
	sort.Slice(out, func(i, j int) bool {
		return skillpkg.CompareVersions(out[i].Version, out[j].Version) < 0
	})
	return out, nil
}

// pgEvidenceSummary 将四个 nullable portable columns 还原为只读 evidence。
// 旧 v1 行四列全 NULL 时返回 absent；部分 NULL 代表损坏的原子写事实，必须
// 显式报错，不能按 published 状态合成凭据。
func pgEvidenceSummary(
	runRef sql.NullString,
	allAssertions sql.NullInt64,
	summary sql.NullString,
	recordedAt sql.NullString,
) (*ShadowReplayEvidenceSummary, error) {
	valid := 0
	for _, present := range []bool{runRef.Valid, allAssertions.Valid, summary.Valid, recordedAt.Valid} {
		if present {
			valid++
		}
	}
	if valid == 0 {
		return nil, nil
	}
	if valid != 4 {
		return nil, errors.New("incomplete evidence columns")
	}
	if runRef.String == "" || allAssertions.Int64 != 1 || summary.String != "ALL_ASSERTIONS_PASSED" {
		return nil, errors.New("invalid persisted evidence summary")
	}
	recorded, err := time.Parse(time.RFC3339Nano, recordedAt.String)
	if err != nil {
		return nil, fmt.Errorf("invalid evidence_recorded_at: %w", err)
	}
	return &ShadowReplayEvidenceSummary{
		RunRef:        runRef.String,
		AllAssertions: true,
		Summary:       summary.String,
		RecordedAt:    recorded.UTC(),
	}, nil
}

// GetDiff 仅支持相邻版本对（与参考实现同语义）：toVersion 的直接前驱
// 必须是 fromVersion，跨版本 diff 不在存储层伪造。
func (r *pgRegistry) GetDiff(ctx context.Context, skillRef, fromVersion, toVersion string) (*skillpkg.Diff, error) {
	versions, err := r.ListVersions(ctx, skillRef)
	if err != nil {
		return nil, err
	}

	var target *SkillVersion
	prev := ""
	for _, v := range versions {
		if v.Version == toVersion {
			target = v
			break
		}
		prev = v.Version // 升序遍历：到达 toVersion 时 prev 即其直接前驱
	}
	if target == nil {
		return nil, fmt.Errorf("%w: %s@%s", ErrVersionNotFound, skillRef, toVersion)
	}
	if prev != fromVersion {
		return nil, fmt.Errorf(
			"registry: diff only supported for adjacent version pairs: direct predecessor of %s is %q, not %q",
			toVersion, prev, fromVersion)
	}
	diff := target.DiffFromPrev
	return &diff, nil
}

func (r *pgRegistry) TransitionStatus(ctx context.Context, skillRef, version string, to skillpkg.Status, evidence *ShadowReplayEvidence) error {
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("registry: begin: %w", err)
	}
	defer tx.Rollback()

	var current string
	err = tx.QueryRowContext(ctx, rebind(
		`SELECT status FROM skill_version WHERE skill_ref = ? AND version = ?`),
		skillRef, version).Scan(&current)
	if errors.Is(err, sql.ErrNoRows) {
		return fmt.Errorf("%w: %s@%s", ErrVersionNotFound, skillRef, version)
	}
	if err != nil {
		return fmt.Errorf("registry: get status: %w", err)
	}

	// 状态机门禁单源在 statemachine.go，双后端共享同一 checkTransition。
	if err := checkTransition(skillpkg.Status(current), to, evidence); err != nil {
		return err
	}

	var res sql.Result
	if skillpkg.Status(current) == skillpkg.StatusTrialing && to == skillpkg.StatusPublished {
		// 发布状态与最小 evidence 在同一条条件 UPDATE 中原子写入；调用方
		// Summary 可能含自由文本，绝不持久化（I-5），只写稳定安全码。
		res, err = tx.ExecContext(ctx, rebind(
			`UPDATE skill_version
			 SET status = ?, evidence_run_ref = ?, evidence_all_assertions = ?,
			     evidence_summary = ?, evidence_recorded_at = ?
			 WHERE skill_ref = ? AND version = ? AND status = ?`),
			string(to), evidence.RunRef, 1, "ALL_ASSERTIONS_PASSED",
			time.Now().UTC().Format(time.RFC3339Nano), skillRef, version, current)
	} else {
		// 其它迁移只改 status，保留既有 evidence（published→deprecated）。
		res, err = tx.ExecContext(ctx, rebind(
			`UPDATE skill_version SET status = ?
			 WHERE skill_ref = ? AND version = ? AND status = ?`),
			string(to), skillRef, version, current)
	}
	if err != nil {
		return fmt.Errorf("registry: update status: %w", err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return fmt.Errorf("registry: update status rows affected: %w", err)
	}
	if n != 1 {
		return fmt.Errorf("%w: concurrent status change from %s while transitioning to %s", ErrIllegalTransition, current, to)
	}
	return tx.Commit()
}

func (r *pgRegistry) GetTrustScore(ctx context.Context, skillRef string) (float64, error) {
	s, err := r.GetSkill(ctx, skillRef)
	if err != nil {
		return 0, err
	}
	return s.TrustScore, nil
}

func (r *pgRegistry) SetTrustScore(ctx context.Context, skillRef string, score float64) error {
	if score < 0 || score > 1 {
		return fmt.Errorf("%w: %v", ErrTrustScoreRange, score)
	}
	res, err := r.db.ExecContext(ctx, rebind(
		`UPDATE skill SET trust_score = ? WHERE skill_ref = ?`), score, skillRef)
	if err != nil {
		return fmt.Errorf("registry: set trust_score: %w", err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return fmt.Errorf("registry: set trust_score: %w", err)
	}
	if n == 0 {
		return fmt.Errorf("%w: %s", ErrSkillNotFound, skillRef)
	}
	return nil
}

func (r *pgRegistry) PutSiteMemory(ctx context.Context, mem SiteMemory) error {
	_, err := r.db.ExecContext(ctx, rebind(
		`INSERT INTO site_memory (domain, best_tier, best_identity) VALUES (?, ?, ?)
		 ON CONFLICT (domain) DO UPDATE SET best_tier = excluded.best_tier, best_identity = excluded.best_identity`),
		mem.Domain, mem.BestTier, mem.BestIdentity)
	if err != nil {
		return fmt.Errorf("registry: put site memory: %w", err)
	}
	return nil
}

func (r *pgRegistry) GetSiteMemory(ctx context.Context, domain string) (*SiteMemory, error) {
	var m SiteMemory
	err := r.db.QueryRowContext(ctx, rebind(
		`SELECT domain, best_tier, best_identity FROM site_memory WHERE domain = ?`), domain).
		Scan(&m.Domain, &m.BestTier, &m.BestIdentity)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, fmt.Errorf("%w: %s", ErrSiteMemoryNotFound, domain)
	}
	if err != nil {
		return nil, fmt.Errorf("registry: get site memory: %w", err)
	}
	return &m, nil
}

func (r *pgRegistry) GetSiteMemoryForSkill(ctx context.Context, skillRef string) (*SiteMemory, error) {
	s, err := r.GetSkill(ctx, skillRef)
	if err != nil {
		return nil, err
	}
	return r.GetSiteMemory(ctx, s.Site)
}

// pgListVersionRowsTx 是事务内读取版本行的 Postgres 版（RegisterVersion 找
// 前驱用），SQL 与 listVersionRowsTx 同源、仅占位符方言不同。
func pgListVersionRowsTx(ctx context.Context, tx *sql.Tx, skillRef string) ([]versionRow, error) {
	rows, err := tx.QueryContext(ctx, rebind(
		`SELECT version, document FROM skill_version WHERE skill_ref = ?`), skillRef)
	if err != nil {
		return nil, fmt.Errorf("registry: list versions in tx: %w", err)
	}
	defer rows.Close()

	var out []versionRow
	for rows.Next() {
		var v versionRow
		var doc string
		if err := rows.Scan(&v.version, &doc); err != nil {
			return nil, fmt.Errorf("registry: scan version in tx: %w", err)
		}
		v.document = []byte(doc)
		out = append(out, v)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("registry: list versions in tx: %w", err)
	}
	return out, nil
}
