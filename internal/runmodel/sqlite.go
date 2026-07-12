package runmodel

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	_ "modernc.org/sqlite" // 纯 Go 驱动（与 registry 一致：避免 CGO 破坏单二进制交叉编译）
)

// sqliteStore 是 Store 的 SQLite 参考实现（tasks 1.3/1.4/1.5）。
// 本文件之外不出现 SQLite 专有 API（spec「存储经接口访问不泄漏引擎细节」）。
type sqliteStore struct {
	db *sql.DB
}

var _ Store = (*sqliteStore)(nil)

// timeLayout 用 RFC3339Nano 文本承载时刻：可移植、可比较（字典序 == 时序）。
const timeLayout = time.RFC3339Nano

// OpenSQLite 打开（或创建）SQLite 库并执行 run-model 自有迁移。
// 与 skill-registry 复用同一数据库文件（design D13）；内存库可用 ":memory:"。
func OpenSQLite(dsn string) (Store, error) {
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, fmt.Errorf("runmodel: open sqlite: %w", err)
	}
	// 单连接串行化：规避内存库"每连接一个库"陷阱，写事务天然互斥（低频写）。
	db.SetMaxOpenConns(1)

	if err := Migrate(db); err != nil {
		db.Close()
		return nil, err
	}
	return &sqliteStore{db: db}, nil
}

// NewStoreOn 在既有数据库连接上构造 Store（与 registry 共库装配用），
// 并确保 run-model 自有迁移已应用。连接生命周期归调用方，Close 不关闭它。
func NewStoreOn(db *sql.DB) (Store, error) {
	if err := Migrate(db); err != nil {
		return nil, err
	}
	return &sqliteStore{db: db}, nil
}

func (s *sqliteStore) Close() error { return s.db.Close() }

// ---- Run ----

