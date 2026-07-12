// Package orchestrator 负责运行调度：编排探索、回放与批量任务的执行流程。
package orchestrator

import (
	"context"
	"fmt"

	"github.com/WW-AI-Lab/Agent-RPA/internal/daemon"
)

// Service 是 orchestrator 组件（bootstrap-praxisd-skeleton 任务 4.1）。
// 探索侧能力经 Option 可选挂载（explore-record-crystallize 任务 1.2 的装配
// 发生在 cmd/praxisd）；daemon.Component 契约（Name/Start/Stop）保持不变。
// 回放侧编排（Run Manager/Scheduler/Work Queue，orchestration-governance
// tasks 2）以同一 Option 模式叠加（design D3：探索/回放 Run 统一承载）。
type Service struct {
	explore    *ExploreService
	runManager *RunManager
	scheduler  *Scheduler
	workQueue  *WorkQueue
}

var _ daemon.Component = (*Service)(nil)

// Option 配置 Service 的可选能力。
type Option func(*Service)

// WithExplore 挂载探索 Run 服务。
func WithExplore(es *ExploreService) Option {
	return func(s *Service) { s.explore = es }
}

// WithRunManager 挂载 Run 生命周期编排（tasks 2.1）。
func WithRunManager(rm *RunManager) Option {
	return func(s *Service) { s.runManager = rm }
}

// WithScheduler 挂载多触发排程（tasks 2.3）。
func WithScheduler(sch *Scheduler) Option {
	return func(s *Service) { s.scheduler = sch }
}

// WithWorkQueue 挂载批量工作队列（tasks 2.4）。
func WithWorkQueue(q *WorkQueue) Option {
	return func(s *Service) { s.workQueue = q }
}

// New 创建 orchestrator 组件实例；零参调用与骨架期兼容。
func New(opts ...Option) *Service {
	s := &Service{}
	for _, o := range opts {
		o(s)
	}
	return s
}

// Explore 返回已挂载的探索服务；未装配时为 nil。
func (s *Service) Explore() *ExploreService { return s.explore }

// RunManager 返回已挂载的 Run Manager；未装配时为 nil。
func (s *Service) RunManager() *RunManager { return s.runManager }

// Scheduler 返回已挂载的 Scheduler；未装配时为 nil。
func (s *Service) Scheduler() *Scheduler { return s.scheduler }

// WorkQueue 返回已挂载的工作队列；未装配时为 nil。
func (s *Service) WorkQueue() *WorkQueue { return s.workQueue }

func (s *Service) Name() string { return "orchestrator" }

// Start 执行崩溃恢复续跑（tasks 2.2，spec「崩溃恢复续跑」，SC5）：重启时
// 枚举未完成 Run，可续跑者从检查点恢复、不可续跑者安全收尾。装配层保证
// 本组件在 transport（session-pool）之后启动，恢复期可重建会话。
func (s *Service) Start(ctx context.Context) error {
	if s.runManager == nil {
		return nil
	}
	if _, err := s.runManager.Recover(ctx); err != nil {
		return fmt.Errorf("orchestrator: 崩溃恢复失败: %w", err)
	}
	return nil
}

func (s *Service) Stop(ctx context.Context) error { return nil }
