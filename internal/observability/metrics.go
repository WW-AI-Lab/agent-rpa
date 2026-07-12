// metrics.go 实现 Run 级指标的结构化采集（tasks 5.4，spec「Metrics 与
// Trace 可移植留痕」）：计数/耗时/成功率/自愈率/token 计量经 Go 接口
// 抽象采集与汇总。汇总在查询期于 Go 侧聚合而非 SQL 聚合函数——聚合口径
// （比率分母、终态判定）留在代码里可测试可演进，SQL 只做可移植的筛选。
package observability

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/WW-AI-Lab/Agent-RPA/internal/runmodel"
)

// RunMetric 是单个 Run 的指标快照（Run 终态时采集一次）。
type RunMetric struct {
	RunID      string
	SkillRef   string
	Mode       runmodel.Mode
	Status     runmodel.Status
	Duration   time.Duration
	TokenCost  int64
	HealEvents int
	At         time.Time
}

// MetricsFilter 是汇总过滤条件；零值字段不参与过滤。
type MetricsFilter struct {
	SkillRef string
	Mode     runmodel.Mode
	Since    time.Time
	Until    time.Time
}

// MetricsSummary 是汇总结果。SuccessRate/HealRate 分母为筛选出的 Run 数，
// 无样本时为 0。
type MetricsSummary struct {
	Runs                 int
	Succeeded            int
	Failed               int
	SuccessRate          float64
	RunsWithHeal         int
	HealRate             float64
	ReplayTokenAnomalies int
	TotalTokens          int64
	TotalDuration        time.Duration
	AvgDuration          time.Duration
}

// MetricsCollector 是指标采集/汇总接口（spec：MUST 经 Go 接口抽象、
// 不依赖引擎专有能力）。RunStore 为 SQLite 参考实现。
type MetricsCollector interface {
	RecordRun(ctx context.Context, m RunMetric) error
	Summary(ctx context.Context, f MetricsFilter) (MetricsSummary, error)
}

var _ MetricsCollector = (*RunStore)(nil)

// RecordRun 写入（或幂等覆盖）一个 Run 的指标快照。删全量重写而非
// INSERT OR REPLACE：后者是 SQLite 方言，前者可移植。
func (s *RunStore) RecordRun(ctx context.Context, m RunMetric) error {
	if m.RunID == "" {
		return fmt.Errorf("observability: RecordRun 需要 run_id")
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("observability: begin: %w", err)
	}
	defer tx.Rollback()

	if _, err := tx.ExecContext(ctx, `DELETE FROM obs_run_metric WHERE run_id = ?`, m.RunID); err != nil {
		return fmt.Errorf("observability: clear run metric: %w", err)
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO obs_run_metric
		(run_id, skill_ref, mode, status, duration_ms, token_cost, heal_events, at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?)`,
		m.RunID, m.SkillRef, string(m.Mode), string(m.Status),
		m.Duration.Milliseconds(), m.TokenCost, m.HealEvents,
		m.At.UTC().Format(timeLayout))
	if err != nil {
		return fmt.Errorf("observability: insert run metric: %w", err)
	}
	return tx.Commit()
}

// Summary 按过滤条件聚合汇总。
func (s *RunStore) Summary(ctx context.Context, f MetricsFilter) (MetricsSummary, error) {
	query := `SELECT mode, status, duration_ms, token_cost, heal_events FROM obs_run_metric`
	var conds []string
	var args []any
	if f.SkillRef != "" {
		conds = append(conds, "skill_ref = ?")
		args = append(args, f.SkillRef)
	}
	if f.Mode != "" {
		conds = append(conds, "mode = ?")
		args = append(args, string(f.Mode))
	}
	if !f.Since.IsZero() {
		conds = append(conds, "at >= ?")
		args = append(args, f.Since.UTC().Format(timeLayout))
	}
	if !f.Until.IsZero() {
		conds = append(conds, "at <= ?")
		args = append(args, f.Until.UTC().Format(timeLayout))
	}
	if len(conds) > 0 {
		query += " WHERE " + strings.Join(conds, " AND ")
	}

	rows, err := s.db.QueryContext(ctx, query, args...)
	if err != nil {
		return MetricsSummary{}, fmt.Errorf("observability: query metrics: %w", err)
	}
	defer rows.Close()

	var sum MetricsSummary
	var totalMS int64
	for rows.Next() {
		var (
			mode       string
			status     string
			durationMS int64
			tokens     int64
			heals      int
		)
		if err := rows.Scan(&mode, &status, &durationMS, &tokens, &heals); err != nil {
			return MetricsSummary{}, fmt.Errorf("observability: scan metric: %w", err)
		}
		sum.Runs++
		switch runmodel.Status(status) {
		case runmodel.StatusSucceeded:
			sum.Succeeded++
		case runmodel.StatusFailed:
			sum.Failed++
		}
		if heals > 0 {
			sum.RunsWithHeal++
		}
		sum.TotalTokens += tokens
		if runmodel.Mode(mode) == runmodel.ModeReplay && tokens > 0 {
			sum.ReplayTokenAnomalies++
		}
		totalMS += durationMS
	}
	if err := rows.Err(); err != nil {
		return MetricsSummary{}, fmt.Errorf("observability: iterate metrics: %w", err)
	}

	sum.TotalDuration = time.Duration(totalMS) * time.Millisecond
	if sum.Runs > 0 {
		sum.SuccessRate = float64(sum.Succeeded) / float64(sum.Runs)
		sum.HealRate = float64(sum.RunsWithHeal) / float64(sum.Runs)
		sum.AvgDuration = sum.TotalDuration / time.Duration(sum.Runs)
	}
	return sum, nil
}

// MetricFromRun 从 Run 记录派生指标快照（装配层在 Run 终态时调用）。
// Duration 取 CreatedAt→UpdatedAt：终态 Run 的 UpdatedAt 即终态时刻。
func MetricFromRun(run *runmodel.Run) RunMetric {
	return RunMetric{
		RunID:      run.RunID,
		SkillRef:   run.SkillRef,
		Mode:       run.Mode,
		Status:     run.Status,
		Duration:   run.UpdatedAt.Sub(run.CreatedAt),
		TokenCost:  run.TokenCost,
		HealEvents: len(run.HealEvents),
		At:         run.UpdatedAt,
	}
}

// AssertionCoverage 实现 CoverageSource：取该技能最近一次回放 Run 的留痕，
// 覆盖率 = 含断言的步数 / 总步数。无留痕数据时返回 0（保守：没有断言
// 证据就不给覆盖率加分）。
func (s *RunStore) AssertionCoverage(ctx context.Context, skillRef string) (float64, error) {
	var runID string
	err := s.db.QueryRowContext(ctx, `SELECT run_id FROM obs_run_metric
		WHERE skill_ref = ? AND mode = ? ORDER BY at DESC, run_id DESC`,
		skillRef, string(runmodel.ModeReplay)).Scan(&runID)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, nil
	}
	if err != nil {
		return 0, fmt.Errorf("observability: 查询最近回放: %w", err)
	}

	steps, err := s.Trace(ctx, runID)
	if err != nil {
		return 0, err
	}
	if len(steps) == 0 {
		return 0, nil
	}
	withAssertions := 0
	for _, step := range steps {
		if len(step.Assertions) > 0 {
			withAssertions++
		}
	}
	return float64(withAssertions) / float64(len(steps)), nil
}
