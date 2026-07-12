package batch

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"time"

	"github.com/WW-AI-Lab/Agent-RPA/internal/daemon"
)

// QueueRunner 驱动已注入 Work Queue 的消费。队列本体、重试、退避与身份
// 分片仍归 orchestrator；Service 只在批次下发后请求其 drain。
type QueueRunner interface {
	Drain(ctx context.Context) error
}

// ServiceOption 配置 batch 真实组件。依赖均为消费者侧窄接口，组件不依赖
// orchestrator/run-model 的具体实现。
type ServiceOption func(*Service)

// WithRuntime 注入批次簿记、技能读取、队列、Run 查询与队列消费衔接。
func WithRuntime(store Store, skills SkillReader, queue Enqueuer, runs RunReader, runner QueueRunner) ServiceOption {
	return func(s *Service) {
		s.store = store
		s.skills = skills
		s.queue = queue
		s.runs = runs
		s.runner = runner
	}
}

// WithAlert 注入降级告警出口。
func WithAlert(alert AlertFunc) ServiceOption {
	return func(s *Service) { s.alert = alert }
}

// Service 是 batch-parameter-template 的进程内能力面：拥有批次创建、下发、
// 恢复、回执与查询的编排接缝，具体队列/Run/registry 能力全部经接口注入。
// 无 option 的实例只用于既有 daemon 组件集合的轻量契约测试；生产装配必须
// 使用 WithRuntime，Start 会拒绝半装配状态。
type Service struct {
	mu sync.RWMutex

	store  Store
	skills SkillReader
	queue  Enqueuer
	runs   RunReader
	runner QueueRunner
	alert  AlertFunc

	started     bool
	dispatchers map[string]*Dispatcher
	columns     map[string]*ColumnSet
}

var _ daemon.Component = (*Service)(nil)

// New 创建 batch 组件。真实 daemon 使用 WithRuntime 注入治理面依赖。
func New(opts ...ServiceOption) *Service {
	s := &Service{
		alert:       func(string, error) {},
		dispatchers: make(map[string]*Dispatcher),
		columns:     make(map[string]*ColumnSet),
	}
	for _, opt := range opts {
		opt(s)
	}
	return s
}

func (s *Service) Name() string { return "batch" }

func (s *Service) Start(context.Context) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	configured := s.store != nil || s.skills != nil || s.queue != nil || s.runs != nil || s.runner != nil
	if configured && (s.store == nil || s.skills == nil || s.queue == nil || s.runs == nil || s.runner == nil) {
		return errors.New("batch: runtime 依赖未完整装配")
	}
	s.started = true
	return nil
}

func (s *Service) Stop(context.Context) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.started = false
	// Store 与 registry/run-model 共用连接，生命周期由 registry 统一拥有；
	// NewStoreOn.Close 是空操作，此处仍调用接口以保持存储可替换性。
	if s.store != nil {
		return s.store.Close()
	}
	return nil
}

// CreateBatch 原子地建立批次视角：先写 BATCH，再按行标识 upsert BATCH_ROW，
// 随后创建该批次独占的 Dispatcher（预算与列锚点均为批次级状态）。
func (s *Service) CreateBatch(ctx context.Context, b *Batch, rows []Row, cs *ColumnSet) error {
	if b == nil || cs == nil {
		return errors.New("batch: batch 与 columns 必填")
	}
	if err := s.requireRuntime(); err != nil {
		return err
	}
	if b.CreatedAt.IsZero() {
		b.CreatedAt = time.Now().UTC()
	}
	if b.Status == "" {
		b.Status = BatchCreated
	}
	if b.Fingerprint == "" {
		b.Fingerprint = cs.Fingerprint
	}
	if err := s.store.CreateBatch(ctx, b); err != nil {
		return err
	}
	ptrs := make([]*Row, len(rows))
	for i := range rows {
		row := rows[i]
		if row.Status == "" {
			row.Status = RowPending
		}
		ptrs[i] = &row
	}
	if err := s.store.PutRows(ctx, b.BatchID, ptrs); err != nil {
		return err
	}
	d, err := NewDispatcher(DispatcherConfig{
		Store:       s.store,
		Enqueuer:    s.queue,
		RunReader:   s.runs,
		SkillReader: s.skills,
		Budget:      NewBudgetAccount(b.HealBudgetTokens, len(rows)),
		Columns:     cs,
		Alert:       s.alert,
	})
	if err != nil {
		return err
	}
	s.mu.Lock()
	s.dispatchers[b.BatchID] = d
	s.columns[b.BatchID] = cs
	s.mu.Unlock()
	return nil
}

