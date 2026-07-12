// runstore.go 实现 Run Store 留痕（tasks 5.1，spec「Run Store 留痕」，蓝图
// 05 §6）：动作级 Trace、关键帧截图引用（artifact:// URI）与网络摘要按
// run_id 持久化，支持按 run_id 回看整段执行。
//
// I-5 关键约束：两道防线叠加——(1) 网络摘要的 schema 只有域/状态码等元
// 数据列，body 与 header 在表结构层面就无处容身；(2) 全部自由文本字段
// 落库前过注入的 Redact 闸（装配层接 vault Redactor，默认恒等），页面把
// 机密回显进 intent/断言表达时被主动擦除。
package observability

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"net/url"
	"strings"
	"time"

	_ "modernc.org/sqlite" // 纯 Go 驱动（与 runmodel/registry 一致：避免 CGO 破坏交叉编译）

	"github.com/WW-AI-Lab/Agent-RPA/internal/interpreter"
)

// timeLayout 用 RFC3339Nano 文本承载时刻：可移植、字典序 == 时序（与
// runmodel 一致）。
const timeLayout = time.RFC3339Nano

// StepLocatorAttempt / StepAssertion / StepTrace 是 interpreter.NodeRecord
// 的持久化镜像：枚举降为字符串，避免留痕 schema 随 skillpkg 枚举演进漂移
// （留痕是历史档案，必须能承载已不存在的旧取值）。
type StepLocatorAttempt struct {
	Kind  string  `json:"kind"`
	Value string  `json:"value"`
	Rank  float64 `json:"rank"`
	Hit   bool    `json:"hit"`
}

// StepAssertion 记录一次断言判定；Expr 在源头（RunContext）已脱敏，落库
// 前仍再过一次 Redact 闸（纵深防御）。
type StepAssertion struct {
	Kind   string `json:"kind"`
	Expr   string `json:"expr"`
	Passed bool   `json:"passed"`
	OnFail string `json:"on_fail"`
}

// StepTrace 是单步执行留痕：定位器命中、耗时、断言结果与关键帧截图引用。
type StepTrace struct {
	NodeID          string
	Type            string
	Intent          string
	Status          string
	Duration        time.Duration
	LocatorAttempts []StepLocatorAttempt
	Assertions      []StepAssertion
	// ArtifactURI 是本步关键帧截图引用（artifact://run_<id>/step<N>.png，
	// 契约冻结，见 artifactgc.go），无截图则空。
	ArtifactURI string
}

// StepFromNodeRecord 把解释器节点档案转为留痕镜像。Duration 与
// ArtifactURI 不在 NodeRecord 中（解释器不计时、不落图），由调用方补填。
func StepFromNodeRecord(rec interpreter.NodeRecord) StepTrace {
	st := StepTrace{
		NodeID: rec.NodeID,
		Type:   string(rec.Type),
		Intent: rec.Intent,
		Status: string(rec.Status),
	}
	for _, att := range rec.LocatorAttempts {
		st.LocatorAttempts = append(st.LocatorAttempts, StepLocatorAttempt{
			Kind: string(att.Kind), Value: att.Value, Rank: att.Rank, Hit: att.Hit,
		})
	}
	for _, a := range rec.Assertions {
		st.Assertions = append(st.Assertions, StepAssertion{
			Kind: string(a.Kind), Expr: a.Expr, Passed: a.Passed, OnFail: string(a.OnFail),
		})
	}
	return st
}

// NetworkEvent 是网络摘要的采集入口形状：允许携带完整 URL、header 与
// body（采集侧无从保证干净），但持久化只提取域/方法/状态码/耗时——敏感
// 载荷在写入路径上被丢弃，而非依赖调用方自律。
type NetworkEvent struct {
	URL        string
	Method     string
	StatusCode int
	Duration   time.Duration
	At         time.Time
	// RequestHeaders/RequestBody/ResponseBody 只为让采集侧无需预清洗；
	// RunStore 永不持久化它们。
	RequestHeaders map[string]string
	RequestBody    []byte
	ResponseBody   []byte
}

