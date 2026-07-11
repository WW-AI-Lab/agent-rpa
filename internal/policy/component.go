// Package policy 未来负责站点策略与护栏：约束执行行为并落实合规限制。
package policy

import (
	"context"

	"Agent-RPA/internal/daemon"
)

// Service 是 policy 组件的占位实现（bootstrap-praxisd-skeleton 任务 4.1）。
type Service struct{}

var _ daemon.Component = (*Service)(nil)

// New 创建 policy 组件实例。
func New() *Service { return &Service{} }

func (s *Service) Name() string { return "policy" }

func (s *Service) Start(ctx context.Context) error { return nil }

func (s *Service) Stop(ctx context.Context) error { return nil }