func (s *sqliteStore) CreateRun(ctx context.Context, run *Run) error {
	if run.RunID == "" || !run.Mode.Valid() {
		return fmt.Errorf("%w: run_id 与合法 mode 必填", ErrInvalidRecord)
	}
	inputs, err := json.Marshal(run.Inputs)
	if err != nil {
		return fmt.Errorf("runmodel: marshal inputs: %w", err)
	}
	artifacts, err := json.Marshal(run.Artifacts)
	if err != nil {
		return fmt.Errorf("runmodel: marshal artifacts: %w", err)
	}
	cp, err := marshalCheckpoint(run.Checkpoint)
	if err != nil {
		return err
	}

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("runmodel: begin: %w", err)
	}
	defer tx.Rollback()

	_, err = tx.ExecContext(ctx, `INSERT INTO run
		(run_id, mode, skill_ref, inputs, tier, identity_profile, identity_seed,
		 token_cost, status, artifacts, checkpoint, created_at, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		run.RunID, string(run.Mode), run.SkillRef, string(inputs), run.Tier,
		run.Identity.Profile, run.Identity.Seed, run.TokenCost, string(run.Status),
		string(artifacts), cp, run.CreatedAt.UTC().Format(timeLayout),
		run.UpdatedAt.UTC().Format(timeLayout))
	if err != nil {
		if isUniqueViolation(err) {
			return fmt.Errorf("%w: %s", ErrRunExists, run.RunID)
		}
		return fmt.Errorf("runmodel: insert run: %w", err)
	}
	if err := replaceTransitionsTx(ctx, tx, run.RunID, run.Transitions); err != nil {
		return err
	}
	return tx.Commit()
}

func (s *sqliteStore) UpdateRun(ctx context.Context, run *Run) error {
	inputs, err := json.Marshal(run.Inputs)
	if err != nil {
		return fmt.Errorf("runmodel: marshal inputs: %w", err)
	}
	artifacts, err := json.Marshal(run.Artifacts)
	if err != nil {
		return fmt.Errorf("runmodel: marshal artifacts: %w", err)
	}
	cp, err := marshalCheckpoint(run.Checkpoint)
	if err != nil {
		return err
	}

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("runmodel: begin: %w", err)
	}
	defer tx.Rollback()

	res, err := tx.ExecContext(ctx, `UPDATE run SET
		mode = ?, skill_ref = ?, inputs = ?, tier = ?, identity_profile = ?,
		identity_seed = ?, token_cost = ?, status = ?, artifacts = ?, checkpoint = ?,
		updated_at = ? WHERE run_id = ?`,
		string(run.Mode), run.SkillRef, string(inputs), run.Tier,
		run.Identity.Profile, run.Identity.Seed, run.TokenCost, string(run.Status),
		string(artifacts), cp, run.UpdatedAt.UTC().Format(timeLayout), run.RunID)
	if err != nil {
		return fmt.Errorf("runmodel: update run: %w", err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return fmt.Errorf("runmodel: rows affected: %w", err)
	}
	if n == 0 {
		return fmt.Errorf("%w: %s", ErrRunNotFound, run.RunID)
	}
	if err := replaceTransitionsTx(ctx, tx, run.RunID, run.Transitions); err != nil {
		return err
	}
	return tx.Commit()
}

// replaceTransitionsTx 以"删全量重写"同步迁移史：迁移史条数少（状态机深度
// 有限），全量重写比增量对账简单且幂等。
func replaceTransitionsTx(ctx context.Context, tx *sql.Tx, runID string, ts []Transition) error {
	if _, err := tx.ExecContext(ctx, `DELETE FROM run_transition WHERE run_id = ?`, runID); err != nil {
		return fmt.Errorf("runmodel: clear transitions: %w", err)
	}
	for i, t := range ts {
		_, err := tx.ExecContext(ctx, `INSERT INTO run_transition
			(run_id, seq, from_status, to_status, reason, at) VALUES (?, ?, ?, ?, ?, ?)`,
			runID, i, string(t.From), string(t.To), t.Reason, t.At.UTC().Format(timeLayout))
		if err != nil {
			return fmt.Errorf("runmodel: insert transition: %w", err)
		}
	}
	return nil
}

func (s *sqliteStore) GetRun(ctx context.Context, runID string) (*Run, error) {
	row := s.db.QueryRowContext(ctx, `SELECT run_id, mode, skill_ref, inputs, tier,
		identity_profile, identity_seed, token_cost, status, artifacts, checkpoint,
		created_at, updated_at FROM run WHERE run_id = ?`, runID)
	run, err := scanRun(row)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, fmt.Errorf("%w: %s", ErrRunNotFound, runID)
	}
	if err != nil {
		return nil, err
	}
	if err := s.loadRunRefs(ctx, run); err != nil {
		return nil, err
	}
	return run, nil
}

// loadRunRefs 装载迁移史与事件引用集合（HealEvents/Escalations 只存 ID 引用，
// 实体本体按 run_id 另查）。
func (s *sqliteStore) loadRunRefs(ctx context.Context, run *Run) error {
	rows, err := s.db.QueryContext(ctx, `SELECT from_status, to_status, reason, at
		FROM run_transition WHERE run_id = ? ORDER BY seq`, run.RunID)
	if err != nil {
		return fmt.Errorf("runmodel: query transitions: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var from, to, reason, at string
		if err := rows.Scan(&from, &to, &reason, &at); err != nil {
			return fmt.Errorf("runmodel: scan transition: %w", err)
		}
		t, err := parseTime(at)
		if err != nil {
			return err
		}
		run.Transitions = append(run.Transitions, Transition{
			From: Status(from), To: Status(to), Reason: reason, At: t,
		})
	}
	if err := rows.Err(); err != nil {
		return fmt.Errorf("runmodel: iterate transitions: %w", err)
	}

	run.HealEvents, err = s.idsByRun(ctx, `SELECT id FROM heal_event WHERE run_id = ? ORDER BY at`, run.RunID)
	if err != nil {
		return err
	}
	run.Escalations, err = s.idsByRun(ctx, `SELECT id FROM escalation WHERE run_id = ? ORDER BY at`, run.RunID)
	return err
}

func (s *sqliteStore) idsByRun(ctx context.Context, query, runID string) ([]string, error) {
	rows, err := s.db.QueryContext(ctx, query, runID)
	if err != nil {
		return nil, fmt.Errorf("runmodel: query refs: %w", err)
	}
	defer rows.Close()
	var ids []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, fmt.Errorf("runmodel: scan ref: %w", err)
		}
		ids = append(ids, id)
	}
	return ids, rows.Err()
}

func (s *sqliteStore) ListRuns(ctx context.Context, f RunFilter) ([]*Run, error) {
	query := `SELECT run_id, mode, skill_ref, inputs, tier, identity_profile,
		identity_seed, token_cost, status, artifacts, checkpoint, created_at, updated_at
		FROM run`
	var conds []string
	var args []any
	if f.SkillRef != "" {
		conds = append(conds, "skill_ref = ?")
		args = append(args, f.SkillRef)
	}
	if f.Status != "" {
		conds = append(conds, "status = ?")
		args = append(args, string(f.Status))
	}
	if f.Mode != "" {
		conds = append(conds, "mode = ?")
		args = append(args, string(f.Mode))
	}
	if !f.Since.IsZero() {
		conds = append(conds, "created_at >= ?")
		args = append(args, f.Since.UTC().Format(timeLayout))
	}
	if !f.Until.IsZero() {
		conds = append(conds, "created_at <= ?")
		args = append(args, f.Until.UTC().Format(timeLayout))
	}
	if len(conds) > 0 {
		query += " WHERE " + strings.Join(conds, " AND ")
	}
	query += " ORDER BY created_at, run_id"

	rows, err := s.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("runmodel: list runs: %w", err)
	}
	defer rows.Close()

	var runs []*Run
	for rows.Next() {
		run, err := scanRun(rows)
		if err != nil {
			return nil, err
		}
		runs = append(runs, run)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("runmodel: iterate runs: %w", err)
	}
	for _, run := range runs {
		if err := s.loadRunRefs(ctx, run); err != nil {
			return nil, err
		}
	}
	return runs, nil
}

// ListRunsPage 使用 (created_at, run_id) keyset 做有界升序分页。它是
// web-management-api 的可选窄读扩展，不加入 Store 主接口，避免扩大所有
// 领域 fake；调用方应以小接口 type assert，不得退化为全量 ListRuns。
func (s *sqliteStore) ListRunsPage(ctx context.Context, f RunPageFilter) (RunPage, error) {
	if f.Limit <= 0 {
		return RunPage{}, fmt.Errorf("runmodel: page limit must be positive")
	}
	query := `SELECT run_id, mode, skill_ref, inputs, tier, identity_profile,
		identity_seed, token_cost, status, artifacts, checkpoint, created_at, updated_at
		FROM run`
	var conds []string
	var args []any
	if f.SkillRef != "" {
		conds = append(conds, "skill_ref = ?")
		args = append(args, f.SkillRef)
	}
	if f.Status != "" {
		conds = append(conds, "status = ?")
		args = append(args, string(f.Status))
	}
	if f.Mode != "" {
		conds = append(conds, "mode = ?")
		args = append(args, string(f.Mode))
	}
	if !f.Since.IsZero() {
		conds = append(conds, "created_at >= ?")
		args = append(args, f.Since.UTC().Format(timeLayout))
	}
	if !f.Until.IsZero() {
		conds = append(conds, "created_at <= ?")
		args = append(args, f.Until.UTC().Format(timeLayout))
	}
	if !f.AfterCreatedAt.IsZero() || f.AfterRunID != "" {
		if f.AfterCreatedAt.IsZero() || f.AfterRunID == "" {
			return RunPage{}, fmt.Errorf("runmodel: page cursor requires time and run id")
		}
		anchor := f.AfterCreatedAt.UTC().Format(timeLayout)
		comparison := ">"
		if f.Descending {
			comparison = "<"
		}
		conds = append(conds, fmt.Sprintf("(created_at %s ? OR (created_at = ? AND run_id %s ?))", comparison, comparison))
		args = append(args, anchor, anchor, f.AfterRunID)
	}
	if len(conds) > 0 {
		query += " WHERE " + strings.Join(conds, " AND ")
	}
	order := "ASC"
	if f.Descending {
		order = "DESC"
	}
	query += " ORDER BY created_at " + order + ", run_id " + order + " LIMIT ?"
	args = append(args, f.Limit+1)

	rows, err := s.db.QueryContext(ctx, query, args...)
	if err != nil {
		return RunPage{}, fmt.Errorf("runmodel: list runs page: %w", err)
	}
	defer rows.Close()
	var runs []*Run
	for rows.Next() {
		run, err := scanRun(rows)
		if err != nil {
			return RunPage{}, err
		}
		runs = append(runs, run)
	}
	if err := rows.Err(); err != nil {
		return RunPage{}, fmt.Errorf("runmodel: iterate runs page: %w", err)
	}
	hasMore := len(runs) > f.Limit
	if hasMore {
		runs = runs[:f.Limit]
	}
	for _, run := range runs {
		if err := s.loadRunRefs(ctx, run); err != nil {
			return RunPage{}, err
		}
	}
	return RunPage{Runs: runs, HasMore: hasMore}, nil
}

// scanner 抽象 *sql.Row 与 *sql.Rows 的共同 Scan 面。
type scanner interface{ Scan(dest ...any) error }

func scanRun(sc scanner) (*Run, error) {
	var (
		run                   Run
		mode, status          string
		inputs, artifacts, cp string
		createdAt, updatedAt  string
	)
	err := sc.Scan(&run.RunID, &mode, &run.SkillRef, &inputs, &run.Tier,
		&run.Identity.Profile, &run.Identity.Seed, &run.TokenCost, &status,
		&artifacts, &cp, &createdAt, &updatedAt)
	if err != nil {
		return nil, err
	}
	run.Mode = Mode(mode)
	run.Status = Status(status)
	if err := decodeRunJSONAndTimes(&run, inputs, artifacts, cp, createdAt, updatedAt); err != nil {
		return nil, err
	}
	return &run, nil
}

func decodeRunJSONAndTimes(run *Run, inputs, artifacts, cp, createdAt, updatedAt string) error {
	if err := json.Unmarshal([]byte(inputs), &run.Inputs); err != nil {
		return fmt.Errorf("runmodel: unmarshal inputs: %w", err)
	}
	if err := json.Unmarshal([]byte(artifacts), &run.Artifacts); err != nil {
		return fmt.Errorf("runmodel: unmarshal artifacts: %w", err)
	}
	var err error
	if run.Checkpoint, err = unmarshalCheckpoint(cp); err != nil {
		return err
	}
	if run.CreatedAt, err = parseTime(createdAt); err != nil {
		return err
	}
	if run.UpdatedAt, err = parseTime(updatedAt); err != nil {
		return err
	}
	return nil
}

// ---- HEAL_EVENT / ESCALATION（tasks 1.4）----

func (s *sqliteStore) AppendHealEvent(ctx context.Context, ev *HealEvent) error {
	if ev.ID == "" || ev.RunID == "" {
		return fmt.Errorf("%w: heal_event 需要 id 与 run_id", ErrInvalidRecord)
	}
	if !ev.Level.Valid() {
		return fmt.Errorf("%w: 非法自愈级别 %q（须为 L1|L2|L3）", ErrInvalidRecord, ev.Level)
	}
	if !ev.Outcome.Valid() {
		return fmt.Errorf("%w: 非法自愈结局 %q", ErrInvalidRecord, ev.Outcome)
	}
	_, err := s.db.ExecContext(ctx, `INSERT INTO heal_event
		(id, run_id, step, level, outcome, token_cost, at, skill_change_ref)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?)`,
		ev.ID, ev.RunID, ev.Step, string(ev.Level), string(ev.Outcome),
		ev.TokenCost, ev.At.UTC().Format(timeLayout), ev.SkillChangeRef)
	if err != nil {
		return fmt.Errorf("runmodel: insert heal_event: %w", err)
	}
	return nil
}

func (s *sqliteStore) ListHealEvents(ctx context.Context, runID string) ([]*HealEvent, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT id, run_id, step, level, outcome,
		token_cost, at, skill_change_ref FROM heal_event WHERE run_id = ? ORDER BY at, id`, runID)
	if err != nil {
		return nil, fmt.Errorf("runmodel: list heal_events: %w", err)
	}
	defer rows.Close()

	var evs []*HealEvent
	for rows.Next() {
		var (
			ev             HealEvent
			level, outcome string
			at             string
		)
		if err := rows.Scan(&ev.ID, &ev.RunID, &ev.Step, &level, &outcome,
			&ev.TokenCost, &at, &ev.SkillChangeRef); err != nil {
			return nil, fmt.Errorf("runmodel: scan heal_event: %w", err)
		}
		ev.Level = HealLevel(level)
		ev.Outcome = HealOutcome(outcome)
		if ev.At, err = parseTime(at); err != nil {
			return nil, err
		}
		evs = append(evs, &ev)
	}
	return evs, rows.Err()
}