// NetworkSummary 是落库后的网络摘要：只有元数据（spec「网络摘要默认脱敏」）。
type NetworkSummary struct {
	Domain     string
	Method     string
	StatusCode int
	Duration   time.Duration
	At         time.Time
}

// RunStore 是留痕/指标的 SQLite 参考实现。本文件之外不出现 SQLite 专有
// API（spec「Metrics 与 Trace 可移植留痕」）。
type RunStore struct {
	db     *sql.DB
	redact func(string) string
	ownsDB bool
}

// OpenRunStore 打开（或创建）SQLite 库并执行 observability 自有迁移。
// 与 registry/runmodel 复用同一数据库文件（design D13）；内存库可用
// ":memory:"。redact 为 nil 时恒等（装配层应注入 vault Redactor）。
func OpenRunStore(dsn string, redact func(string) string) (*RunStore, error) {
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, fmt.Errorf("observability: open sqlite: %w", err)
	}
	// 单连接串行化：规避内存库"每连接一个库"陷阱，写事务天然互斥（低频写）。
	db.SetMaxOpenConns(1)

	if err := Migrate(db); err != nil {
		db.Close()
		return nil, err
	}
	return &RunStore{db: db, redact: normalizeRedact(redact), ownsDB: true}, nil
}

// NewRunStoreOn 在既有数据库连接上构造 RunStore（与 registry/runmodel
// 共库装配用）。连接生命周期归调用方，Close 不关闭它。
func NewRunStoreOn(db *sql.DB, redact func(string) string) (*RunStore, error) {
	if err := Migrate(db); err != nil {
		return nil, err
	}
	return &RunStore{db: db, redact: normalizeRedact(redact)}, nil
}

func normalizeRedact(redact func(string) string) func(string) string {
	if redact == nil {
		return func(s string) string { return s }
	}
	return redact
}

// Close 释放底层存储资源（仅当连接归本实例所有）。
func (s *RunStore) Close() error {
	if s.ownsDB {
		return s.db.Close()
	}
	return nil
}

// ---- 动作级 Trace ----

