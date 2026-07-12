// scheduler.go 实现 Scheduler 多触发排程（tasks 2.3，spec「Scheduler 多触发
// 排程」，蓝图 05 §7）：手动/cron/事件/Webhook 四类触发把执行请求送入
// Run Manager。所有触发产生的 Run 一律经 Run Manager 的准入门（无触发类型
// 可绕过，SC8），未准入前不占用会话——这两条由 RunManager.Submit 的编排
// 顺序结构性保证，Scheduler 只负责"何时产生请求"。
package orchestrator

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"time"

	"github.com/WW-AI-Lab/Agent-RPA/internal/runmodel"
)

// TriggerKind 是触发类型。
type TriggerKind string

const (
	TriggerManual  TriggerKind = "manual"
	TriggerCron    TriggerKind = "cron"
	TriggerEvent   TriggerKind = "event"
	TriggerWebhook TriggerKind = "webhook"
)

// Valid 报告触发类型是否为合法取值。
func (k TriggerKind) Valid() bool {
	return k == TriggerManual || k == TriggerCron || k == TriggerEvent || k == TriggerWebhook
}

var (
	ErrTriggerNotFound = errors.New("orchestrator: 触发不存在")
	ErrTriggerExists   = errors.New("orchestrator: 触发 ID 已注册")
	ErrTriggerDisabled = errors.New("orchestrator: 触发已停用")
)

// Trigger 是一条触发定义。
type Trigger struct {
	ID   string
	Kind TriggerKind
	// Request 是触发产生执行请求的模板；RunID 留空由 Run Manager 生成。
	Request ExecRequest
	// Interval 是 cron 触发的排程周期。真实 crontab 表达式解析不在本 change
	// 范围——注入时钟 + 周期已承载完整的"定时触发"语义（M5 定型触发管理
	// 工具时再扩表达式）。
	Interval time.Duration
	// UpstreamSkillRef 是事件触发的匹配条件：上游 Run（该 skill_ref）达成
	// Succeeded 时触发。
	UpstreamSkillRef string
	// Build 由上游 Run 及其输出产生下游请求（事件触发定制点）；nil 时用
	// Request 模板并把上游输出并入 inputs。
	Build func(upstream *runmodel.Run, outputs map[string]any) ExecRequest
}

// TriggerInfo 是触发的可枚举视图（spec：触发定义 MUST 可枚举与可停用）。
type TriggerInfo struct {
	ID       string
	Kind     TriggerKind
	Enabled  bool
	NextFire time.Time
}

type triggerState struct {
	def     Trigger
	enabled bool
	// nextFire 仅 cron 触发有意义。
	nextFire time.Time
}

// Scheduler 管理触发定义并在触发到点时向 Run Manager 提交执行请求。
type Scheduler struct {
	mgr *RunManager
	now func() time.Time

	mu       sync.Mutex
	triggers map[string]*triggerState
}

// SchedulerOption 配置 Scheduler 的可注入项。
type SchedulerOption func(*Scheduler)

// WithSchedClock 注入时钟（cron 到点判定的确定性测试用）。
func WithSchedClock(now func() time.Time) SchedulerOption {
	return func(s *Scheduler) { s.now = now }
}

// NewScheduler 构造 Scheduler 并向 Run Manager 订阅终态事件（事件触发的
// 上游串联来源）。
func NewScheduler(mgr *RunManager, opts ...SchedulerOption) *Scheduler {
	s := &Scheduler{
		mgr:      mgr,
		now:      time.Now,
		triggers: make(map[string]*triggerState),
	}
	for _, o := range opts {
		o(s)
	}
	mgr.AddRunFinishedListener(s.onRunFinished)
	return s
}

// Register 注册一条触发（初始启用）。
func (s *Scheduler) Register(t Trigger) error {
	if t.ID == "" || !t.Kind.Valid() {
		return fmt.Errorf("orchestrator: 触发需要 ID 与合法类型，got id=%q kind=%q", t.ID, t.Kind)
	}
	if t.Kind == TriggerCron && t.Interval <= 0 {
		return fmt.Errorf("orchestrator: cron 触发 %q 需要正周期", t.ID)
	}
	if t.Kind == TriggerEvent && t.UpstreamSkillRef == "" {
		return fmt.Errorf("orchestrator: 事件触发 %q 需要上游 skill_ref", t.ID)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ok := s.triggers[t.ID]; ok {
		return fmt.Errorf("%w: %s", ErrTriggerExists, t.ID)
	}
	st := &triggerState{def: t, enabled: true}
	if t.Kind == TriggerCron {
		st.nextFire = s.now().Add(t.Interval)
	}
	s.triggers[t.ID] = st
	return nil
}

// SetEnabled 启用/停用触发。停用后到点不再产生执行请求；重新启用时 cron 从
// 当下重排下次到点（不补发停用期积压，避免恢复瞬间的触发风暴）。
func (s *Scheduler) SetEnabled(id string, enabled bool) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	st, ok := s.triggers[id]
	if !ok {
		return fmt.Errorf("%w: %s", ErrTriggerNotFound, id)
	}
	if enabled && !st.enabled && st.def.Kind == TriggerCron {
		st.nextFire = s.now().Add(st.def.Interval)
	}
	st.enabled = enabled
	return nil
}

