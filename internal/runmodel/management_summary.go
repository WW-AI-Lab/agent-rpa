package runmodel

import (
	"context"
	"fmt"
	"strings"
)

// ManagementRunSummary is a bounded data-plane projection for human review.
// It remains transport-neutral; the Web adapter maps it to its own DTO.
type ManagementRunSummary struct {
	Run             *Run
	HealTokenCost   int64
	PendingApproval bool
	HasException    bool
}

type ManagementRunPage struct {
	Items   []ManagementRunSummary
	HasMore bool
}

type ManagementRunOverview struct {
	HealTokenCost int64
}

func (s *sqliteStore) RunManagementOverview(ctx context.Context, f RunFilter) (ManagementRunOverview, error) {
	query := `SELECT COALESCE(SUM(h.token_cost), 0)
		FROM heal_event h JOIN run r ON r.run_id = h.run_id`
	var conds []string
	var args []any
	if f.SkillRef != "" {
		conds = append(conds, "r.skill_ref = ?")
		args = append(args, f.SkillRef)
	}
	if f.Status != "" {
		conds = append(conds, "r.status = ?")
		args = append(args, string(f.Status))
	}
	if f.Mode != "" {
		conds = append(conds, "r.mode = ?")
		args = append(args, string(f.Mode))
	}
	if !f.Since.IsZero() {
		conds = append(conds, "r.created_at >= ?")
		args = append(args, f.Since.UTC().Format(timeLayout))
	}
	if !f.Until.IsZero() {
		conds = append(conds, "r.created_at <= ?")
		args = append(args, f.Until.UTC().Format(timeLayout))
	}
	if len(conds) > 0 {
		query += " WHERE " + strings.Join(conds, " AND ")
	}
	var result ManagementRunOverview
	if err := s.db.QueryRowContext(ctx, query, args...).Scan(&result.HealTokenCost); err != nil {
		return ManagementRunOverview{}, fmt.Errorf("runmodel: management overview: %w", err)
	}
	return result, nil
}

// ListRunManagementPage reads each requested page and its aggregate event
// indicators in one SQL statement. It intentionally does not load transition
// or event ID collections because list DTOs do not expose them.
func (s *sqliteStore) ListRunManagementPage(ctx context.Context, f RunPageFilter) (ManagementRunPage, error) {
	if f.Limit <= 0 {
		return ManagementRunPage{}, fmt.Errorf("runmodel: management page limit must be positive")
	}
	query := `SELECT r.run_id, r.mode, r.skill_ref, r.inputs, r.tier,
		r.identity_profile, r.identity_seed, r.token_cost, r.status, r.artifacts,
		r.checkpoint, r.created_at, r.updated_at,
		COALESCE((SELECT SUM(h.token_cost) FROM heal_event h WHERE h.run_id = r.run_id), 0),
		CASE WHEN EXISTS (SELECT 1 FROM escalation e WHERE e.run_id = r.run_id AND e.disposition = 'pending') THEN 1 ELSE 0 END,
		CASE WHEN EXISTS (SELECT 1 FROM heal_event h WHERE h.run_id = r.run_id AND h.outcome IN ('failed','escalated'))
			OR EXISTS (SELECT 1 FROM escalation e WHERE e.run_id = r.run_id AND e.kind = 'needs_human') THEN 1 ELSE 0 END
		FROM run r`
	var conds []string
	var args []any
	if f.SkillRef != "" {
		conds = append(conds, "r.skill_ref = ?")
		args = append(args, f.SkillRef)
	}
	if f.Status != "" {
		conds = append(conds, "r.status = ?")
		args = append(args, string(f.Status))
	}
	if f.Mode != "" {
		conds = append(conds, "r.mode = ?")
		args = append(args, string(f.Mode))
	}
	if !f.Since.IsZero() {
		conds = append(conds, "r.created_at >= ?")
		args = append(args, f.Since.UTC().Format(timeLayout))
	}
	if !f.Until.IsZero() {
		conds = append(conds, "r.created_at <= ?")
		args = append(args, f.Until.UTC().Format(timeLayout))
	}
	if !f.AfterCreatedAt.IsZero() || f.AfterRunID != "" {
		if f.AfterCreatedAt.IsZero() || f.AfterRunID == "" {
			return ManagementRunPage{}, fmt.Errorf("runmodel: management cursor requires time and run id")
		}
		comparison := ">"
		if f.Descending {
			comparison = "<"
		}
		conds = append(conds, fmt.Sprintf("(r.created_at %s ? OR (r.created_at = ? AND r.run_id %s ?))", comparison, comparison))
		anchor := f.AfterCreatedAt.UTC().Format(timeLayout)
		args = append(args, anchor, anchor, f.AfterRunID)
	}
	if len(conds) > 0 {
		query += " WHERE " + strings.Join(conds, " AND ")
	}
	order := "ASC"
	if f.Descending {
		order = "DESC"
	}
	query += " ORDER BY r.created_at " + order + ", r.run_id " + order + " LIMIT ?"
	args = append(args, f.Limit+1)

	rows, err := s.db.QueryContext(ctx, query, args...)
	if err != nil {
		return ManagementRunPage{}, fmt.Errorf("runmodel: list management page: %w", err)
	}
	defer rows.Close()
	items := make([]ManagementRunSummary, 0, f.Limit+1)
	for rows.Next() {
		var healTokens int64
		var pending, exception int
		run, err := scanRunWithTail(rows, &healTokens, &pending, &exception)
		if err != nil {
			return ManagementRunPage{}, err
		}
		items = append(items, ManagementRunSummary{Run: run, HealTokenCost: healTokens, PendingApproval: pending == 1, HasException: exception == 1})
	}
	if err := rows.Err(); err != nil {
		return ManagementRunPage{}, fmt.Errorf("runmodel: iterate management page: %w", err)
	}
	hasMore := len(items) > f.Limit
	if hasMore {
		items = items[:f.Limit]
	}
	return ManagementRunPage{Items: items, HasMore: hasMore}, nil
}

func scanRunWithTail(sc scanner, tail ...any) (*Run, error) {
	// scanRun owns the canonical thirteen Run columns. This local equivalent is
	// necessary because database/sql requires one Scan call for all columns.
	var run Run
	var mode, status, inputs, artifacts, checkpoint, createdAt, updatedAt string
	dest := []any{&run.RunID, &mode, &run.SkillRef, &inputs, &run.Tier,
		&run.Identity.Profile, &run.Identity.Seed, &run.TokenCost, &status,
		&artifacts, &checkpoint, &createdAt, &updatedAt}
	dest = append(dest, tail...)
	if err := sc.Scan(dest...); err != nil {
		return nil, err
	}
	run.Mode, run.Status = Mode(mode), Status(status)
	if err := decodeRunJSONAndTimes(&run, inputs, artifacts, checkpoint, createdAt, updatedAt); err != nil {
		return nil, err
	}
	return &run, nil
}
