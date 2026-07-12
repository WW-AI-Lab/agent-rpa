package selfheal

import (
	"context"

	"github.com/WW-AI-Lab/Agent-RPA/internal/daemon"
)

// Service 是 selfheal 的 daemon 组件外壳（bootstrap-praxisd-skeleton 任务 4.1）。
// 自愈协调器（Coordinator）按 Run 构造，不挂生命周期状态在组件上。
type Service struct{}

var _ daemon.Component = (*Service)(nil)

// NewService 创建 selfheal 组件实例。
func NewService() *Service { return &Service{} }

func (s *Service) Name() string { return "selfheal" }

func (s *Service) Start(ctx context.Context) error { return nil }

func (s *Service) Stop(ctx context.Context) error { return nil }
