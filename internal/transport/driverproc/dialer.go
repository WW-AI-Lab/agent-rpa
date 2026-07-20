// dialer.go 提供探索链路的真实 NodeDialer（browser-transport-runtime-wiring
// design D5）：每次拨号拉起一个驱动子进程 + Chrome，经 UDS 建连、探活就绪后
// 返回契约客户端；release 连带 SIGTERM 终止子进程（无孤儿）并关闭连接。
//
// 与会话池的 core.Launcher 共享 spawn/探活内部逻辑，但探索链路自持会话
// （LaunchSession/CloseSession 由探索侧原语发起），故 dialer 不经 lifecycle
// Warming 自检门——它只负责"拉起驱动 + 交出可用客户端"，会话生命周期归探索侧。
package driverproc

import (
	"context"
	"errors"

	browsernode "github.com/WW-AI-Lab/Agent-RPA/api/proto"
	"log/slog"

	transport "github.com/WW-AI-Lab/Agent-RPA/internal/transport"
	"github.com/WW-AI-Lab/Agent-RPA/internal/transport/core"
)

// NewDialer 用给定驱动配置构造探索链路拨号器。返回的是无名 func 类型，可直接
// 赋给 orchestrator.NodeDialer 与 transport.DialFunc（二者同底层签名）而无需
// 转换。构造期只校验配置形态，不拉起任何进程——真实子进程在每次拨号时拉起
// （与监督器 Launch 同源）。装配点用它替换 orchestrator.NoTransportDialer（启用
// 驱动分支）。
func NewDialer(cfg core.DriverConfig, logger *slog.Logger) (func(ctx context.Context) (browsernode.BrowserNodeClient, func() error, error), error) {
	if logger == nil {
		logger = slog.Default()
	}
	s, err := newSupervisor(cfg, logger)
	if err != nil {
		return nil, err
	}
	return s.dial, nil
}

// dial 拉起驱动子进程并探活就绪，返回契约客户端与终止函数（release 连带
// SIGTERM 终止子进程 + 关闭连接，无孤儿）。任一步失败都先终止已拉起的子进程
// 再返回错误（安全失败，不泄漏进程）。
func (s *supervisor) dial(ctx context.Context) (browsernode.BrowserNodeClient, func() error, error) {
	proc, err := s.spawn()
	if err != nil {
		return nil, nil, err
	}
	s.lastProc.Store(proc)
	s.logger.Info("驱动子进程已拉起（探索链路）", "component", "driverproc", "kind", s.cfg.Kind, "pid", proc.pid, "socket", proc.socket)

	client, release, err := transport.NewUDSDialer(proc.socket)(ctx)
	if err != nil {
		return nil, nil, errors.Join(err, proc.terminate())
	}
	proc.release = release

	if err := s.waitUntilReady(ctx, client, proc); err != nil {
		return nil, nil, errors.Join(err, proc.terminate())
	}
	return client, proc.terminate, nil
}
