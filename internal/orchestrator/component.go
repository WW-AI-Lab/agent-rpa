// Package orchestrator 未来负责运行调度：编排探索、回放与批量任务的执行流程。
package orchestrator

import (
	"context"

	"Agent-RPA/internal/daemon"
)

// Service 是 orchestrator 组件的占位实现（bootstrap-praxisd-skeleton 任务 4.1）。
type Service struct{}

var _ daemon.Component = (*Service)(nil)

// New 创建 orchestrator 组件实例。
func New() *Service { return &Service{} }

func (s *Service) Name() string { return "orchestrator" }

func (s *Service) Start(ctx context.Context) error { return nil }

func (s *Service) Stop(ctx context.Context) error { return nil }
