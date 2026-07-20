// Package invariants 存放架构不变量守护测试（bootstrap-praxisd-skeleton 任务 5.1–5.3）。
// 这些测试跨包装配完整 daemon，守护 I-4/I-5/I-6：与单元测试分开放在 test/ 下，
// 避免把"全局不变量"断言散落进各实现包。
package invariants

import (
	"bytes"
	"context"
	"errors"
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

	browsernode "github.com/WW-AI-Lab/Agent-RPA/api/proto"
	"github.com/WW-AI-Lab/Agent-RPA/internal/batch"
	"github.com/WW-AI-Lab/Agent-RPA/internal/cognition"
	"github.com/WW-AI-Lab/Agent-RPA/internal/config"
	"github.com/WW-AI-Lab/Agent-RPA/internal/crystallizer"
	"github.com/WW-AI-Lab/Agent-RPA/internal/daemon"
	"github.com/WW-AI-Lab/Agent-RPA/internal/interpreter"
	"github.com/WW-AI-Lab/Agent-RPA/internal/locator"
	"github.com/WW-AI-Lab/Agent-RPA/internal/observability"
	"github.com/WW-AI-Lab/Agent-RPA/internal/orchestrator"
	"github.com/WW-AI-Lab/Agent-RPA/internal/policy"
	"github.com/WW-AI-Lab/Agent-RPA/internal/recorder"
	"github.com/WW-AI-Lab/Agent-RPA/internal/registry"
	"github.com/WW-AI-Lab/Agent-RPA/internal/runmodel"
	"github.com/WW-AI-Lab/Agent-RPA/internal/selfheal"
	"github.com/WW-AI-Lab/Agent-RPA/internal/transport"
	"github.com/WW-AI-Lab/Agent-RPA/internal/transport/core"
	"github.com/WW-AI-Lab/Agent-RPA/internal/vault"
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

	// M4 治理面装配与 main.go 对齐（orchestration-governance 任务 6.2）：
	// registry/runmodel/policy/vault/observability 共库、真实实现替换占位。
	obsOpts, err := observability.ParseOptions(cfg.Observability)
	if err != nil {
		t.Fatalf("observability 配置校验失败: %v", err)
	}
	govDB, err := registry.OpenSQLiteDB(":memory:")
	if err != nil {
		t.Fatalf("治理面存储初始化失败: %v", err)
	}
	regStore, err := registry.NewSQLiteOn(govDB)
	if err != nil {
		t.Fatalf("注册表存储初始化失败: %v", err)
	}
	runStore, err := runmodel.NewStoreOn(govDB)
	if err != nil {
		t.Fatalf("runmodel 存储初始化失败: %v", err)
	}
	vaultStore, err := vault.NewStoreOn(govDB)
	if err != nil {
		t.Fatalf("vault 存储初始化失败: %v", err)
	}
	redactor := vault.NewRedactor()
	broker := vault.NewBroker(vault.NewVault(vaultStore, nil), redactor)
	policyStore, err := policy.NewStoreOn(govDB)
	if err != nil {
		t.Fatalf("policy 存储初始化失败: %v", err)
	}
	policySvc := policy.New(policy.WithStore(policyStore))
	obsRunStore, err := observability.NewRunStoreOn(govDB, redactor.Redact)
	if err != nil {
		t.Fatalf("observability 存储初始化失败: %v", err)
	}
	obsSvc := observability.New(
		observability.WithRunStore(obsRunStore),
		observability.WithMonitor(observability.NewMonitor(runStore, obsOpts)),
		observability.WithTrustUpdater(observability.NewTrustUpdater(runStore, regStore, obsRunStore, obsOpts)),
		observability.WithArtifactGC(observability.NewArtifactGC(t.TempDir(),
			observability.NewRunModelStateView(runStore), obsOpts)),
	)
	transportSvc := transport.New(core.DefaultRuntimeConfig(), logger)
	rm := orchestrator.NewRunManager(runStore,
		&invPolicyGate{engine: policySvc.Engine()},
		&invTransportBroker{svc: transportSvc},
		invNoDriverReplay{},
	)

	// 探索链路装配与 main.go 对齐（explore-record-crystallize 任务 1.2/4.7）。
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
		batch.New(),
		registry.NewWithStore(regStore),
		interpreter.New(),
		selfheal.NewService(),
		locator.New(),
		policySvc,
		vault.New(vault.WithBroker(broker)),
		obsSvc,
		transportSvc,
		orchestrator.New(
			orchestrator.WithExplore(exploreSvc),
			orchestrator.WithRunManager(rm),
			orchestrator.WithScheduler(orchestrator.NewScheduler(rm)),
			orchestrator.WithWorkQueue(orchestrator.NewWorkQueue(rm, orchestrator.QueueConfig{})),
		),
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

// ---- M4 治理端口适配（镜像 cmd/praxisd/governance.go 的装配语义）----

type invPolicyGate struct{ engine *policy.Engine }

func (g *invPolicyGate) Admit(ctx context.Context, req orchestrator.AdmissionRequest) (orchestrator.AdmissionDecision, error) {
	d := g.engine.Admit(ctx, policy.AdmissionRequest{
		RunID:          req.RunID,
		Mode:           req.Mode,
		Domain:         req.Domain,
		HighRiskAction: req.HighRisk,
		Trigger:        policy.TriggerKind(req.Origin),
	})
	if d.NeedsApproval {
		return orchestrator.AdmissionDecision{Admitted: true, Reason: d.Reason}, nil
	}
	return orchestrator.AdmissionDecision{Admitted: d.Admitted, Reason: d.Reason}, nil
}

type invTransportBroker struct{ svc *transport.Service }

func (b *invTransportBroker) Acquire(ctx context.Context, req orchestrator.AcquireRequest) (orchestrator.SessionLease, error) {
	esc, err := b.svc.AcquireForRequest(ctx, core.IdentityRequest{
		Domain:   req.Domain,
		Identity: req.Identity.Seed,
		Profile:  req.Identity.Profile,
	}, core.TierUnspecified)
	if err != nil {
		return nil, err
	}
	return &invLease{svc: b.svc, sess: esc.Session()}, nil
}

type invLease struct {
	svc  *transport.Service
	sess core.Session
}

func (l *invLease) ID() string {
	if l.sess != nil {
		return l.sess.ID()
	}
	return ""
}

func (l *invLease) Release(ctx context.Context) error {
	if l.sess != nil {
		return l.svc.ReleaseSession(ctx, l.sess)
	}
	return nil
}

func (l *invLease) BrowserSession() (browsernode.BrowserNodeClient, *browsernode.SessionHandle, *browsernode.PageRef) {
	if l.sess == nil {
		return nil, nil, nil
	}
	node := l.sess.Node()
	if node == nil {
		return nil, nil, nil
	}
	raw, ok := node.(interface {
		RawClient() browsernode.BrowserNodeClient
	})
	if !ok || raw.RawClient() == nil {
		return nil, nil, nil
	}
	h := l.sess.Handle()
	p := l.sess.Page()
	var page *browsernode.PageRef
	if p.ID != "" {
		page = &browsernode.PageRef{Id: p.ID}
	}
	return raw.RawClient(), &browsernode.SessionHandle{Id: h.ID}, page
}

type invNoDriverReplay struct{}

func (invNoDriverReplay) Replay(ctx context.Context, req orchestrator.ReplayRequest) (*orchestrator.ReplayResult, error) {
	return nil, errors.New("invariants: 未装配传输驱动，回放不可用")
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