// SaveTrace 全量写入某 Run 的动作级 Trace（删全量重写：Run 结束时一次性
// 从解释器 Journal 采集，全量语义天然幂等，崩溃重写不会残留半套）。
func (s *RunStore) SaveTrace(ctx context.Context, runID string, steps []StepTrace) error {
	if runID == "" {
		return fmt.Errorf("observability: SaveTrace 需要 run_id")
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("observability: begin: %w", err)
	}
	defer tx.Rollback()

	if _, err := tx.ExecContext(ctx, `DELETE FROM obs_step_trace WHERE run_id = ?`, runID); err != nil {
		return fmt.Errorf("observability: clear trace: %w", err)
	}
	for i, step := range steps {
		step = s.redactStep(step)
		attempts, err := json.Marshal(step.LocatorAttempts)
		if err != nil {
			return fmt.Errorf("observability: marshal locator attempts: %w", err)
		}
		assertions, err := json.Marshal(step.Assertions)
		if err != nil {
			return fmt.Errorf("observability: marshal assertions: %w", err)
		}
		_, err = tx.ExecContext(ctx, `INSERT INTO obs_step_trace
			(run_id, seq, node_id, node_type, intent, status, duration_ms,
			 locator_attempts, assertions, artifact_uri)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			runID, i, step.NodeID, step.Type, step.Intent, step.Status,
			step.Duration.Milliseconds(), string(attempts), string(assertions),
			step.ArtifactURI)
		if err != nil {
			return fmt.Errorf("observability: insert step trace: %w", err)
		}
	}
	return tx.Commit()
}

// redactStep 让每个自由文本字段过脱敏闸后再落库（全出口脱敏，I-5）。
// ArtifactURI 是受控形状的引用而非自由文本，不过闸。
func (s *RunStore) redactStep(step StepTrace) StepTrace {
	step.Intent = s.redact(step.Intent)
	for i := range step.LocatorAttempts {
		step.LocatorAttempts[i].Value = s.redact(step.LocatorAttempts[i].Value)
	}
	for i := range step.Assertions {
		step.Assertions[i].Expr = s.redact(step.Assertions[i].Expr)
	}
	return step
}

// Trace 按 run_id 回看整段执行的动作级留痕，按执行顺序返回。
func (s *RunStore) Trace(ctx context.Context, runID string) ([]StepTrace, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT node_id, node_type, intent, status,
		duration_ms, locator_attempts, assertions, artifact_uri
		FROM obs_step_trace WHERE run_id = ? ORDER BY seq`, runID)
	if err != nil {
		return nil, fmt.Errorf("observability: query trace: %w", err)
	}
	defer rows.Close()

	var steps []StepTrace
	for rows.Next() {
		var (
			step                 StepTrace
			durationMS           int64
			attempts, assertions string
		)
		if err := rows.Scan(&step.NodeID, &step.Type, &step.Intent, &step.Status,
			&durationMS, &attempts, &assertions, &step.ArtifactURI); err != nil {
			return nil, fmt.Errorf("observability: scan step trace: %w", err)
		}
		step.Duration = time.Duration(durationMS) * time.Millisecond
		if err := json.Unmarshal([]byte(attempts), &step.LocatorAttempts); err != nil {
			return nil, fmt.Errorf("observability: unmarshal locator attempts: %w", err)
		}
		if err := json.Unmarshal([]byte(assertions), &step.Assertions); err != nil {
			return nil, fmt.Errorf("observability: unmarshal assertions: %w", err)
		}
		steps = append(steps, step)
	}
	return steps, rows.Err()
}

// ---- 网络摘要 ----

// RecordNetwork 追加一条网络摘要：从事件中只提取域/方法/状态码/耗时，
// header 与 body 在此边界被丢弃（MUST NOT 持久化，I-5）。
func (s *RunStore) RecordNetwork(ctx context.Context, runID string, ev NetworkEvent) error {
	if runID == "" {
		return fmt.Errorf("observability: RecordNetwork 需要 run_id")
	}
	domain, err := domainOf(ev.URL)
	if err != nil {
		return err
	}
	// 域名不应含机密，但仍过闸：脱敏是出口纪律而非按字段豁免。
	domain = s.redact(domain)
	_, err = s.db.ExecContext(ctx, `INSERT INTO obs_network_summary
		(run_id, seq, domain, method, status_code, duration_ms, at)
		VALUES (?, (SELECT COUNT(*) FROM obs_network_summary WHERE run_id = ?), ?, ?, ?, ?, ?)`,
		runID, runID, domain, strings.ToUpper(ev.Method), ev.StatusCode,
		ev.Duration.Milliseconds(), ev.At.UTC().Format(timeLayout))
	if err != nil {
		return fmt.Errorf("observability: insert network summary: %w", err)
	}
	return nil
}

// domainOf 从完整 URL 提取纯主机名：路径/查询串可能携带 token 类机密，
// 一并丢弃。
func domainOf(rawURL string) (string, error) {
	u, err := url.Parse(rawURL)
	if err != nil || u.Hostname() == "" {
		return "", fmt.Errorf("observability: 无法从 URL 提取域: %q", rawURL)
	}
	return u.Hostname(), nil
}

// NetworkSummaries 按 run_id 回看网络摘要，按记录顺序返回。
func (s *RunStore) NetworkSummaries(ctx context.Context, runID string) ([]NetworkSummary, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT domain, method, status_code, duration_ms, at
		FROM obs_network_summary WHERE run_id = ? ORDER BY seq`, runID)
	if err != nil {
		return nil, fmt.Errorf("observability: query network summaries: %w", err)
	}
	defer rows.Close()

	var sums []NetworkSummary
	for rows.Next() {
		var (
			ns         NetworkSummary
			durationMS int64
			at         string
		)
		if err := rows.Scan(&ns.Domain, &ns.Method, &ns.StatusCode, &durationMS, &at); err != nil {
			return nil, fmt.Errorf("observability: scan network summary: %w", err)
		}
		ns.Duration = time.Duration(durationMS) * time.Millisecond
		if ns.At, err = time.Parse(timeLayout, at); err != nil {
			return nil, fmt.Errorf("observability: parse time %q: %w", at, err)
		}
		sums = append(sums, ns)
	}
	return sums, rows.Err()
}