func (s *sqliteStore) AppendEscalation(ctx context.Context, esc *Escalation) error {
	if esc.ID == "" || esc.RunID == "" {
		return fmt.Errorf("%w: escalation 需要 id 与 run_id", ErrInvalidRecord)
	}
	if !esc.Kind.Valid() {
		return fmt.Errorf("%w: 非法升级类型 %q", ErrInvalidRecord, esc.Kind)
	}
	d := esc.Disposition
	if d == "" {
		d = DispositionPending
	}
	if !d.Valid() {
		return fmt.Errorf("%w: 非法处置结果 %q", ErrInvalidRecord, d)
	}
	var disposedAt any
	if esc.DisposedAt != nil {
		disposedAt = esc.DisposedAt.UTC().Format(timeLayout)
	}
	_, err := s.db.ExecContext(ctx, `INSERT INTO escalation
		(id, run_id, kind, reason, context_ref, at, disposition, disposed_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?)`,
		esc.ID, esc.RunID, string(esc.Kind), esc.Reason, esc.ContextRef,
		esc.At.UTC().Format(timeLayout), string(d), disposedAt)
	if err != nil {
		return fmt.Errorf("runmodel: insert escalation: %w", err)
	}
	return nil
}

func (s *sqliteStore) SetEscalationDisposition(ctx context.Context, id string, d Disposition, at time.Time) error {
	if !d.Valid() {
		return fmt.Errorf("%w: 非法处置结果 %q", ErrInvalidRecord, d)
	}
	res, err := s.db.ExecContext(ctx, `UPDATE escalation SET disposition = ?, disposed_at = ?
		WHERE id = ?`, string(d), at.UTC().Format(timeLayout), id)
	if err != nil {
		return fmt.Errorf("runmodel: update escalation: %w", err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return fmt.Errorf("runmodel: rows affected: %w", err)
	}
	if n == 0 {
		return fmt.Errorf("%w: %s", ErrEscalationNotFound, id)
	}
	return nil
}

func (s *sqliteStore) ListEscalations(ctx context.Context, f EscalationFilter) ([]*Escalation, error) {
	query := `SELECT id, run_id, kind, reason, context_ref, at, disposition, disposed_at
		FROM escalation`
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
	if len(conds) > 0 {
		query += " WHERE " + strings.Join(conds, " AND ")
	}
	query += " ORDER BY at, id"

	rows, err := s.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("runmodel: list escalations: %w", err)
	}
	defer rows.Close()

	var escs []*Escalation
	for rows.Next() {
		var (
			esc             Escalation
			kind, dispo, at string
			disposedAt      sql.NullString
		)
		if err := rows.Scan(&esc.ID, &esc.RunID, &kind, &esc.Reason, &esc.ContextRef,
			&at, &dispo, &disposedAt); err != nil {
			return nil, fmt.Errorf("runmodel: scan escalation: %w", err)
		}
		esc.Kind = EscalationKind(kind)
		esc.Disposition = Disposition(dispo)
		if esc.At, err = parseTime(at); err != nil {
			return nil, err
		}
		if disposedAt.Valid {
			t, err := parseTime(disposedAt.String)
			if err != nil {
				return nil, err
			}
			esc.DisposedAt = &t
		}
		escs = append(escs, &esc)
	}
	return escs, rows.Err()
}

