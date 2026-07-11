// Package crystallizer 未来负责把探索轨迹去噪、参数化并结晶为可回放的技能包。
package crystallizer

import (
	"context"

	"Agent-RPA/internal/daemon"
)

// Service 是 crystallizer 组件的占位实现（bootstrap-praxisd-skeleton 任务 4.1）。
type Service struct{}

var _ daemon.Component = (*Service)(nil)

// New 创建 crystallizer 组件实例。
func New() *Service { return &Service{} }

func (s *Service) Name() string { return "crystallizer" }

func (s *Service) Start(ctx context.Context) error { return nil }

func (s *Service) Stop(ctx context.Context) error { return nil }
