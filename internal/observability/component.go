// Package observability 未来负责运行留痕与指标：采集执行证据、日志与度量。
package observability

import (
	"context"

	"Agent-RPA/internal/daemon"
)

// Service 是 observability 组件的占位实现（bootstrap-praxisd-skeleton 任务 4.1）。
type Service struct{}

var _ daemon.Component = (*Service)(nil)

// New 创建 observability 组件实例。
func New() *Service { return &Service{} }

func (s *Service) Name() string { return "observability" }

func (s *Service) Start(ctx context.Context) error { return nil }

func (s *Service) Stop(ctx context.Context) error { return nil }
