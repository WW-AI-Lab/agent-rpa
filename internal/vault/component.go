// Package vault 未来负责机密治理：集中保管凭据并以占位符形式对外暴露。
package vault

import (
	"context"

	"Agent-RPA/internal/daemon"
)

// Service 是 vault 组件的占位实现（bootstrap-praxisd-skeleton 任务 4.1）。
type Service struct{}

var _ daemon.Component = (*Service)(nil)

// New 创建 vault 组件实例。
func New() *Service { return &Service{} }

func (s *Service) Name() string { return "vault" }

func (s *Service) Start(ctx context.Context) error { return nil }

func (s *Service) Stop(ctx context.Context) error { return nil }
