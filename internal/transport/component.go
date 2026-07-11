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

	"Agent-RPA/internal/daemon"
	"Agent-RPA/internal/transport/core"
	"Agent-RPA/internal/transport/pool"
)

// Service 是 transport 组件：拥有会话池的启停生命周期。
type Service struct {
	cfg    core.RuntimeConfig
	logger *slog.Logger
	pool   *pool.Pool
}

var _ daemon.Component = (*Service)(nil)

// New 用给定运行时配置创建 transport 组件。本 change 尚无真实驱动，组件以
// "无驱动空池"形态运行：Start 初始化空池、Stop 干净收尾。真实驱动就绪后，
// 由更高层装配 profile→lifecycle→pool 并注入 BrowserNode，本组件结构不变。
func New(cfg core.RuntimeConfig, logger *slog.Logger) *Service {
	if logger == nil {
		logger = slog.Default()
	}
	return &Service{
		cfg:    cfg,
		logger: logger.With("component", "transport"),
	}
}

func (s *Service) Name() string { return "transport" }

// Start 初始化空会话池（tasks.md 1.2）。无驱动时 launcher/profiles 为 nil，
// 池不冷启动新会话，只维护空闲/护栏结构，待真实驱动注入即可投用。
func (s *Service) Start(ctx context.Context) error {
	s.pool = pool.New(s.cfg, nil, nil, s.logger)
	s.logger.Info("session pool initialized",
		"warm_reuse", s.cfg.Pool.WarmReuse, "max_idle", s.cfg.Pool.MaxIdle)
	return nil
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
