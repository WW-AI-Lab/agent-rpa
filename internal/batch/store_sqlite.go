// store_sqlite.go 是 Store 的 SQLite 参考实现（tasks 4.1，design D3）：
// 与 skill-registry / locator / run-model 复用同一 SQLite 数据库文件、
// batch 自有版本化迁移（migrate.go）。本文件之外不出现 SQLite 专有 API
// （spec「批次簿记与断点续跑」：簿记存储经 Go 接口抽象不泄漏引擎细节）。
package batch

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	_ "modernc.org/sqlite" // 纯 Go 驱动（与 registry/runmodel 一致：避免 CGO 破坏单二进制交叉编译）
)

type sqliteStore struct {
	db *sql.DB
}

var _ Store = (*sqliteStore)(nil)

// storeTimeLayout 用 RFC3339Nano 文本承载时刻：可移植、可比较（字典序 == 时序），
// 与 runmodel 同约定。
const storeTimeLayout = time.RFC3339Nano

// NewStoreOn 在既有数据库连接上构造 Store（与 registry 共库装配用，形态
// 对齐 runmodel.NewStoreOn），并确保 batch 自有迁移已应用（幂等）。
// 连接生命周期归调用方，Close 不关闭它。
func NewStoreOn(db *sql.DB) (Store, error) {
	if err := Migrate(db); err != nil {
		return nil, err
	}
	return &sqliteStore{db: db}, nil
}

// Close 为空操作：连接由调用方（daemon 装配层）统一管理，与 NewStoreOn
// 的生命周期契约一致。
func (s *sqliteStore) Close() error { return nil }

// ---- BATCH ----

