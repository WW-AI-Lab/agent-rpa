// Package policy 是站点策略与护栏的策略权威（orchestration-governance
// tasks 3，spec policy）：Site Policy 按域模型、Policy Engine 准入门、
// 高风险动作审批引导与 session-pool 护栏参数导出。
package policy

import (
	"context"

	"github.com/WW-AI-Lab/Agent-RPA/internal/daemon"
)

// Service 是 policy 组件（daemon.Component）。未注入 Store 时保持占位语义
// （Start/Stop 立即成功、Engine 返回 nil）——daemon 装配层（tasks 6.2）
// 经 Option 注入共库 Store 与 session-pool 计数视图后升级为真实实现。
type Service struct {
	store  Store
	view   ConcurrencyView
	engine *Engine
}

var _ daemon.Component = (*Service)(nil)

// Option 配置 Service 的装配选项。
type Option func(*Service)

// WithStore 注入 Site Policy 存储（共库连接生命周期归装配层）。
func WithStore(store Store) Option {
	return func(s *Service) { s.store = store }
}

// WithConcurrencyView 注入会话层按域活跃数视图（由装配层接 session-pool
// 真实计数，design D4：本包不自建会话层计数）。
func WithConcurrencyView(view ConcurrencyView) Option {
	return func(s *Service) { s.view = view }
}

// New 创建 policy 组件实例。零参调用合法（占位语义，保持既有装配可用）。
// Engine 在构造期建一次：准入速率状态跨调用累积，不能每次取用重建。
func New(opts ...Option) *Service {
	s := &Service{}
	for _, opt := range opts {
		opt(s)
	}
	if s.store != nil {
		s.engine = NewEngine(s.store, s.view)
	}
	return s
}

func (s *Service) Name() string { return "policy" }

func (s *Service) Start(ctx context.Context) error { return nil }

func (s *Service) Stop(ctx context.Context) error { return nil }

// Engine 返回准入门实例；未注入 Store 时返回 nil（占位形态无准入能力，
// 调用方按 nil 判断是否启用治理）。
func (s *Service) Engine() *Engine { return s.engine }
