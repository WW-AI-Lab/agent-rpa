package daemon

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"sync"
	"sync/atomic"
	"time"
)

// Phase 是 daemon 的健康状态机（starting → ready → stopping）。
// /healthz 只在 ready 阶段返回 200：探针不应在组件未全部就绪
// 或正在退出时把流量导向本进程。
type Phase int32

const (
	PhaseStarting Phase = iota
	PhaseReady
	PhaseStopping
)

// StatusInfo 是 /statusz 需要的静态装配信息。只收布尔与版本号、
// 不收 config 结构本身：statusz 响应中不得出现配置内容与机密明文（I-5）。
type StatusInfo struct {
	Version             string
	CognitionConfigured bool
}

// Server 暴露 GET /healthz 与 GET /statusz。监听地址由调用方传入
// （config 层已完成 loopback/allow_remote 校验，这里不重复判断）。
type Server struct {
	addr      string
	info      StatusInfo
	registry  *Registry
	logger    *slog.Logger
	startedAt time.Time
	now       func() time.Time
	phase     atomic.Int32

	// mu 保护 listener/httpServer：Start 在编排 goroutine 执行，
	// Addr/Shutdown/Close 可能被其他 goroutine（探针、测试）并发调用。
	mu         sync.Mutex
	listener   net.Listener
	httpServer *http.Server
	mounts     []handlerMount

	// wrapListener 见 WithListenerWrapper；nil = 不包装（默认明文 loopback）。
	wrapListener func(net.Listener) net.Listener
}

type handlerMount struct {
	pattern string
	handler http.Handler
}

// ServerOption 只配置 net/http 生命周期内的接缝，不引入业务包依赖。
type ServerOption func(*Server)

// WithHandler 把可选 http.Handler 挂到 daemon 的唯一 ServeMux。调用方负责
// 选择互不重叠的 pattern；nil handler 被忽略以保持禁用 adapter 的兼容性。
func WithHandler(pattern string, handler http.Handler) ServerOption {
	return func(s *Server) {
		if pattern != "" && handler != nil {
			s.mounts = append(s.mounts, handlerMount{pattern: pattern, handler: handler})
		}
	}
}

// WithListenerWrapper 注入监听器包装的装配缝（service-mode 远程 inbound
// 叠加 mTLS 的落点）：Start 建立 TCP 监听后先经 wrap 再 Serve。缺省 nil
// 一切如旧（本地 loopback 明文），daemon-runtime 的组件机制与端点行为
// 零变化——这只是 composition root 的注入点，不是新能力。
func WithListenerWrapper(wrap func(net.Listener) net.Listener) ServerOption {
	return func(s *Server) { s.wrapListener = wrap }
}

func NewServer(addr string, info StatusInfo, reg *Registry, logger *slog.Logger, opts ...ServerOption) *Server {
	if logger == nil {
		logger = slog.Default()
	}
	now := time.Now
	s := &Server{
		addr:      addr,
		info:      info,
		registry:  reg,
		logger:    logger.With("component", "status-server"),
		startedAt: now(),
		now:       now,
	}
	for _, opt := range opts {
		opt(s)
	}
	return s
}

// SetPhase 由生命周期编排驱动；Server 自身不猜测组件状态。
func (s *Server) SetPhase(p Phase) {
	s.phase.Store(int32(p))
}

// Handler 单独导出以便用 httptest 做纯 Go 单测，不占用真实端口。
func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", s.handleHealthz)
	mux.HandleFunc("GET /statusz", s.handleStatusz)
	for _, mount := range s.mounts {
		mux.Handle(mount.pattern, mount.handler)
	}
	return mux
}

// Start 同步完成监听（让地址冲突等错误在启动期即暴露），随后异步 Serve。
func (s *Server) Start() error {
	ln, err := net.Listen("tcp", s.addr)
	if err != nil {
		return fmt.Errorf("listen %s: %w", s.addr, err)
	}
	if s.wrapListener != nil {
		ln = s.wrapListener(ln)
	}
	srv := &http.Server{Handler: s.Handler()}
	s.mu.Lock()
	s.listener = ln
	s.httpServer = srv
	s.mu.Unlock()
	go func() {
		if err := srv.Serve(ln); err != nil && !errors.Is(err, http.ErrServerClosed) {
			s.logger.Error("status server serve failed", "error", err)
		}
	}()
	s.logger.Info("status server listening", "addr", s.Addr())
	return nil
}

// Addr 返回实际监听地址：调用方可传 "127.0.0.1:0" 由内核分配端口（测试友好）。
func (s *Server) Addr() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.listener != nil {
		return s.listener.Addr().String()
	}
	return s.addr
}

// Shutdown 优雅关闭，等待在途请求直到 ctx 取消。
func (s *Server) Shutdown(ctx context.Context) error {
	s.mu.Lock()
	srv := s.httpServer
	s.mu.Unlock()
	if srv == nil {
		return nil
	}
	return srv.Shutdown(ctx)
}

// Close 立即关闭，用于超时/强杀路径：进程即将退出，不再等待在途请求。
func (s *Server) Close() error {
	s.mu.Lock()
	srv := s.httpServer
	s.mu.Unlock()
	if srv == nil {
		return nil
	}
	return srv.Close()
}

func (s *Server) handleHealthz(w http.ResponseWriter, _ *http.Request) {
	if Phase(s.phase.Load()) == PhaseReady {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("ok\n"))
		return
	}
	w.WriteHeader(http.StatusServiceUnavailable)
	_, _ = w.Write([]byte("unavailable\n"))
}

type cognitionStatus struct {
	Configured bool `json:"configured"`
}

type statuszResponse struct {
	Version       string            `json:"version"`
	StartedAt     string            `json:"started_at"`
	UptimeSeconds int64             `json:"uptime_seconds"`
	Components    []ComponentStatus `json:"components"`
	Cognition     cognitionStatus   `json:"cognition"`
}

func (s *Server) handleStatusz(w http.ResponseWriter, _ *http.Request) {
	var components []ComponentStatus
	if s.registry != nil {
		components = s.registry.Statuses()
	}
	resp := statuszResponse{
		Version:       s.info.Version,
		StartedAt:     s.startedAt.Format(time.RFC3339),
		UptimeSeconds: int64(s.now().Sub(s.startedAt) / time.Second),
		Components:    components,
		Cognition:     cognitionStatus{Configured: s.info.CognitionConfigured},
	}
	w.Header().Set("Content-Type", "application/json")
	if err := json.NewEncoder(w).Encode(resp); err != nil {
		s.logger.Error("encode statusz response failed", "error", err)
	}
}