func (s *sqliteStore) CreateBatch(ctx context.Context, b *Batch) error {
	if b.BatchID == "" || b.SkillRef == "" {
		return fmt.Errorf("%w: batch_id 与 skill_ref 必填", ErrInvalidRecord)
	}
	status := b.Status
	if status == "" {
		status = BatchCreated
	}
	if !validBatchStatus(status) {
		return fmt.Errorf("%w: 非法批次状态 %q", ErrInvalidRecord, status)
	}
	keyCols, err := json.Marshal(b.KeyColumns)
	if err != nil {
		return fmt.Errorf("batch: marshal key_columns: %w", err)
	}
	identities, err := json.Marshal(b.Identities)
	if err != nil {
		return fmt.Errorf("batch: marshal identities: %w", err)
	}
	_, err = s.db.ExecContext(ctx, `INSERT INTO batch
		(batch_id, skill_ref, fingerprint, status, dry_run_rows, key_columns,
		 identities, heal_budget_tokens, created_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		b.BatchID, b.SkillRef, b.Fingerprint, string(status), b.DryRunRows,
		string(keyCols), string(identities), b.HealBudgetTokens,
		b.CreatedAt.UTC().Format(storeTimeLayout))
	if err != nil {
		if isUniqueViolationErr(err) {
			return fmt.Errorf("%w: batch %s 已存在", ErrInvalidRecord, b.BatchID)
		}
		return fmt.Errorf("batch: insert batch: %w", err)
	}
	return nil
}

func (s *sqliteStore) GetBatch(ctx context.Context, batchID string) (*Batch, error) {
	row := s.db.QueryRowContext(ctx, `SELECT batch_id, skill_ref, fingerprint,
		status, dry_run_rows, key_columns, identities, heal_budget_tokens, created_at
		FROM batch WHERE batch_id = ?`, batchID)

	var (
		b                          Batch
		status                     string
		keyCols, identities, ctime string
	)
	err := row.Scan(&b.BatchID, &b.SkillRef, &b.Fingerprint, &status,
		&b.DryRunRows, &keyCols, &identities, &b.HealBudgetTokens, &ctime)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, fmt.Errorf("%w: %s", ErrBatchNotFound, batchID)
	}
	if err != nil {
		return nil, fmt.Errorf("batch: scan batch: %w", err)
	}
	b.Status = BatchStatus(status)
	if err := json.Unmarshal([]byte(keyCols), &b.KeyColumns); err != nil {
		return nil, fmt.Errorf("batch: unmarshal key_columns: %w", err)
	}
	if err := json.Unmarshal([]byte(identities), &b.Identities); err != nil {
		return nil, fmt.Errorf("batch: unmarshal identities: %w", err)
	}
	if b.CreatedAt, err = time.Parse(storeTimeLayout, ctime); err != nil {
		return nil, fmt.Errorf("batch: parse created_at %q: %w", ctime, err)
	}
	return &b, nil
}

func (s *sqliteStore) UpdateBatchStatus(ctx context.Context, batchID string, status BatchStatus) error {
	if !validBatchStatus(status) {
		return fmt.Errorf("%w: 非法批次状态 %q", ErrInvalidRecord, status)
	}
	res, err := s.db.ExecContext(ctx, `UPDATE batch SET status = ? WHERE batch_id = ?`,
		string(status), batchID)
	if err != nil {
		return fmt.Errorf("batch: update batch status: %w", err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return fmt.Errorf("batch: rows affected: %w", err)
	}
	if n == 0 {
		return fmt.Errorf("%w: %s", ErrBatchNotFound, batchID)
	}
	return nil
}

// ---- BATCH_ROW ----

// PutRows 用"先 UPDATE 后 INSERT"实现幂等 upsert：不用引擎专有的
// ON CONFLICT 语法，UPDATE 命中即覆盖、未命中即插入，整批同一事务
// （任一行失败整体回滚，导入不留半批）。
func (s *sqliteStore) PutRows(ctx context.Context, batchID string, rows []*Row) error {
	if batchID == "" {
		return fmt.Errorf("%w: batch_id 必填", ErrInvalidRecord)
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("batch: begin put rows: %w", err)
	}
	defer tx.Rollback()

	for _, r := range rows {
		if r.RowID == "" {
			return fmt.Errorf("%w: row_id 必填", ErrInvalidRecord)
		}
		status := r.Status
		if status == "" {
			status = RowPending
		}
		if !status.Valid() {
			return fmt.Errorf("%w: 非法行状态 %q", ErrInvalidRecord, status)
		}
		inputs, outputs, err := marshalRowPayload(r)
		if err != nil {
			return err
		}
		res, err := tx.ExecContext(ctx, `UPDATE batch_row SET
			line = ?, inputs = ?, outputs = ?, identity = ?, business_key = ?,
			status = ?, run_id = ?, version = ?, reason = ?, duration_ms = ?
			WHERE batch_id = ? AND row_id = ?`,
			r.Line, inputs, outputs, r.Identity, r.BusinessKey, string(status),
			r.RunID, r.Version, r.Reason, r.Duration.Milliseconds(), batchID, r.RowID)
		if err != nil {
			return fmt.Errorf("batch: upsert row %s: %w", r.RowID, err)
		}
		n, err := res.RowsAffected()
		if err != nil {
			return fmt.Errorf("batch: rows affected: %w", err)
		}
		if n > 0 {
			continue
		}
		_, err = tx.ExecContext(ctx, `INSERT INTO batch_row
			(batch_id, row_id, line, inputs, outputs, identity, business_key,
			 status, run_id, version, reason, duration_ms)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			batchID, r.RowID, r.Line, inputs, outputs, r.Identity, r.BusinessKey,
			string(status), r.RunID, r.Version, r.Reason, r.Duration.Milliseconds())
		if err != nil {
			return fmt.Errorf("batch: insert row %s: %w", r.RowID, err)
		}
	}
	return tx.Commit()
}

func (s *sqliteStore) UpdateRow(ctx context.Context, batchID string, r *Row) error {
	if r.RowID == "" {
		return fmt.Errorf("%w: row_id 必填", ErrInvalidRecord)
	}
	if !r.Status.Valid() {
		return fmt.Errorf("%w: 非法行状态 %q", ErrInvalidRecord, r.Status)
	}
	inputs, outputs, err := marshalRowPayload(r)
	if err != nil {
		return err
	}
	res, err := s.db.ExecContext(ctx, `UPDATE batch_row SET
		line = ?, inputs = ?, outputs = ?, identity = ?, business_key = ?,
		status = ?, run_id = ?, version = ?, reason = ?, duration_ms = ?
		WHERE batch_id = ? AND row_id = ?`,
		r.Line, inputs, outputs, r.Identity, r.BusinessKey, string(r.Status),
		r.RunID, r.Version, r.Reason, r.Duration.Milliseconds(), batchID, r.RowID)
	if err != nil {
		return fmt.Errorf("batch: update row %s: %w", r.RowID, err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return fmt.Errorf("batch: rows affected: %w", err)
	}
	if n == 0 {
		return fmt.Errorf("%w: %s/%s", ErrRowNotFound, batchID, r.RowID)
	}
	return nil
}

func (s *sqliteStore) GetRow(ctx context.Context, batchID, rowID string) (*Row, error) {
	row := s.db.QueryRowContext(ctx, `SELECT row_id, line, inputs, outputs,
		identity, business_key, status, run_id, version, reason, duration_ms
		FROM batch_row WHERE batch_id = ? AND row_id = ?`, batchID, rowID)
	r, err := scanBatchRow(row)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, fmt.Errorf("%w: %s/%s", ErrRowNotFound, batchID, rowID)
	}
	return r, err
}

