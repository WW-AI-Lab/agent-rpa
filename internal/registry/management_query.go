package registry

import (
	"context"
	"database/sql"
	"fmt"

	"github.com/WW-AI-Lab/Agent-RPA/pkg/skillpkg"
)

// SkillPageFilter 是管理面有界枚举扩展。SQL/版本选择语义仍由 registry
// 拥有，webapi 只消费此窄口，不直查存储或扫描技能包文件。
type SkillPageFilter struct {
	Site          string
	Status        skillpkg.Status
	MinTrustScore *float64
	MaxTrustScore *float64
	AfterSkillRef string
	Limit         int
}

type SkillPage struct {
	Items   []*SkillListing
	HasMore bool
}

func (r *sqliteRegistry) ListSkillsPage(ctx context.Context, f SkillPageFilter) (SkillPage, error) {
	if f.Limit <= 0 {
		return SkillPage{}, fmt.Errorf("registry: skill page limit must be positive")
	}
	query := `SELECT s.skill_ref, s.site, s.trust_score FROM skill s WHERE 1=1`
	var args []any
	if f.Site != "" {
		query += " AND s.site = ?"
		args = append(args, f.Site)
	}
	if f.MinTrustScore != nil {
		query += " AND s.trust_score >= ?"
		args = append(args, *f.MinTrustScore)
	}
	if f.MaxTrustScore != nil {
		query += " AND s.trust_score <= ?"
		args = append(args, *f.MaxTrustScore)
	}
	if f.Status != "" {
		query += " AND EXISTS (SELECT 1 FROM skill_version v WHERE v.skill_ref = s.skill_ref AND v.status = ?)"
		args = append(args, string(f.Status))
	}
	if f.AfterSkillRef != "" {
		query += " AND s.skill_ref > ?"
		args = append(args, f.AfterSkillRef)
	}
	query += " ORDER BY s.skill_ref LIMIT ?"
	args = append(args, f.Limit+1)
	rows, err := r.db.QueryContext(ctx, query, args...)
	if err != nil {
		return SkillPage{}, fmt.Errorf("registry: list skills page: %w", err)
	}
	var items []*SkillListing
	for rows.Next() {
		entry := &SkillListing{}
		if err := rows.Scan(&entry.SkillRef, &entry.Site, &entry.TrustScore); err != nil {
			return SkillPage{}, fmt.Errorf("registry: scan skill page: %w", err)
		}
		items = append(items, entry)
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		return SkillPage{}, fmt.Errorf("registry: iterate skill page: %w", err)
	}
	if err := rows.Close(); err != nil {
		return SkillPage{}, fmt.Errorf("registry: close skill page: %w", err)
	}
	// SQLite 共库固定单连接；必须先关闭外层 rows 再查 published 版本，避免
	// 在同一连接上嵌套 query 自锁。
	for _, entry := range items {
		entry.PublishedVersion, err = r.latestPublishedVersion(ctx, entry.SkillRef)
		if err != nil {
			return SkillPage{}, err
		}
	}
	hasMore := len(items) > f.Limit
	if hasMore {
		items = items[:f.Limit]
	}
	return SkillPage{Items: items, HasMore: hasMore}, nil
}

func (r *sqliteRegistry) latestPublishedVersion(ctx context.Context, skillRef string) (string, error) {
	rows, err := r.db.QueryContext(ctx, `SELECT version FROM skill_version WHERE skill_ref = ? AND status = ?`, skillRef, string(skillpkg.StatusPublished))
	if err != nil {
		return "", fmt.Errorf("registry: query published versions: %w", err)
	}
	defer rows.Close()
	latest := ""
	for rows.Next() {
		var version sql.NullString
		if err := rows.Scan(&version); err != nil {
			return "", err
		}
		if version.Valid && (latest == "" || skillpkg.CompareVersions(version.String, latest) > 0) {
			latest = version.String
		}
	}
	return latest, rows.Err()
}
