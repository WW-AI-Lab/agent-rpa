// Package driverproc 是 browser-transport-runtime-wiring 的生产版驱动进程监督器
// （design 接缝 C / D3）：按 runtime.driver 配置以受控子进程方式拉起 BrowserNode
// 驱动（首档 kind=cdp 即 driver-cdp），为其分配 UDS 路径、经 gRPC 建连、探活就绪，
// 并在会话关闭/daemon 停止时 SIGTERM 优雅终止 + 超时强杀兜底，连带清理其 Chrome，
// 不留孤儿进程与调试端口。
//
// I-1：本包只 exec 外部驱动进程 + 经 BrowserNode 契约通信，Go 侧不 import 任何
// 具体驱动实现库；proto↔core 转换归 nodeadapter，本包只消费其 core.BrowserNode。
// 监督器实现 core.Launcher：每次 Launch 对应一个驱动子进程 + 一个 Chrome
// （会话/进程 1:1，暖复用在会话池层，design 接缝 C）。
//
// 本文件冻结对外构造契约（tasks 1.3）；进程拉起/探活/终止实现见 supervisor.go（2.1）。
package driverproc

import (
	"log/slog"

	"github.com/WW-AI-Lab/Agent-RPA/internal/transport/core"
)

// New 用给定驱动配置构造进程监督器（实现 core.Launcher）。构造期只校验并冻结
// 配置形态，不拉起任何进程——真实子进程在每次 Launch 时按会话拉起（接缝 C）。
// cfg.Enabled 应为 true（禁用驱动时装配层不会构造监督器，走空池路径，I-6）。
// logger 为 nil 时用 slog.Default。
func New(cfg core.DriverConfig, logger *slog.Logger) (core.Launcher, error) {
	return NewWithRuntime(cfg, core.DefaultRuntimeConfig(), logger)
}

// NewWithRuntime 在保留 New 的既有构造契约之上，允许装配层把完整运行时配置
// 交给 lifecycle.Manager。driverproc 只消费其中 Recovery 段；其余 pool/guardrail
// 配置仍由 transport/pool 单点拥有。调用方不需要自定义恢复策略时继续使用 New。
func NewWithRuntime(cfg core.DriverConfig, runtimeCfg core.RuntimeConfig, logger *slog.Logger) (core.Launcher, error) {
	if logger == nil {
		logger = slog.Default()
	}
	return newSupervisorWithRuntime(cfg, runtimeCfg, logger)
}
