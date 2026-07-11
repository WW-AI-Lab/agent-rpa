// Package invariants 存放架构不变量守护测试（bootstrap-praxisd-skeleton 任务 5.1–5.3）。
// 这些测试跨包装配完整 daemon，守护 I-4/I-5/I-6：与单元测试分开放在 test/ 下，
// 避免把"全局不变量"断言散落进各实现包。
package invariants

import (
	"bytes"
	"context"
	"io"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"sync"
	"syscall"
	"testing"
	"time"

	"Agent-RPA/internal/batch"
	"Agent-RPA/internal/cognition"
	"Agent-RPA/internal/config"
	"Agent-RPA/internal/crystallizer"
	"Agent-RPA/internal/daemon"
	"Agent-RPA/internal/interpreter"
	"Agent-RPA/internal/locator"
	"Agent-RPA/internal/observability"
	"Agent-RPA/internal/orchestrator"
	"Agent-RPA/internal/policy"
	"Agent-RPA/internal/recorder"
	"Agent-RPA/internal/registry"
	"Agent-RPA/internal/selfheal"
	"Agent-RPA/internal/transport"
	"Agent-RPA/internal/transport/core"
	"Agent-RPA/internal/vault"
)

// syncBuffer 给 bytes.Buffer 加锁：daemon 的 HTTP serve goroutine 与
// 生命周期 goroutine 会并发写同一 logger，裸 Buffer 会触发 data race。
type syncBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *syncBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *syncBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

func discardLogger() *slog.Logger {
	return slog.New(slog.NewTextHandler(io.Discard, nil))
}

// writeTempConfig 把 YAML 内容写入临时目录下的 praxis.config，返回路径。
func writeTempConfig(t *testing.T, content string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), config.FileName)
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatalf("写临时配置失败: %v", err)
	}
	return path
}

// assembleDaemon 按 cmd/praxisd/main.go 完全相同的组件清单与顺序装配 daemon。
// 不变量测试必须覆盖"真实装配"而非精简的 fake 组合，否则守护不到二进制形态。
func assembleDaemon(t *testing.T, cfg *config.Config, logger *slog.Logger) (*daemon.Daemon, *daemon.Server) {
	t.Helper()
	reg := daemon.NewRegistry(logger)

	// 探索链路装配与 main.go 对齐（explore-record-crystallize 任务 1.2/4.7）。
	regStore, err := registry.OpenSQLite(":memory:")
	if err != nil {
		t.Fatalf("注册表存储初始化失败: %v", err)
	}
	recorderSvc := recorder.New()
	crystSvc := crystallizer.NewComponent()
	exploreSvc := orchestrator.NewExploreService(
		orchestrator.NoTransportDialer,
		recorderSvc.Traces(),
		&draftCrystallizer{pipeline: crystSvc.Pipeline(), store: regStore},
	)

	components := []daemon.Component{
		cognition.New(),
		recorderSvc,
		crystSvc,
		orchestrator.New(orchestrator.WithExplore(exploreSvc)),
		batch.New(),
		registry.NewWithStore(regStore),
		interpreter.New(),
		selfheal.NewService(),
		locator.New(),
		policy.New(),
		vault.New(),
		observability.New(),
		transport.New(core.DefaultRuntimeConfig(), logger),
	}
	for _, c := range components {
		if err := reg.Register(c); err != nil {
			t.Fatalf("注册组件 %s 失败: %v", c.Name(), err)
		}
	}
	srv := daemon.NewServer(cfg.Daemon.Listen, daemon.StatusInfo{
		Version:             "test",
		CognitionConfigured: cfg.CognitionConfigured(),
	}, reg, logger)
	return daemon.New(reg, srv, logger, cfg.Daemon.ShutdownTimeout.Duration()), srv
}

// startDaemon 在后台运行 RunWithSignals 并等待就绪，返回信号通道与结果通道。
func startDaemon(t *testing.T, d *daemon.Daemon, srv *daemon.Server) (chan<- os.Signal, <-chan error) {
	t.Helper()
	sigs := make(chan os.Signal, 2)
	errCh := make(chan error, 1)
	go func() { errCh <- d.RunWithSignals(context.Background(), sigs) }()
	waitReady(t, srv)
	return sigs, errCh
}

// waitReady 轮询 healthz 直到 200，避免对启动时序做假设（对齐 spec ≤5s 预算）。
func waitReady(t *testing.T, srv *daemon.Server) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		resp, err := http.Get("http://" + srv.Addr() + "/healthz")
		if err == nil {
			resp.Body.Close()
			if resp.StatusCode == http.StatusOK {
				return
			}
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatal("daemon 未在 5s 内就绪")
}

// stopDaemon 发送 SIGTERM 并断言 RunWithSignals 干净返回 nil。
func stopDaemon(t *testing.T, sigs chan<- os.Signal, errCh <-chan error) {
	t.Helper()
	sigs <- syscall.SIGTERM
	select {
	case err := <-errCh:
		if err != nil {
			t.Fatalf("RunWithSignals = %v, want nil", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("daemon 收到信号后未在 5s 内退出")
	}
}

// httpGetBody 请求 daemon 端点并返回状态码与完整 body。
func httpGetBody(t *testing.T, url string) (int, string) {
	t.Helper()
	resp, err := http.Get(url)
	if err != nil {
		t.Fatalf("GET %s 失败: %v", url, err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatalf("读取 %s 响应失败: %v", url, err)
	}
	return resp.StatusCode, string(body)
}

// moduleRoot 从本测试文件位置向上定位 go.mod 所在目录：
// 不硬编码绝对路径，保证测试在任何 checkout 位置可复跑。
func moduleRoot(t *testing.T) string {
	t.Helper()
	_, file, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatal("runtime.Caller 失败，无法定位仓库根")
	}
	dir := filepath.Dir(file)
	for {
		if _, err := os.Stat(filepath.Join(dir, "go.mod")); err == nil {
			return dir
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			t.Fatal("向上遍历未找到 go.mod")
		}
		dir = parent
	}
}
