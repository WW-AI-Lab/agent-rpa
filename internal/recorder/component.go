// Package recorder 未来负责探索录制：捕获 Agent 探索期的操作轨迹供结晶使用。
package recorder

import (
	"context"

	"Agent-RPA/internal/daemon"
)

// Service 是 recorder 组件的占位实现（bootstrap-praxisd-skeleton 任务 4.1）。
type Service struct{}

var _ daemon.Component = (*Service)(nil)

// New 创建 recorder 组件实例。
func New() *Service { return &Service{} }

func (s *Service) Name() string { return "recorder" }

func (s *Service) Start(ctx context.Context) error { return nil }

func (s *Service) Stop(ctx context.Context) error { return nil }
