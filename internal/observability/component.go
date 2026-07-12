// Package observability 是观测审计组件（orchestration-governance tasks 5，
// 蓝图 05 §6）：Run Store 留痕、回放 token_cost=0 守门（I-4）、健康告警与
// 审批可见性、trust_score 计算、Metrics 采集与 artifact 治理。
//
// 边界（design「Boundaries and Ownership」）：只读消费 runmodel（数据中枢）
// 与 interpreter 的 Journal 形状；trust_score 只经 registry.SetTrustScore
// 写入；不 import cognition/orchestrator/policy/vault/transport 与任何
// LLM SDK（I-4/I-6）。全部留痕出口过 Redact 脱敏闸（I-5）。
package observability

import (
	"context"

	"github.com/WW-AI-Lab/Agent-RPA/internal/daemon"
)

// Service 是 observability 组件：聚合各子能力，供 daemon 装配层注册与
// 其它组件取用。零依赖构造仍合法（占位语义，守 I-6：未装配时 daemon
// 照常启动），装配层经 Option 注入真实子能力（tasks 6.2）。
type Service struct {
	runStore *RunStore
	monitor  *Monitor
	trust    *TrustUpdater
	gc       *ArtifactGC
}

var _ daemon.Component = (*Service)(nil)

// Option 是装配期依赖注入选项。
type Option func(*Service)

// WithRunStore 注入 Run Store 留痕/指标存储。
func WithRunStore(rs *RunStore) Option { return func(s *Service) { s.runStore = rs } }

// WithMonitor 注入健康告警与审批可见性监测器。
func WithMonitor(m *Monitor) Option { return func(s *Service) { s.monitor = m } }

// WithTrustUpdater 注入 trust_score 更新器。
func WithTrustUpdater(t *TrustUpdater) Option { return func(s *Service) { s.trust = t } }

// WithArtifactGC 注入 artifact 治理清理器。
func WithArtifactGC(gc *ArtifactGC) Option { return func(s *Service) { s.gc = gc } }

// New 创建 observability 组件实例。无选项时为占位语义（全部子能力为 nil）。
func New(opts ...Option) *Service {
	s := &Service{}
	for _, opt := range opts {
		opt(s)
	}
	return s
}

// RunStore/Monitor/TrustUpdater/ArtifactGC 暴露子能力给其它组件（orchestrator
// 留痕回调、MCP 查询面等）；未装配时返回 nil，调用方判空。
func (s *Service) RunStore() *RunStore         { return s.runStore }
func (s *Service) Monitor() *Monitor           { return s.monitor }
func (s *Service) TrustUpdater() *TrustUpdater { return s.trust }
func (s *Service) ArtifactGC() *ArtifactGC     { return s.gc }

func (s *Service) Name() string { return "observability" }

func (s *Service) Start(ctx context.Context) error { return nil }

// Stop 释放留痕存储资源；其余子能力无后台资源。
func (s *Service) Stop(ctx context.Context) error {
	if s.runStore != nil {
		return s.runStore.Close()
	}
	return nil
}
