// Package batch 未来负责批量执行与队列：调度大规模技能回放任务。
package batch

import (
	"context"

	"github.com/WW-AI-Lab/Agent-RPA/internal/daemon"
)

// Service 是 batch 组件的占位实现（bootstrap-praxisd-skeleton 任务 4.1）。
type Service struct{}

var _ daemon.Component = (*Service)(nil)

// New 创建 batch 组件实例。
func New() *Service { return &Service{} }

func (s *Service) Name() string { return "batch" }

func (s *Service) Start(ctx context.Context) error { return nil }

func (s *Service) Stop(ctx context.Context) error { return nil }
