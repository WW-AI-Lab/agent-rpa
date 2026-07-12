// store.go 冻结 run-model 持久化接口（tasks 1.3–1.5，design D13）：
// 调用方（orchestrator/observability/batch）只经 Store 接口读写，
// 不感知存储引擎细节（spec「RUN 持久化与存储可移植」）。
package runmodel

import (
	"context"
	"errors"
	"time"
)

// 哨兵错误：调用方按类别决定重试/回退。
var (
	ErrRunNotFound        = errors.New("runmodel: run not found")
	ErrRunExists          = errors.New("runmodel: run already exists")
	ErrEscalationNotFound = errors.New("runmodel: escalation not found")
	ErrInvalidRecord      = errors.New("runmodel: invalid record")
)

// RunFilter 是 Run 列举过滤条件；零值字段不参与过滤。
type RunFilter struct {
	SkillRef string
	Status   Status
	Mode     Mode
	// Since/Until 按 CreatedAt 过滤（含边界）。
	Since time.Time
	Until time.Time
}

// RunPageFilter 为管理查询提供有界 keyset pagination，不改变既有 Store
// ListRuns 契约。AfterCreatedAt + AfterRunID 是稳定唯一锚点，Limit 必须为正。
type RunPageFilter struct {
	RunFilter
	AfterCreatedAt time.Time
	AfterRunID     string
	Limit          int
	Descending     bool
}

type RunPage struct {
	Runs    []*Run
	HasMore bool
}

// EscalationFilter 是升级事件列举过滤条件；零值字段不参与过滤。
type EscalationFilter struct {
	RunID       string
	Disposition Disposition
}

// HealFrequency 是滑动窗口内的自愈频率派生值（spec「trust_score 计算数据面」）：
// 只提供计数原料，比率/权重计算归 observability（design D7）。
type HealFrequency struct {
	HealEvents int
	ReplayRuns int
	Window     time.Duration
}

// Store 是 run-model 持久化接口。实现必须保证：
//   - 全部字段原样持久化（机密只以 %vault:...% 占位形态经过，I-5）；
//   - 迁移不触 skill-registry 既有表（design D13）；
//   - 不向调用方暴露任何数据库引擎专有能力。
type Store interface {
	// CreateRun 写入一条新 Run 记录；run_id 冲突返回 ErrRunExists。
	CreateRun(ctx context.Context, run *Run) error

	// UpdateRun 全量更新一条 Run（状态迁移后回写）；不存在返回 ErrRunNotFound。
	UpdateRun(ctx context.Context, run *Run) error

	// GetRun 按 run_id 精确查询，含迁移史/检查点与事件引用集合。
	GetRun(ctx context.Context, runID string) (*Run, error)

	// ListRuns 按过滤条件列举，按 CreatedAt 升序。
	ListRuns(ctx context.Context, f RunFilter) ([]*Run, error)

	// AppendHealEvent 追加一条 HEAL_EVENT；level/outcome 非法返回 ErrInvalidRecord。
	AppendHealEvent(ctx context.Context, ev *HealEvent) error

	// ListHealEvents 按 run_id 列举其全部自愈事件，按发生时刻升序。
	ListHealEvents(ctx context.Context, runID string) ([]*HealEvent, error)

	// AppendEscalation 追加一条 ESCALATION；kind 非法返回 ErrInvalidRecord。
	AppendEscalation(ctx context.Context, esc *Escalation) error

	// SetEscalationDisposition 更新处置结果与处置时刻（审批闭环审计）。
	SetEscalationDisposition(ctx context.Context, id string, d Disposition, at time.Time) error

	// ListEscalations 按过滤条件列举，按产生时刻升序。
	ListEscalations(ctx context.Context, f EscalationFilter) ([]*Escalation, error)

	// ConsecutiveSuccesses 返回某技能最近一次非成功回放之后的连续成功回放数
	// （trust_score 数据面，只读派生；本包不写 trust_score）。
	ConsecutiveSuccesses(ctx context.Context, skillRef string) (int, error)

	// HealFrequencyWindow 返回 [now-window, now] 内该技能的自愈事件数与
	// 回放 Run 数，供 observability 计算自愈频率。
	HealFrequencyWindow(ctx context.Context, skillRef string, window time.Duration, now time.Time) (HealFrequency, error)

	// ListRecoverable 枚举全部非终态 Run 及其检查点（崩溃恢复，SC5）；
	// 终态 Run 不出现在结果中。
	ListRecoverable(ctx context.Context) ([]*Run, error)

	// SaveCheckpoint 写入/更新某 Run 的恢复检查点（状态迁移与关键步进度点）。
	SaveCheckpoint(ctx context.Context, runID string, cp Checkpoint) error

	// Close 释放底层存储资源。
	Close() error
}

// AlertFunc 是持久化降级告警回调：写入失败时携带上下文与错误告警。
type AlertFunc func(msg string, err error)

// Recorder 包装 Store 的事件写入为"降级不阻塞"语义（spec「HEAL_EVENT 完整
// 持久化」持久化失败 scenario，守 I-4/I-6）：写入失败经 alert 告警后吞掉，
// 不向自愈/回放执行路径传播错误——与 self-heal/locator 的"馈入失败不影响
// 结果"同构。
type Recorder struct {
	store Store
	alert AlertFunc
}

// NewRecorder 构造降级写入器。alert 为 nil 时降级为静默丢弃（不推荐，
// 装配层应总是注入告警出口）。
func NewRecorder(store Store, alert AlertFunc) *Recorder {
	if alert == nil {
		alert = func(string, error) {}
	}
	return &Recorder{store: store, alert: alert}
}

// RecordHealEvent 尽力写入 HEAL_EVENT；失败告警不阻塞。
func (r *Recorder) RecordHealEvent(ctx context.Context, ev *HealEvent) {
	if err := r.store.AppendHealEvent(ctx, ev); err != nil {
		r.alert("runmodel: HEAL_EVENT 持久化失败（已降级为告警）", err)
	}
}

// RecordEscalation 尽力写入 ESCALATION；失败告警不阻塞。
func (r *Recorder) RecordEscalation(ctx context.Context, esc *Escalation) {
	if err := r.store.AppendEscalation(ctx, esc); err != nil {
		r.alert("runmodel: ESCALATION 持久化失败（已降级为告警）", err)
	}
}
