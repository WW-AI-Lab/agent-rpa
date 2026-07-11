// Package selfheal 未来负责分级自愈协调：回放失败时按梯度升级修复策略。
package selfheal

import (
	"context"

	"Agent-RPA/internal/daemon"
)

// Service 是 selfheal 组件的占位实现（bootstrap-praxisd-skeleton 任务 4.1）。
type Service struct{}

var _ daemon.Component = (*Service)(nil)

// New 创建 selfheal 组件实例。
func New() *Service { return &Service{} }

func (s *Service) Name() string { return "selfheal" }

func (s *Service) Start(ctx context.Context) error { return nil }

func (s *Service) Stop(ctx context.Context) error { return nil }
