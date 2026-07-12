// Package locator 未来负责多模态定位器仓库：管理元素定位策略及其排序与降级。
package locator

import (
	"context"

	"github.com/WW-AI-Lab/Agent-RPA/internal/daemon"
)

// Service 是 locator 组件的占位实现（bootstrap-praxisd-skeleton 任务 4.1）。
type Service struct{}

var _ daemon.Component = (*Service)(nil)

// New 创建 locator 组件实例。
func New() *Service { return &Service{} }

func (s *Service) Name() string { return "locator" }

func (s *Service) Start(ctx context.Context) error { return nil }

func (s *Service) Stop(ctx context.Context) error { return nil }