// RunBatch 下发并消费一个批次。窗口推进由 Run 回执同步驱动；队列的重试/
// 退避/身份分片由注入的 QueueRunner 完成，本组件不实现第二套执行器。
func (s *Service) RunBatch(ctx context.Context, batchID string) error {
	d, err := s.dispatcher(ctx, batchID)
	if err != nil {
		return err
	}
	if err := d.Start(ctx, batchID); err != nil {
		return err
	}
	return s.runner.Drain(ctx)
}

// ResumeBatch 从簿记与队列对账恢复批次，再继续消费新下发项。
func (s *Service) ResumeBatch(ctx context.Context, batchID string) error {
	d, err := s.dispatcher(ctx, batchID)
	if err != nil {
		return err
	}
	if err := d.Resume(ctx, batchID); err != nil {
		return err
	}
	return s.runner.Drain(ctx)
}

// ApplyOutcome 是 daemon 队列/Run 适配器的回执入口。
func (s *Service) ApplyOutcome(ctx context.Context, out RowOutcome) {
	d, err := s.dispatcher(ctx, out.BatchID)
	if err != nil {
		s.alert("batch: 回执无法定位 Dispatcher", err)
		return
	}
	d.ApplyOutcome(ctx, out)
}

// GetBatch 返回批次及按行号排序的全部行，供 MCP/API 与验收查询。
func (s *Service) GetBatch(ctx context.Context, batchID string) (*Batch, []*Row, error) {
	if err := s.requireRuntime(); err != nil {
		return nil, nil, err
	}
	b, err := s.store.GetBatch(ctx, batchID)
	if err != nil {
		return nil, nil, err
	}
	rows, err := s.store.ListRows(ctx, batchID)
	return b, rows, err
}

// AggregateBatch 从簿记与 run-model 事实生成统一 schema 结果。
func (s *Service) AggregateBatch(ctx context.Context, batchID string, opts AggregateOptions) (*Result, error) {
	b, rows, err := s.GetBatch(ctx, batchID)
	if err != nil {
		return nil, err
	}
	s.mu.RLock()
	cs := s.columns[batchID]
	s.mu.RUnlock()
	if cs == nil {
		return nil, fmt.Errorf("batch: 批次 %s 缺少列模型锚点", batchID)
	}
	values := make([]Row, len(rows))
	for i := range rows {
		values[i] = *rows[i]
	}
	return Aggregate(ctx, b, cs, values, s.runs, opts)
}

func (s *Service) dispatcher(ctx context.Context, batchID string) (*Dispatcher, error) {
	if err := s.requireRuntime(); err != nil {
		return nil, err
	}
	s.mu.RLock()
	d := s.dispatchers[batchID]
	s.mu.RUnlock()
	if d != nil {
		return d, nil
	}

	// 重启恢复时列模型不从历史模板猜测：仅当前 published 指纹与批次锚点
	// 一致才重建 Dispatcher；否则显式要求重新生成模板，避免静默换语义。
	b, err := s.store.GetBatch(ctx, batchID)
	if err != nil {
		return nil, err
	}
	rows, err := s.store.ListRows(ctx, batchID)
	if err != nil {
		return nil, err
	}
	cs, err := DeriveColumns(ctx, s.skills, b.SkillRef)
	if err != nil {
		return nil, err
	}
	if cs.Fingerprint != b.Fingerprint {
		return nil, fmt.Errorf("batch: 模板过期，批次 %s 的列指纹与当前 published 版本不一致", batchID)
	}
	d, err = NewDispatcher(DispatcherConfig{
		Store: s.store, Enqueuer: s.queue, RunReader: s.runs, SkillReader: s.skills,
		Budget: NewBudgetAccount(b.HealBudgetTokens, len(rows)), Columns: cs, Alert: s.alert,
	})
	if err != nil {
		return nil, err
	}
	s.mu.Lock()
	s.dispatchers[batchID] = d
	s.columns[batchID] = cs
	s.mu.Unlock()
	return d, nil
}

func (s *Service) requireRuntime() error {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if s.store == nil || s.skills == nil || s.queue == nil || s.runs == nil || s.runner == nil {
		return errors.New("batch: runtime 未装配")
	}
	return nil
}
