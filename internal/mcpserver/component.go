// component.go 实现 mcp-server 真实组件（mcp-agent-interface 任务 1.2/2.1，
// spec「inbound MCP Server 组件与占位替换」）：替换 cognition.MCPServerStub
// 的组件位置（Name 保持 "mcp-server"，daemon 装配点占位替换，daemon-runtime
// 生命周期机制零修改）。
//
// 架构边界（design D1）：本包零业务调用边——不 import orchestrator/
// interpreter/registry/batch，工具调用全部转发 agenttools 语义单源；
// 对 cognition 只实现 CallerSessionSource（会话表），无业务调用。
package mcpserver

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"os"
	"time"

	"github.com/WW-AI-Lab/Agent-RPA/internal/agenttools"
	"github.com/WW-AI-Lab/Agent-RPA/internal/daemon"
)

// Component 是 inbound MCP server 组件：MCP 协议面 + 本地 REST 程序化面 +
// 真实会话表，共用一个 loopback/UDS 监听。
type Component struct {
	cfg       Config
	tools     *agenttools.Registry
	sessions  *SessionTable
	logger    *slog.Logger
	runCloser func(ctx context.Context, runID string)

	httpSrv  *http.Server
	listener net.Listener
}

var _ daemon.Component = (*Component)(nil)

// Option 配置组件可注入项。
type Option func(*Component)

// WithLogger 注入结构化日志出口（缺省丢弃）。
func WithLogger(logger *slog.Logger) Option {
	return func(c *Component) { c.logger = logger }
}

// WithRunCloser 注入 Stop 期的 Run 收尾钩子：组件停止时对会话表中尚未
// 释放的每个 run_id 调用（装配层桥接 ExploreService.Abandon——未关闭的
// 低层会话按放弃语义收尾，spec「低层工具 open_session 与 close_session」；
// 非低层会话的 run_id 由钩子实现自行忽略）。
func WithRunCloser(closer func(ctx context.Context, runID string)) Option {
	return func(c *Component) { c.runCloser = closer }
}

// New 构造 mcp-server 组件。tools 是 agenttools 注册表（工具语义单源）。
func New(cfg Config, tools *agenttools.Registry, opts ...Option) *Component {
	c := &Component{
		cfg:      cfg,
		tools:    tools,
		sessions: NewSessionTable(cfg),
		logger:   slog.New(slog.DiscardHandler),
	}
	for _, o := range opts {
		o(c)
	}
	return c
}

func (c *Component) Name() string { return "mcp-server" }

// Sessions 暴露会话表：daemon 装配把它作为 cognition.CallerSessionSource
// 注入 Router（attached 路由生效）；agent-driver-adapters 的回调适配器
// 消费其 CallbackSessionSource 面（tasks 5.3 接线 gate）。
func (c *Component) Sessions() *SessionTable { return c.sessions }

// Start 完成监听（默认 loopback HTTP，可配 UDS）并注册全部工具后才返回
// 成功；监听失败返回错误（daemon 按既有语义中止启动）。显式禁用时照常
// 注册且 Start 成功但不监听，确定性能力零影响（I-6）。
func (c *Component) Start(ctx context.Context) error {
	if !c.cfg.Enabled {
		c.logger.Info("mcp-server disabled by config, not listening",
			"component", c.Name())
		return nil
	}

	mux := http.NewServeMux()
	if err := c.mountMCP(mux); err != nil {
		return fmt.Errorf("mcpserver: 注册 MCP 协议面失败: %w", err)
	}
	c.mountREST(mux)

	ln, err := c.listen()
	if err != nil {
		return err
	}
	c.listener = ln
	c.httpSrv = &http.Server{Handler: mux}

	// goroutine 捕获局部引用：Stop 会把 c.httpSrv 置 nil（daemon 顺序调用
	// Start/Stop，字段本身无并发写，但 serve goroutine 与 Stop 并发读写）。
	srv := c.httpSrv
	go func() {
		if err := srv.Serve(ln); err != nil && !errors.Is(err, http.ErrServerClosed) {
			c.logger.Error("mcp-server serve exited", "component", c.Name(), "error", err)
		}
	}()
	c.logger.Info("mcp-server listening",
		"component", c.Name(), "endpoint", c.Endpoint())
	return nil
}

// Stop 关闭监听、终结全部在场 MCP 会话并清空会话表（幂等）。
func (c *Component) Stop(ctx context.Context) error {
	var err error
	if c.httpSrv != nil {
		// 先禁 keep-alive：client 连接池遗留的 StateNew 空连接会让
		// Shutdown 等满全部预算（假超时）；禁用后空闲连接立即关闭。
		c.httpSrv.SetKeepAlivesEnabled(false)
		shutdownCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
		defer cancel()
		err = c.httpSrv.Shutdown(shutdownCtx)
		if err != nil {
			// 优雅停止超时：硬关闭兜底，不让个别悬挂连接拖住 daemon 停机。
			if cerr := c.httpSrv.Close(); cerr != nil && !errors.Is(cerr, net.ErrClosed) {
				c.logger.Warn("mcp-server 硬关闭兜底", "component", c.Name(), "error", cerr)
			}
		}
		// Shutdown 只关闭 Serve 已登记的 listener；Start 返回与 Serve 启动
		// 之间存在窗口，显式关闭兜底避免泄漏。
		if c.listener != nil {
			if cerr := c.listener.Close(); cerr != nil &&
				!errors.Is(cerr, net.ErrClosed) && err == nil {
				err = cerr
			}
		}
		c.httpSrv = nil
		c.listener = nil
	}
	if c.runCloser != nil {
		for _, runID := range c.sessions.RunIDs() {
			c.runCloser(ctx, runID)
		}
	}
	c.sessions.Clear()
	if c.cfg.UDS != "" {
		_ = os.Remove(c.cfg.UDS)
	}
	return err
}

// Endpoint 返回实际监听端点（REST 状态查询与测试消费）；未监听返回空串。
func (c *Component) Endpoint() string {
	if c.listener == nil {
		return ""
	}
	if c.cfg.UDS != "" {
		return "unix://" + c.cfg.UDS
	}
	return c.listener.Addr().String()
}

// listen 建立 UDS 或 loopback TCP 监听（UDS 配置时优先）。
func (c *Component) listen() (net.Listener, error) {
	if c.cfg.UDS != "" {
		// 残留 socket 文件会让 bind 失败：仅当确认无进程在用时清理。
		if conn, err := net.DialTimeout("unix", c.cfg.UDS, 100*time.Millisecond); err == nil {
			conn.Close()
			return nil, fmt.Errorf("mcpserver: UDS %s 已被其他进程监听", c.cfg.UDS)
		}
		_ = os.Remove(c.cfg.UDS)
		ln, err := net.Listen("unix", c.cfg.UDS)
		if err != nil {
			return nil, fmt.Errorf("mcpserver: UDS 监听失败: %w", err)
		}
		return ln, nil
	}
	ln, err := net.Listen("tcp", c.cfg.Listen)
	if err != nil {
		return nil, fmt.Errorf("mcpserver: 监听 %s 失败: %w", c.cfg.Listen, err)
	}
	return ln, nil
}