// ---- trust_score 数据面与崩溃恢复（tasks 1.5）----

// ConsecutiveSuccesses 从最近一次回放向前数连续 Succeeded：遇到任何终态
// 非成功回放（Failed）即断。只统计已到终态的回放 Run（进行中不计入连击）。
func (s *sqliteStore) ConsecutiveSuccesses(ctx context.Context, skillRef string) (int, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT status FROM run
		WHERE skill_ref = ? AND mode = 'replay'
		  AND status IN ('succeeded','failed')
		ORDER BY created_at DESC, run_id DESC`, skillRef)
	if err != nil {
		return 0, fmt.Errorf("runmodel: query consecutive successes: %w", err)
	}
	defer rows.Close()

	count := 0
	for rows.Next() {
		var status string
		if err := rows.Scan(&status); err != nil {
			return 0, fmt.Errorf("runmodel: scan status: %w", err)
		}
		if Status(status) != StatusSucceeded {
			break
		}
		count++
	}
	return count, rows.Err()
}

func (s *sqliteStore) HealFrequencyWindow(ctx context.Context, skillRef string, window time.Duration, now time.Time) (HealFrequency, error) {
	freq := HealFrequency{Window: window}
	since := now.Add(-window).UTC().Format(timeLayout)
	until := now.UTC().Format(timeLayout)

	err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM heal_event
		JOIN run ON run.run_id = heal_event.run_id
		WHERE run.skill_ref = ? AND heal_event.at >= ? AND heal_event.at <= ?`,
		skillRef, since, until).Scan(&freq.HealEvents)
	if err != nil {
		return freq, fmt.Errorf("runmodel: count heal events: %w", err)
	}

	err = s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM run
		WHERE skill_ref = ? AND mode = 'replay' AND created_at >= ? AND created_at <= ?`,
		skillRef, since, until).Scan(&freq.ReplayRuns)
	if err != nil {
		return freq, fmt.Errorf("runmodel: count replay runs: %w", err)
	}
	return freq, nil
}

// ListRecoverable 枚举全部非终态 Run（含检查点），终态不误判（SC5）。
func (s *sqliteStore) ListRecoverable(ctx context.Context) ([]*Run, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT run_id, mode, skill_ref, inputs, tier,
		identity_profile, identity_seed, token_cost, status, artifacts, checkpoint,
		created_at, updated_at FROM run
		WHERE status NOT IN ('succeeded','failed','rejected')
		ORDER BY created_at, run_id`)
	if err != nil {
		return nil, fmt.Errorf("runmodel: list recoverable: %w", err)
	}
	defer rows.Close()

	var runs []*Run
	for rows.Next() {
		run, err := scanRun(rows)
		if err != nil {
			return nil, err
		}
		runs = append(runs, run)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("runmodel: iterate recoverable: %w", err)
	}
	for _, run := range runs {
		if err := s.loadRunRefs(ctx, run); err != nil {
			return nil, err
		}
	}
	return runs, nil
}

