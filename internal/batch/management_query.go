package batch

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"time"
)

type BatchPageFilter struct {
	Status         BatchStatus
	SkillRef       string
	AfterCreatedAt time.Time
	AfterBatchID   string
	Limit          int
}

type BatchPage struct {
	Items   []*Batch
	HasMore bool
}

func (s *sqliteStore) ListBatchesPage(ctx context.Context, f BatchPageFilter) (BatchPage, error) {
	if f.Limit <= 0 {
		return BatchPage{}, fmt.Errorf("batch: page limit must be positive")
	}
	query := `SELECT batch_id, skill_ref, fingerprint, status, dry_run_rows,
		key_columns, identities, heal_budget_tokens, created_at FROM batch WHERE 1=1`
	var args []any
	if f.Status != "" {
		query += " AND status = ?"
		args = append(args, string(f.Status))
	}
	if f.SkillRef != "" {
		query += " AND skill_ref = ?"
		args = append(args, f.SkillRef)
	}
	if !f.AfterCreatedAt.IsZero() || f.AfterBatchID != "" {
		if f.AfterCreatedAt.IsZero() || f.AfterBatchID == "" {
			return BatchPage{}, fmt.Errorf("batch: cursor requires time and id")
		}
		anchor := f.AfterCreatedAt.UTC().Format(storeTimeLayout)
		query += " AND (created_at < ? OR (created_at = ? AND batch_id < ?))"
		args = append(args, anchor, anchor, f.AfterBatchID)
	}
	query += " ORDER BY created_at DESC, batch_id DESC LIMIT ?"
	args = append(args, f.Limit+1)
	rows, err := s.db.QueryContext(ctx, query, args...)
	if err != nil {
		return BatchPage{}, fmt.Errorf("batch: list page: %w", err)
	}
	defer rows.Close()
	var items []*Batch
	for rows.Next() {
		item, err := scanBatchSummary(rows)
		if err != nil {
			return BatchPage{}, err
		}
		items = append(items, item)
	}
	if err := rows.Err(); err != nil {
		return BatchPage{}, fmt.Errorf("batch: iterate page: %w", err)
	}
	hasMore := len(items) > f.Limit
	if hasMore {
		items = items[:f.Limit]
	}
	return BatchPage{Items: items, HasMore: hasMore}, nil
}

type batchScanner interface{ Scan(...any) error }

func scanBatchSummary(row batchScanner) (*Batch, error) {
	var item Batch
	var status, keyColumns, identities, createdAt string
	if err := row.Scan(&item.BatchID, &item.SkillRef, &item.Fingerprint, &status,
		&item.DryRunRows, &keyColumns, &identities, &item.HealBudgetTokens, &createdAt); err != nil {
		if err == sql.ErrNoRows {
			return nil, ErrBatchNotFound
		}
		return nil, fmt.Errorf("batch: scan summary: %w", err)
	}
	item.Status = BatchStatus(status)
	if err := json.Unmarshal([]byte(keyColumns), &item.KeyColumns); err != nil {
		return nil, err
	}
	if err := json.Unmarshal([]byte(identities), &item.Identities); err != nil {
		return nil, err
	}
	parsed, err := time.Parse(storeTimeLayout, createdAt)
	if err != nil {
		return nil, err
	}
	item.CreatedAt = parsed
	return &item, nil
}

// ListBatchesPage 只委托持久 store 的有界查询；无能力时显式 unavailable。
func (s *Service) ListBatchesPage(ctx context.Context, f BatchPageFilter) (BatchPage, error) {
	if err := s.requireRuntime(); err != nil {
		return BatchPage{}, err
	}
	paged, ok := s.store.(interface {
		ListBatchesPage(context.Context, BatchPageFilter) (BatchPage, error)
	})
	if !ok {
		return BatchPage{}, ErrListUnavailable
	}
	return paged.ListBatchesPage(ctx, f)
}
