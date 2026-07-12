// Package registry 未来负责技能注册表：技能包的存储、版本与检索。
package registry

import (
	"context"

	"github.com/WW-AI-Lab/Agent-RPA/internal/daemon"
)

// Service 是 registry 组件。注意：与 daemon 包内的 Registry 类型无关。
// 可选持有一个 Registry 存储实例并随组件生命周期释放（explore-record-crystallize
// 任务 1.2 的装配点：结晶产物入库需要存储就绪）。
type Service struct {
	store Registry
}

var _ daemon.Component = (*Service)(nil)

// New 创建无存储的 registry 组件实例（骨架期兼容形态）。
func New() *Service { return &Service{} }

// NewWithStore 创建持有存储的 registry 组件；Stop 时负责 Close 释放。
func NewWithStore(store Registry) *Service { return &Service{store: store} }

// Store 返回持有的存储实例；未装配时为 nil。
func (s *Service) Store() Registry { return s.store }

func (s *Service) Name() string { return "registry" }

func (s *Service) Start(ctx context.Context) error { return nil }

func (s *Service) Stop(ctx context.Context) error {
	if s.store != nil {
		return s.store.Close()
	}
	return nil
}
