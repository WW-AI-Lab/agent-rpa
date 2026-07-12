package registry

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"time"

	"github.com/WW-AI-Lab/Agent-RPA/pkg/skillpkg"

	_ "modernc.org/sqlite" // 纯 Go 驱动（design：避免 CGO 破坏单二进制交叉编译）
)

// sqliteRegistry 是 Registry 的 SQLite 参考实现（任务 4.3）。
// 调用方只经 Registry 接口访问（spec：存储 schema 可移植），
// 本文件之外不出现 SQLite 专有 API。
type sqliteRegistry struct {
	db *sql.DB
}

var _ Registry = (*sqliteRegistry)(nil)

// OpenSQLite 打开（或创建）SQLite 库并执行迁移。
// 内存库可用 ":memory:" 或 "file::memory:?cache=shared"。
func OpenSQLite(dsn string) (Registry, error) {
	db, err := OpenSQLiteDB(dsn)
	if err != nil {
		return nil, err
	}
	reg, err := NewSQLiteOn(db)
	if err != nil {
		db.Close()
		return nil, err
	}
	return reg, nil
}

// OpenSQLiteDB 打开裸 SQLite 连接供治理组件共库装配（orchestration-governance
// design D13：runmodel/policy/vault/observability 复用 skill-registry 同一
// 数据库，各经自有版本化迁移入驻）。连接生命周期归调用方。
func OpenSQLiteDB(dsn string) (*sql.DB, error) {
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, fmt.Errorf("registry: open sqlite: %w", err)
	}
	// 单连接串行化：既规避内存库"每连接一个库"的陷阱，
	// 也让写事务天然互斥（本场景低频写，无性能顾虑）。
	db.SetMaxOpenConns(1)
	return db, nil
}

// NewSQLiteOn 在既有数据库连接上构造 Registry 并确保 registry 自有迁移已应用
// （共库装配入口，Registry 接口不变）。Close 关闭该连接——共库装配时 registry
// 组件最后停止，由它统一释放共享连接。
func NewSQLiteOn(db *sql.DB) (Registry, error) {
	if err := Migrate(db); err != nil {
		return nil, err
	}
	return &sqliteRegistry{db: db}, nil
}

func (r *sqliteRegistry) Close() error { return r.db.Close() }

// RegisterVersion 是唯一写入口：校验 → semver/diff 门禁 → 同一事务写入。
//
// 设计决策：新版本一律以 draft 状态入库，忽略 manifest 自带的 status——
// 数据库行状态是生命周期的唯一真源，发布必须走 TransitionStatus 的
// 状态机门禁（trialing→published 需影子回放凭据），杜绝 manifest 直接
// 写 published 绕过影子回放（守设计 D5 / 蓝图 SC2）。文档快照原样保存，
// 包内 manifest.status 仅作探索期元数据，读方以行状态为准。
func (r *sqliteRegistry) RegisterVersion(ctx context.Context, doc []byte) (*SkillVersion, error) {
	pkg, report := skillpkg.Validate(doc)
	if !report.Valid() {
		return nil, fmt.Errorf("%w: %s", ErrValidationFailed, report.Error())
	}

	skillRef := pkg.Manifest.SkillRef
	newVersion := pkg.Manifest.Version

	// 事务边界：从读现有版本到写入提交全程持事务，
	// 保证"查重/找前驱/写版本/upsert SKILL/存 diff"原子生效，失败零残留。
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, fmt.Errorf("registry: begin: %w", err)
	}
	defer tx.Rollback()

	existing, err := listVersionRowsTx(ctx, tx, skillRef)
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

	// SKILL upsert：不存在则建，site 取 manifest.site；已存在不回写
	// trust_score（信任分由 SetTrustScore 独立维护）。
	if _, err := tx.ExecContext(ctx,
		`INSERT INTO skill (skill_ref, site) VALUES (?, ?)
		 ON CONFLICT (skill_ref) DO UPDATE SET site = excluded.site`,
		skillRef, pkg.Manifest.Site); err != nil {
		return nil, fmt.Errorf("registry: upsert skill: %w", err)
	}

	if _, err := tx.ExecContext(ctx,
		`INSERT INTO skill_version (skill_ref, version, status, diff_from_prev, document)
		 VALUES (?, ?, ?, ?, ?)`,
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

func (r *sqliteRegistry) GetSkill(ctx context.Context, skillRef string) (*Skill, error) {
	var s Skill
	err := r.db.QueryRowContext(ctx,
		`SELECT skill_ref, site, trust_score FROM skill WHERE skill_ref = ?`, skillRef).
		Scan(&s.SkillRef, &s.Site, &s.TrustScore)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, fmt.Errorf("%w: %s", ErrSkillNotFound, skillRef)
	}
	if err != nil {
		return nil, fmt.Errorf("registry: get skill: %w", err)
	}
	return &s, nil
}

