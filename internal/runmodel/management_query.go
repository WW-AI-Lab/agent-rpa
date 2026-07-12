package runmodel

import (
	"context"
	"database/sql"
	"fmt"
	"strings"
	"time"
)

type EscalationPageFilter struct {
	EscalationFilter
	AfterAt    time.Time
	AfterID    string
	Limit      int
	Descending bool
}

type EscalationPage struct {
	Items   []*Escalation
	HasMore bool
}

func (s *sqliteStore) CountEscalations(ctx context.Context, f EscalationFilter) (int, error) {
	query := "SELECT COUNT(*) FROM escalation"
	conds, args := escalationConditions(f)
	if len(conds) > 0 {
		query += " WHERE " + strings.Join(conds, " AND ")
	}
	var count int
	if err := s.db.QueryRowContext(ctx, query, args...).Scan(&count); err != nil {
		return 0, fmt.Errorf("runmodel: count escalations: %w", err)
	}
	return count, nil
}

func (s *sqliteStore) ListEscalationsPage(ctx context.Context, f EscalationPageFilter) (EscalationPage, error) {
	if f.Limit <= 0 {
		return EscalationPage{}, fmt.Errorf("runmodel: escalation page limit must be positive")
	}
	query := `SELECT id, run_id, kind, reason, context_ref, at, disposition, disposed_at FROM escalation`
	conds, args := escalationConditions(f.EscalationFilter)
	if !f.AfterAt.IsZero() || f.AfterID != "" {
		if f.AfterAt.IsZero() || f.AfterID == "" {
			return EscalationPage{}, fmt.Errorf("runmodel: escalation cursor requires time and id")
		}
		comparison := ">"
		if f.Descending {
			comparison = "<"
		}
		conds = append(conds, fmt.Sprintf("(at %s ? OR (at = ? AND id %s ?))", comparison, comparison))
		anchor := f.AfterAt.UTC().Format(timeLayout)
		args = append(args, anchor, anchor, f.AfterID)
	}
	if len(conds) > 0 {
		query += " WHERE " + strings.Join(conds, " AND ")
	}
	order := "ASC"
	if f.Descending {
		order = "DESC"
	}
	query += " ORDER BY at " + order + ", id " + order + " LIMIT ?"
	args = append(args, f.Limit+1)
	rows, err := s.db.QueryContext(ctx, query, args...)
	if err != nil {
		return EscalationPage{}, fmt.Errorf("runmodel: list escalations page: %w", err)
	}
	defer rows.Close()
	var items []*Escalation
	for rows.Next() {
		var esc Escalation
		var kind, disposition, at string
		var disposedAt sql.NullString
		if err := rows.Scan(&esc.ID, &esc.RunID, &kind, &esc.Reason, &esc.ContextRef, &at, &disposition, &disposedAt); err != nil {
			return EscalationPage{}, fmt.Errorf("runmodel: scan escalation page: %w", err)
		}
		esc.Kind, esc.Disposition = EscalationKind(kind), Disposition(disposition)
		if esc.At, err = parseTime(at); err != nil {
			return EscalationPage{}, err
		}
		if disposedAt.Valid {
			value, err := parseTime(disposedAt.String)
			if err != nil {
				return EscalationPage{}, err
			}
			esc.DisposedAt = &value
		}
		items = append(items, &esc)
	}
	if err := rows.Err(); err != nil {
		return EscalationPage{}, err
	}
	hasMore := len(items) > f.Limit
	if hasMore {
		items = items[:f.Limit]
	}
	return EscalationPage{Items: items, HasMore: hasMore}, nil
}

func escalationConditions(f EscalationFilter) ([]string, []any) {
	var conds []string
	var args []any
	if f.RunID != "" {
		conds = append(conds, "run_id = ?")
		args = append(args, f.RunID)
	}
	if f.Disposition != "" {
		conds = append(conds, "disposition = ?")
		args = append(args, string(f.Disposition))
	}
	return conds, args
}
