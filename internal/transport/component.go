// Package transport 未来负责传输驱动管理：装配与监督 T0-T3 隐身阶梯的驱动子进程。
package transport

import (
	"context"

	"Agent-RPA/internal/daemon"
)

// Service 是 transport 组件的占位实现（bootstrap-praxisd-skeleton 任务 4.1）。
type Service struct{}

var _ daemon.Component = (*Service)(nil)

// New 创建 transport 组件实例。
func New() *Service { return &Service{} }

func (s *Service) Name() string { return "transport" }

func (s *Service) Start(ctx context.Context) error { return nil }

func (s *Service) Stop(ctx context.Context) error { return nil }
