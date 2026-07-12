// Package service 是服务化演进（service-mode-multinode，M6）的装配宿主：
// 节点注册表/健康心跳/故障转移/形状一致准入门与 mTLS 承载装配（design D1/D11）。
//
// 组件以 daemon.Component 形态接入（Name/Start/Stop）；缺省（`service` 配置段
// 为空）即本地模式空转——对齐 internal/transport 组件"无驱动空池"的合法形态
// （守 I-6/本地优先，design D10）。服务化只换承载与存储、不改能力语义：
// 存储后端切换点是既有 Go 接口（见 ports.go 接缝清单），承载切换点是
// transport.DialFunc（UDS / mTLS+TCP 同一契约客户端，守 I-1）。
//
// 静态边界（守 I-1/I-4/I-6，test/invariants 守护）：本包不 import 任何
// Agent 适配器/LLM SDK 与具体驱动库；对执行节点只经 BrowserNode 契约的
// 承载抽象交互，回放/批量路径零认知依赖。
package service

import (
	"context"
	"log/slog"
	"time"

	"github.com/WW-AI-Lab/Agent-RPA/internal/daemon"
)

// Service 是服务化组件：拥有节点注册表的健康心跳巡检生命周期。
// 依赖全部经接口注入（fake 先行）；未注入或未配置 service 段时 Start/Stop
// 为无害空转（本地模式）。
type Service struct {
	settings Settings
	logger   *slog.Logger

	nodes NodeRegistry
	gate  AdmissionGate
	lost  NodeLostHandler

	stop chan struct{}
	done chan struct{}
}

var _ daemon.Component = (*Service)(nil)

// Option 注入服务化组件的可选装配项（节点注册表、准入门、故障转移入口）。
type Option func(*Service)

// WithNodes 注入节点注册表（切片 B 实现；缺省 nil = 本地模式空转）。
func WithNodes(reg NodeRegistry) Option {
	return func(s *Service) { s.nodes = reg }
}

// WithAdmissionGate 注入形状一致性准入门（守 I-3/R7；注册表实现消费）。
func WithAdmissionGate(g AdmissionGate) Option {
	return func(s *Service) { s.gate = g }
}

// WithNodeLostHandler 注入节点失联的故障转移入口（切片 B 实现）。
func WithNodeLostHandler(h NodeLostHandler) Option {
	return func(s *Service) { s.lost = h }
}

// New 用给定 service 段设置创建服务化组件。settings 未配置（段缺省/空）
// 时组件以本地模式空转，行为与本 change 引入前一致（守 I-6）。
func New(settings Settings, logger *slog.Logger, opts ...Option) *Service {
	if logger == nil {
		logger = slog.Default()
	}
	s := &Service{
		settings: settings,
		logger:   logger.With("component", "service"),
	}
	for _, o := range opts {
		o(s)
	}
	return s
}

// Gate 返回注入的准入门（供装配层把它交给注册表实现，缺省 nil）。
func (s *Service) Gate() AdmissionGate { return s.gate }

// Nodes 返回注入的节点注册表（供装配层/观测查询，缺省 nil）。
func (s *Service) Nodes() NodeRegistry { return s.nodes }

func (s *Service) Name() string { return "service" }

// Start 在服务化形态下启动心跳巡检循环：按 HeartbeatInterval 周期把
// 心跳超时（HeartbeatTimeout）的节点移出可调度集合，并把失联节点交给
// NodeLostHandler 触发故障转移。本地模式（段缺省）或未注入注册表时空转。
func (s *Service) Start(ctx context.Context) error {
	if !s.settings.Configured() || s.nodes == nil {
		s.logger.Info("service mode not configured, running in local mode")
		return nil
	}
	interval := s.settings.Cluster.HeartbeatInterval
	timeout := s.settings.Cluster.HeartbeatTimeout
	s.stop = make(chan struct{})
	s.done = make(chan struct{})
	go s.sweep(interval, timeout)
	s.logger.Info("service mode started",
		"heartbeat_interval", interval, "heartbeat_timeout", timeout,
		"static_nodes", len(s.settings.Cluster.Nodes))
	return nil
}

// sweep 是心跳巡检循环：巡检独立于 Start 的 ctx（daemon 启动编排的 ctx
// 可能在启动完成后取消），生命周期由 stop/done 通道拥有。
func (s *Service) sweep(interval, timeout time.Duration) {
	defer close(s.done)
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-s.stop:
			return
		case <-ticker.C:
			lost, err := s.nodes.ExpireStale(context.Background(), timeout)
			if err != nil {
				s.logger.Warn("node heartbeat sweep failed", "error", err)
				continue
			}
			for _, node := range lost {
				s.logger.Warn("node lost, removed from schedulable set",
					"node", node.ID, "last_heartbeat", node.LastHeartbeat)
				if s.lost != nil {
					s.lost.NodeLost(context.Background(), node)
				}
			}
		}
	}
}

// Stop 停止心跳巡检。本地模式为无害空转。
func (s *Service) Stop(ctx context.Context) error {
	if s.stop == nil {
		return nil
	}
	close(s.stop)
	select {
	case <-s.done:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}