func (s *sqliteStore) SaveCheckpoint(ctx context.Context, runID string, cp Checkpoint) error {
	raw, err := marshalCheckpoint(&cp)
	if err != nil {
		return err
	}
	res, err := s.db.ExecContext(ctx, `UPDATE run SET checkpoint = ?, updated_at = ?
		WHERE run_id = ?`, raw, cp.At.UTC().Format(timeLayout), runID)
	if err != nil {
		return fmt.Errorf("runmodel: save checkpoint: %w", err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return fmt.Errorf("runmodel: rows affected: %w", err)
	}
	if n == 0 {
		return fmt.Errorf("%w: %s", ErrRunNotFound, runID)
	}
	return nil
}

// ---- 编解码辅助 ----

func marshalCheckpoint(cp *Checkpoint) (string, error) {
	if cp == nil {
		return "", nil
	}
	raw, err := json.Marshal(cp)
	if err != nil {
		return "", fmt.Errorf("runmodel: marshal checkpoint: %w", err)
	}
	return string(raw), nil
}

func unmarshalCheckpoint(raw string) (*Checkpoint, error) {
	if raw == "" {
		return nil, nil
	}
	var cp Checkpoint
	if err := json.Unmarshal([]byte(raw), &cp); err != nil {
		return nil, fmt.Errorf("runmodel: unmarshal checkpoint: %w", err)
	}
	return &cp, nil
}

func parseTime(raw string) (time.Time, error) {
	t, err := time.Parse(timeLayout, raw)
	if err != nil {
		return time.Time{}, fmt.Errorf("runmodel: parse time %q: %w", raw, err)
	}
	return t, nil
}

// isUniqueViolation 以错误文本判定唯一约束冲突：database/sql 无跨引擎的
// 结构化约束错误，文本判定是 modernc.org/sqlite 下的务实选择（与引擎细节
// 的耦合被封在本文件内，不外泄给调用方）。
func isUniqueViolation(err error) bool {
	if err == nil {
		return false
	}
	msg := err.Error()
	return strings.Contains(msg, "UNIQUE constraint failed") ||
		strings.Contains(msg, "constraint failed") && strings.Contains(msg, "unique")
}
