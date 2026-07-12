// Package cognition 未来负责 Cognition Port：把认知请求委托给外部 Agent 并计量 Token。
package cognition

import (
	"context"

	"github.com/WW-AI-Lab/Agent-RPA/internal/daemon"
)

// Service 是 cognition 组件的占位实现（bootstrap-praxisd-skeleton 任务 4.1）。
type Service struct{}

var _ daemon.Component = (*Service)(nil)

// New 创建 cognition 组件实例。
func New() *Service { return &Service{} }

func (s *Service) Name() string { return "cognition" }

func (s *Service) Start(ctx context.Context) error { return nil }

func (s *Service) Stop(ctx context.Context) error { return nil }