// ListSkills 只读枚举（mcp-agent-interface：技能清单枚举读接口）。
// published 版本引用在 Go 层按 semver 取最大：版本号是 TEXT，SQL MAX 的
// 字典序对 "1.10.0" 类版本会取错（与 ListVersions 的排序取舍一致）。
func (r *sqliteRegistry) ListSkills(ctx context.Context, f SkillListFilter) ([]*SkillListing, error) {
	query := `SELECT s.skill_ref, s.site, s.trust_score, v.version
		 FROM skill s
		 LEFT JOIN skill_version v ON v.skill_ref = s.skill_ref AND v.status = ?`
	args := []any{string(skillpkg.StatusPublished)}
	if f.Site != "" {
		query += ` WHERE s.site = ?`
		args = append(args, f.Site)
	}
	rows, err := r.db.QueryContext(ctx, query, args...)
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

func (r *sqliteRegistry) GetVersion(ctx context.Context, skillRef, version string) (*SkillVersion, error) {
	var (
		status             string
		diffJSON           string
		document           string
		evidenceRunRef     sql.NullString
		evidenceAssertions sql.NullInt64
		evidenceSummary    sql.NullString
		evidenceRecordedAt sql.NullString
	)
	err := r.db.QueryRowContext(ctx,
		`SELECT status, diff_from_prev, document,
		        evidence_run_ref, evidence_all_assertions, evidence_summary, evidence_recorded_at
		   FROM skill_version
		 WHERE skill_ref = ? AND version = ?`, skillRef, version).
		Scan(&status, &diffJSON, &document,
			&evidenceRunRef, &evidenceAssertions, &evidenceSummary, &evidenceRecordedAt)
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
	evidence, err := sqliteEvidenceSummary(
		evidenceRunRef, evidenceAssertions, evidenceSummary, evidenceRecordedAt,
	)
	if err != nil {
		return nil, fmt.Errorf("registry: scan stored evidence %s@%s: %w", skillRef, version, err)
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

func (r *sqliteRegistry) ListVersions(ctx context.Context, skillRef string) ([]*SkillVersion, error) {
	rows, err := r.db.QueryContext(ctx,
		`SELECT version, status, diff_from_prev, document,
		        evidence_run_ref, evidence_all_assertions, evidence_summary, evidence_recorded_at
		   FROM skill_version
		 WHERE skill_ref = ?`, skillRef)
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
		if err := rows.Scan(&version, &status, &diffJSON, &document,
			&evidenceRunRef, &evidenceAssertions, &evidenceSummary, &evidenceRecordedAt); err != nil {
			return nil, fmt.Errorf("registry: scan version: %w", err)
		}
		var diff skillpkg.Diff
		if err := json.Unmarshal([]byte(diffJSON), &diff); err != nil {
			return nil, fmt.Errorf("registry: unmarshal stored diff %s@%s: %w", skillRef, version, err)
		}
		evidence, err := sqliteEvidenceSummary(
			evidenceRunRef, evidenceAssertions, evidenceSummary, evidenceRecordedAt,
		)
		if err != nil {
			return nil, fmt.Errorf("registry: scan stored evidence %s@%s: %w", skillRef, version, err)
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
	// semver 升序排序放 Go 层：版本号是 TEXT，SQL 字典序对 "1.10.0" 类版本会排错。
	sort.Slice(out, func(i, j int) bool {
		return skillpkg.CompareVersions(out[i].Version, out[j].Version) < 0
	})
	return out, nil
}

func sqliteEvidenceSummary(
	runRef sql.NullString,
	allAssertions sql.NullInt64,
	summary sql.NullString,
	recordedAt sql.NullString,
) (*ShadowReplayEvidenceSummary, error) {
	if !runRef.Valid && !allAssertions.Valid && !summary.Valid && !recordedAt.Valid {
		return nil, nil
	}
	if !runRef.Valid || !allAssertions.Valid || !summary.Valid || !recordedAt.Valid {
		return nil, errors.New("incomplete evidence columns")
	}
	if runRef.String == "" || allAssertions.Int64 != 1 || summary.String != "ALL_ASSERTIONS_PASSED" {
		return nil, errors.New("invalid persisted evidence summary")
	}
	at, err := time.Parse(time.RFC3339Nano, recordedAt.String)
	if err != nil {
		return nil, fmt.Errorf("invalid evidence_recorded_at: %w", err)
	}
	return &ShadowReplayEvidenceSummary{
		RunRef:        runRef.String,
		AllAssertions: true,
		Summary:       summary.String,
		RecordedAt:    at.UTC(),
	}, nil
}

// GetDiff 仅支持相邻版本对：toVersion 的直接前驱（该技能中小于 toVersion
// 的最大版本）必须是 fromVersion——diff_from_prev 只持久化相邻对，
// 跨版本 diff 属后续 diff_skill 工具的组合语义，不在存储层伪造。
func (r *sqliteRegistry) GetDiff(ctx context.Context, skillRef, fromVersion, toVersion string) (*skillpkg.Diff, error) {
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

func (r *sqliteRegistry) TransitionStatus(ctx context.Context, skillRef, version string, to skillpkg.Status, evidence *ShadowReplayEvidence) error {
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("registry: begin: %w", err)
	}
	defer tx.Rollback()

	var current string
	err = tx.QueryRowContext(ctx,
		`SELECT status FROM skill_version WHERE skill_ref = ? AND version = ?`,
		skillRef, version).Scan(&current)
	if errors.Is(err, sql.ErrNoRows) {
		return fmt.Errorf("%w: %s@%s", ErrVersionNotFound, skillRef, version)
	}
	if err != nil {
		return fmt.Errorf("registry: get status: %w", err)
	}

	from := skillpkg.Status(current)
	if err := checkTransition(from, to, evidence); err != nil {
		return err
	}

	var res sql.Result
	if from == skillpkg.StatusTrialing && to == skillpkg.StatusPublished {
		res, err = tx.ExecContext(ctx,
			`UPDATE skill_version
			    SET status = ?,
			        evidence_run_ref = ?,
			        evidence_all_assertions = ?,
			        evidence_summary = ?,
			        evidence_recorded_at = ?
			  WHERE skill_ref = ? AND version = ? AND status = ?`,
			string(to), evidence.RunRef, 1, "ALL_ASSERTIONS_PASSED",
			time.Now().UTC().Format(time.RFC3339Nano), skillRef, version, current)
	} else {
		// 非发布迁移只更新状态，保留已附着在 published 版本上的 evidence，
		// 使其进入 deprecated 后仍可审计。
		res, err = tx.ExecContext(ctx,
			`UPDATE skill_version SET status = ?
			  WHERE skill_ref = ? AND version = ? AND status = ?`,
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
		return fmt.Errorf("%w: concurrent status change for %s@%s", ErrIllegalTransition, skillRef, version)
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("registry: commit status transition: %w", err)
	}
	return nil
}

func (r *sqliteRegistry) GetTrustScore(ctx context.Context, skillRef string) (float64, error) {
	s, err := r.GetSkill(ctx, skillRef)
	if err != nil {
		return 0, err
	}
	return s.TrustScore, nil
}

func (r *sqliteRegistry) SetTrustScore(ctx context.Context, skillRef string, score float64) error {
	if score < 0 || score > 1 {
		return fmt.Errorf("%w: %v", ErrTrustScoreRange, score)
	}
	res, err := r.db.ExecContext(ctx,
		`UPDATE skill SET trust_score = ? WHERE skill_ref = ?`, score, skillRef)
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

func (r *sqliteRegistry) PutSiteMemory(ctx context.Context, mem SiteMemory) error {
	_, err := r.db.ExecContext(ctx,
		`INSERT INTO site_memory (domain, best_tier, best_identity) VALUES (?, ?, ?)
		 ON CONFLICT (domain) DO UPDATE SET best_tier = excluded.best_tier, best_identity = excluded.best_identity`,
		mem.Domain, mem.BestTier, mem.BestIdentity)
	if err != nil {
		return fmt.Errorf("registry: put site memory: %w", err)
	}
	return nil
}

func (r *sqliteRegistry) GetSiteMemory(ctx context.Context, domain string) (*SiteMemory, error) {
	var m SiteMemory
	err := r.db.QueryRowContext(ctx,
		`SELECT domain, best_tier, best_identity FROM site_memory WHERE domain = ?`, domain).
		Scan(&m.Domain, &m.BestTier, &m.BestIdentity)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, fmt.Errorf("%w: %s", ErrSiteMemoryNotFound, domain)
	}
	if err != nil {
		return nil, fmt.Errorf("registry: get site memory: %w", err)
	}
	return &m, nil
}

func (r *sqliteRegistry) GetSiteMemoryForSkill(ctx context.Context, skillRef string) (*SiteMemory, error) {
	s, err := r.GetSkill(ctx, skillRef)
	if err != nil {
		return nil, err
	}
	return r.GetSiteMemory(ctx, s.Site)
}

// versionRow 是事务内读取的版本行（RegisterVersion 找前驱用）。
type versionRow struct {
	version  string
	document []byte
}

func listVersionRowsTx(ctx context.Context, tx *sql.Tx, skillRef string) ([]versionRow, error) {
	rows, err := tx.QueryContext(ctx,
		`SELECT version, document FROM skill_version WHERE skill_ref = ?`, skillRef)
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