// ListRows 按 RowID 数值序返回（RowID 契约为十进制字符串，CAST 是标准 SQL；
// 第二排序键兜底非常规取值的稳定序）。
func (s *sqliteStore) ListRows(ctx context.Context, batchID string) ([]*Row, error) {
	return s.queryRows(ctx, `SELECT row_id, line, inputs, outputs, identity,
		business_key, status, run_id, version, reason, duration_ms
		FROM batch_row WHERE batch_id = ?
		ORDER BY CAST(row_id AS INTEGER), row_id`, batchID)
}

func (s *sqliteStore) ListNonTerminalRows(ctx context.Context, batchID string) ([]*Row, error) {
	return s.queryRows(ctx, `SELECT row_id, line, inputs, outputs, identity,
		business_key, status, run_id, version, reason, duration_ms
		FROM batch_row WHERE batch_id = ? AND status IN ('pending','running')
		ORDER BY CAST(row_id AS INTEGER), row_id`, batchID)
}

func (s *sqliteStore) queryRows(ctx context.Context, query, batchID string) ([]*Row, error) {
	rows, err := s.db.QueryContext(ctx, query, batchID)
	if err != nil {
		return nil, fmt.Errorf("batch: query rows: %w", err)
	}
	defer rows.Close()

	var out []*Row
	for rows.Next() {
		r, err := scanBatchRow(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("batch: iterate rows: %w", err)
	}
	return out, nil
}

// rowScanner 抽象 *sql.Row 与 *sql.Rows 的共同 Scan 面（同 runmodel 手法）。
type rowScanner interface{ Scan(dest ...any) error }

func scanBatchRow(sc rowScanner) (*Row, error) {
	var (
		r               Row
		inputs, outputs string
		status          string
		durationMS      int64
	)
	err := sc.Scan(&r.RowID, &r.Line, &inputs, &outputs, &r.Identity,
		&r.BusinessKey, &status, &r.RunID, &r.Version, &r.Reason, &durationMS)
	if err != nil {
		return nil, err
	}
	r.Status = RowStatus(status)
	r.Duration = time.Duration(durationMS) * time.Millisecond
	if err := json.Unmarshal([]byte(inputs), &r.Inputs); err != nil {
		return nil, fmt.Errorf("batch: unmarshal inputs: %w", err)
	}
	if err := json.Unmarshal([]byte(outputs), &r.Outputs); err != nil {
		return nil, fmt.Errorf("batch: unmarshal outputs: %w", err)
	}
	return &r, nil
}

func marshalRowPayload(r *Row) (inputs, outputs string, err error) {
	in, err := json.Marshal(r.Inputs)
	if err != nil {
		return "", "", fmt.Errorf("batch: marshal inputs: %w", err)
	}
	out, err := json.Marshal(r.Outputs)
	if err != nil {
		return "", "", fmt.Errorf("batch: marshal outputs: %w", err)
	}
	return string(in), string(out), nil
}

// isUniqueViolationErr 以错误文本判定唯一约束冲突（同 runmodel 论证：
// database/sql 无跨引擎结构化约束错误，耦合封在本文件内不外泄）。
func isUniqueViolationErr(err error) bool {
	if err == nil {
		return false
	}
	msg := err.Error()
	return strings.Contains(msg, "UNIQUE constraint failed") ||
		(strings.Contains(msg, "constraint failed") && strings.Contains(msg, "unique"))
}
