// Package orchestrator 负责运行调度：编排探索、回放与批量任务的执行流程。
package orchestrator

import (
	"context"

	"Agent-RPA/internal/daemon"
)

// Service 是 orchestrator 组件（bootstrap-praxisd-skeleton 任务 4.1）。
// 探索侧能力经 Option 可选挂载（explore-record-crystallize 任务 1.2 的装配
// 发生在 cmd/praxisd）；daemon.Component 契约（Name/Start/Stop）保持不变。
type Service struct {
	explore *ExploreService
}

var _ daemon.Component = (*Service)(nil)

// Option 配置 Service 的可选能力。
type Option func(*Service)

// WithExplore 挂载探索 Run 服务。
func WithExplore(es *ExploreService) Option {
	return func(s *Service) { s.explore = es }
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

func (s *Service) Name() string { return "orchestrator" }

func (s *Service) Start(ctx context.Context) error { return nil }

func (s *Service) Stop(ctx context.Context) error { return nil }
