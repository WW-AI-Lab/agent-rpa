// Package transport 是执行面装配点：以 daemon.Component 形态接入 daemon-runtime
// 的 transport 装配位，拥有浏览器运行时（Browser/Session/Profile Pool，蓝图 01 §3
// 执行面 / 蓝图 04）。它把 profile 库、browser-lifecycle 启动器与 session-pool
// 调度器装配在一起，替换 bootstrap-praxisd-skeleton 时的空实现占位。
//
// 本 change 不含任何具体传输驱动（T0–T3 属 transport-driver-cdp-t2 等）：
// 组件在无驱动时以空池启动、空池停止，是 I-6 / 回滚验证（tasks.md 6.7）要求的
// 合法形态；真实驱动就绪后经 BrowserNode 契约注入，生命周期/池代码零改动（I-1）。
package transport

import (
	"context"
	"log/slog"

	"github.com/WW-AI-Lab/Agent-RPA/internal/daemon"
	"github.com/WW-AI-Lab/Agent-RPA/internal/stealth"
	"github.com/WW-AI-Lab/Agent-RPA/internal/transport/core"
	"github.com/WW-AI-Lab/Agent-RPA/internal/transport/pool"
)

// Service 是 transport 组件：拥有会话池的启停生命周期，并（可选）在请求入口装配
// stealth 选档器（tasks 5.6）。
type Service struct {
	cfg    core.RuntimeConfig
	logger *slog.Logger
	pool   *pool.Pool

	// launcher/profiles 供装配真实驱动时注入（缺省 nil = 空池形态，I-6）。
	launcher core.Launcher
	profiles core.ProfileStore

	// selectorEnabled 为 true 时 Start 在池之上装配 stealth 选档器（请求入口选档）；
	// false 时不装配——请求回落"调用方显式传 tier"（回滚形态，tasks 5.6/7.11）。
	selectorEnabled bool
	selectorOpts    []stealth.Option
	selector        *stealth.Selector
}

var _ daemon.Component = (*Service)(nil)

// Option 注入 transport 组件的可选装配项（驱动、选档器）。
type Option func(*Service)

// WithBrowser 注入真实驱动的 launcher/profiles（驱动就绪后由更高层装配，本 change
// 无真实驱动 gate，缺省空池）。
func WithBrowser(launcher core.Launcher, profiles core.ProfileStore) Option {
	return func(s *Service) {
		s.launcher = launcher
		s.profiles = profiles
	}
}

// WithSelector 在请求入口装配 stealth 选档器（tasks 5.6）。opts 配置探针/记忆/策略/
// 升级出口等选档依赖；选档器在 Start 时构造于池之上。不调用即回落显式档位。
func WithSelector(opts ...stealth.Option) Option {
	return func(s *Service) {
		if s.selectorOpts == nil {
			s.selectorOpts = []stealth.Option{}
		}
		s.selectorOpts = append(s.selectorOpts, opts...)
		s.selectorEnabled = true
	}
}

// New 用给定运行时配置创建 transport 组件。本 change 尚无真实驱动，组件默认以
// "无驱动空池"形态运行：Start 初始化空池、Stop 干净收尾。真实驱动就绪后，
// 经 WithBrowser 注入 profile→lifecycle→pool，本组件结构不变（I-1）。
func New(cfg core.RuntimeConfig, logger *slog.Logger, opts ...Option) *Service {
	if logger == nil {
		logger = slog.Default()
	}
	s := &Service{
		cfg:    cfg,
		logger: logger.With("component", "transport"),
	}
	for _, o := range opts {
		o(s)
	}
	return s
}

func (s *Service) Name() string { return "transport" }

// Start 初始化会话池（tasks.md 1.2）。无驱动时 launcher/profiles 为 nil，池不冷启动
// 新会话，只维护空闲/护栏结构，待真实驱动注入即可投用。装配了选档器则在池之上构造它。
func (s *Service) Start(ctx context.Context) error {
	s.pool = pool.New(s.cfg, s.launcher, s.profiles, s.logger)
	if s.selectorEnabled {
		s.selector = stealth.NewSelector(s.pool, s.selectorOpts...)
	}
	s.logger.Info("session pool initialized",
		"warm_reuse", s.cfg.Pool.WarmReuse, "max_idle", s.cfg.Pool.MaxIdle,
		"tier_selection", s.selectorEnabled)
	return nil
}

// AcquireForRequest 是会话请求入口的选档落地点（tasks 5.6）：装配了选档器则请求
// 经选档（探针/记忆→最小够用档）→ session-pool.Acquire；未接入则回落"调用方显式传
// tier"直接 Acquire。返回请求内升档状态供运行中被拦升档/硬挑战升级人工消费。
//
// 未装配池（Start 前）返回 stealth.ErrNoPool。这是选档接入的唯一装配缝——真实驱动 +
// inbound MCP/gRPC 请求面就绪后（M5）由请求处理器调用；本 change 提供缝并以测试锁定
// 两条路径的路由语义。
func (s *Service) AcquireForRequest(ctx context.Context, req core.IdentityRequest, explicitTier core.Tier) (*stealth.Escalation, error) {
	if s.selector != nil {
		return s.selector.Acquire(ctx, req)
	}
	// 回落显式档位：包一层 Escalation 供上层用同一升档/升级 API（无选档器时不探针/不选档）。
	if s.pool == nil {
		return nil, stealth.ErrNoPool
	}
	fallback := stealth.NewSelector(s.pool)
	return fallback.AcquireExplicit(ctx, req, explicitTier)
}

// ReleaseSession 把会话归还池（orchestration-governance 6.2：Run 终态释放
// 会话配额的装配缝——orchestrator 只持 SessionLease 端口，释放经此单点回到
// session-pool，护栏计数不旁路）。未装配池时无害空转（空池形态，I-6）。
func (s *Service) ReleaseSession(ctx context.Context, sess core.Session) error {
	if s.pool == nil {
		return nil
	}
	return s.pool.Release(ctx, sess)
}

// Stop Drain 全部会话并关闭其底层进程（tasks.md 1.2）。空池时为无害空转，
// 保证 daemon 优雅停止后无残留 Parked 进程（守无泄漏 / 回滚验证）。
func (s *Service) Stop(ctx context.Context) error {
	if s.pool == nil {
		return nil
	}
	n := s.pool.Drain(ctx)
	s.logger.Info("session pool drained", "sessions_closed", n)
	return nil
}
