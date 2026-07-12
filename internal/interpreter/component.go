// Package interpreter 未来负责 0 Token 回放解释器：确定性执行技能包而不调用 LLM。
package interpreter

import (
	"context"

	"github.com/WW-AI-Lab/Agent-RPA/internal/daemon"
)

// Service 是 interpreter 组件的占位实现（bootstrap-praxisd-skeleton 任务 4.1）。
type Service struct{}

var _ daemon.Component = (*Service)(nil)

// New 创建 interpreter 组件实例。
func New() *Service { return &Service{} }

func (s *Service) Name() string { return "interpreter" }

func (s *Service) Start(ctx context.Context) error { return nil }

func (s *Service) Stop(ctx context.Context) error { return nil }
