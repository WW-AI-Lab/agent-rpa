// Package registry 未来负责技能注册表：技能包的存储、版本与检索。
package registry

import (
	"context"

	"Agent-RPA/internal/daemon"
)

// Service 是 registry 组件的占位实现（bootstrap-praxisd-skeleton 任务 4.1）。
// 注意：与 daemon 包内的 Registry 类型无关。
type Service struct{}

var _ daemon.Component = (*Service)(nil)

// New 创建 registry 组件实例。
func New() *Service { return &Service{} }

func (s *Service) Name() string { return "registry" }

func (s *Service) Start(ctx context.Context) error { return nil }

func (s *Service) Stop(ctx context.Context) error { return nil }