// List 枚举全部触发定义（按注册无序返回，调用方自行排序展示）。
func (s *Scheduler) List() []TriggerInfo {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]TriggerInfo, 0, len(s.triggers))
	for _, st := range s.triggers {
		out = append(out, TriggerInfo{
			ID:       st.def.ID,
			Kind:     st.def.Kind,
			Enabled:  st.enabled,
			NextFire: st.nextFire,
		})
	}
	return out
}

// Fire 手动触发一条已注册的触发（Agent/人经 API 触发）。
func (s *Scheduler) Fire(ctx context.Context, id string) (*runmodel.Run, error) {
	st, err := s.enabledTrigger(id)
	if err != nil {
		return nil, err
	}
	return s.submit(ctx, st.def.Request, OriginManual)
}

// HandleWebhook 处理外部回调触发：payload 并入请求模板 inputs。
func (s *Scheduler) HandleWebhook(ctx context.Context, id string, payload map[string]any) (*runmodel.Run, error) {
	st, err := s.enabledTrigger(id)
	if err != nil {
		return nil, err
	}
	req := st.def.Request
	req.Inputs = mergeInputs(req.Inputs, payload)
	return s.submit(ctx, req, OriginWebhook)
}

// Tick 驱动 cron 排程：把到点（nextFire <= now）且启用的 cron 触发逐一提交
// 并重排下次到点。由外部时钟（daemon 定时器或测试）驱动，本包不自起 goroutine
// ——排程节拍的所有权留给装配层，测试因此完全确定。
func (s *Scheduler) Tick(ctx context.Context, now time.Time) []*runmodel.Run {
	s.mu.Lock()
	var due []*triggerState
	for _, st := range s.triggers {
		if st.def.Kind == TriggerCron && st.enabled && !st.nextFire.After(now) {
			st.nextFire = now.Add(st.def.Interval)
			due = append(due, st)
		}
	}
	s.mu.Unlock()

	var runs []*runmodel.Run
	for _, st := range due {
		run, err := s.submit(ctx, st.def.Request, OriginCron)
		if err != nil {
			continue // Submit 失败已在 Run Manager 侧留痕/告警，不阻塞其余触发。
		}
		runs = append(runs, run)
	}
	return runs
}

// onRunFinished 是事件触发的串联点：上游 Run 达成 Succeeded 后，据其输出为
// 每条匹配的事件触发产生下游请求（spec「事件触发串联上游输出」）。
func (s *Scheduler) onRunFinished(ctx context.Context, run *runmodel.Run, outputs map[string]any) {
	if run.Status != runmodel.StatusSucceeded {
		return
	}
	s.mu.Lock()
	var matched []*triggerState
	for _, st := range s.triggers {
		if st.def.Kind == TriggerEvent && st.enabled && st.def.UpstreamSkillRef == run.SkillRef {
			matched = append(matched, st)
		}
	}
	s.mu.Unlock()

	for _, st := range matched {
		var req ExecRequest
		if st.def.Build != nil {
			req = st.def.Build(run, outputs)
		} else {
			req = st.def.Request
			req.Inputs = mergeInputs(req.Inputs, outputs)
		}
		_, _ = s.submit(ctx, req, OriginEvent)
	}
}

func (s *Scheduler) enabledTrigger(id string) (*triggerState, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	st, ok := s.triggers[id]
	if !ok {
		return nil, fmt.Errorf("%w: %s", ErrTriggerNotFound, id)
	}
	if !st.enabled {
		return nil, fmt.Errorf("%w: %s", ErrTriggerDisabled, id)
	}
	return st, nil
}

// submit 统一入口：全部触发经 Run Manager（进而经准入门）提交，Origin 只作
// 审计留痕、不参与判定分流。
func (s *Scheduler) submit(ctx context.Context, req ExecRequest, origin string) (*runmodel.Run, error) {
	req.RunID = "" // 触发模板不携带 RunID，每次触发都是新 Run。
	req.Origin = origin
	return s.mgr.Submit(ctx, req)
}

// mergeInputs 合并模板 inputs 与触发载荷（载荷覆盖同名键），不修改原 map。
func mergeInputs(base, extra map[string]any) map[string]any {
	if len(extra) == 0 {
		return base
	}
	merged := make(map[string]any, len(base)+len(extra))
	for k, v := range base {
		merged[k] = v
	}
	for k, v := range extra {
		merged[k] = v
	}
	return merged
}
