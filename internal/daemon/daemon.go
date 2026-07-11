package daemon

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"os/signal"
	"syscall"
	"time"
)

// 可区分的退出错误：main 据此决定非零退出码，而不是解析日志文本。
var (
	// ErrShutdownTimeout 表示组件逆序 Stop 未在 shutdown_timeout 内完成。
	ErrShutdownTimeout = errors.New("daemon shutdown timed out")
	// ErrForceKilled 表示 shutdown 等待期间收到第二次信号，立即放弃等待。
	ErrForceKilled = errors.New("daemon force killed by second signal")
)

// Daemon 串起完整生命周期：status server 先监听（启动期即可回答 503）→
// 组件顺序 Start → ready → 等信号 → stopping → 超时受控的逆序 Stop。
type Daemon struct {
	registry        *Registry
	server          *Server
	logger          *slog.Logger
	shutdownTimeout time.Duration
}

func New(reg *Registry, srv *Server, logger *slog.Logger, shutdownTimeout time.Duration) *Daemon {
	if logger == nil {
		logger = slog.Default()
	}
	return &Daemon{
		registry:        reg,
		server:          srv,
		logger:          logger.With("component", "daemon"),
		shutdownTimeout: shutdownTimeout,
	}
}

// Run 是 main 使用的公开入口：封装 signal.Notify 后委托 RunWithSignals。
// 缓冲 2 是为了不丢第二次信号（强杀路径依赖它）。
func (d *Daemon) Run(ctx context.Context) error {
	sigCh := make(chan os.Signal, 2)
	signal.Notify(sigCh, syscall.SIGINT, syscall.SIGTERM)
	defer signal.Stop(sigCh)
	return d.RunWithSignals(ctx, sigCh)
}

// RunWithSignals 接受外部信号通道，使全部信号路径可用纯 Go 单测覆盖，
// 不依赖向真实进程发信号。ctx 取消等价于收到一次优雅停止信号。
func (d *Daemon) RunWithSignals(ctx context.Context, sigs <-chan os.Signal) error {
	if err := d.server.Start(); err != nil {
		return fmt.Errorf("start status server: %w", err)
	}

	if err := d.registry.StartAll(ctx); err != nil {
		// StartAll 已逆序停止先前启动成功的组件；这里只需收掉 server。
		d.server.SetPhase(PhaseStopping)
		_ = d.server.Close()
		return fmt.Errorf("start components: %w", err)
	}

	d.server.SetPhase(PhaseReady)
	d.logger.Info("daemon started",
		"version", d.server.info.Version,
		"listen", d.server.Addr(),
	)

	select {
	case sig := <-sigs:
		d.logger.Info("shutdown signal received", "signal", fmt.Sprint(sig))
	case <-ctx.Done():
		d.logger.Info("context cancelled, shutting down")
	}

	return d.shutdown(sigs)
}

func (d *Daemon) shutdown(sigs <-chan os.Signal) error {
	d.server.SetPhase(PhaseStopping)

	// 与父 ctx 解耦：ctx 取消正是触发 shutdown 的原因之一，
	// 组件 Stop 仍应获得完整的 shutdown_timeout 预算。
	stopCtx, cancel := context.WithTimeout(context.Background(), d.shutdownTimeout)
	defer cancel()

	done := make(chan error, 1)
	go func() {
		done <- d.registry.StopAll(stopCtx)
	}()

	select {
	case err := <-done:
		if err != nil {
			d.logger.Error("component stop failed", "error", err)
			_ = d.server.Close()
			return err
		}
		if err := d.server.Shutdown(stopCtx); err != nil {
			d.logger.Error("status server shutdown failed", "error", err)
		}
		d.logger.Info("daemon stopped")
		return nil
	case <-stopCtx.Done():
		d.logger.Error("shutdown timed out", "timeout", d.shutdownTimeout.String())
		_ = d.server.Close()
		return ErrShutdownTimeout
	case sig := <-sigs:
		d.logger.Error("second signal received, force killing", "signal", fmt.Sprint(sig))
		_ = d.server.Close()
		return ErrForceKilled
	}
}
