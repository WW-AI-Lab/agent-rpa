// supervisor_test.go 用「self-exec 辅助进程」模式验证监督器（tasks 4.1 的
// driverproc 分支）：把测试二进制自身当作驱动子进程重新拉起——TestMain 检出
// 假驱动模式参数时不跑测试，而是按模式扮演驱动（serve=真实 gRPC server 监听
// UDS / hang=启动后不服务 / exit=启动即退出）。这让 spawn→dial→probe→lifecycle
// →terminate 全链在真实子进程上验证，不依赖 Python venv、真实 Chrome 或网络。
//
// drivers/fake 仅在此测试进程内充当契约 server 实现（fake 驱动），生产代码
// （supervisor.go）零具体驱动依赖（I-1）。
package driverproc

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	browsernode "github.com/WW-AI-Lab/Agent-RPA/api/proto"
	"github.com/WW-AI-Lab/Agent-RPA/drivers/fake"
	"github.com/WW-AI-Lab/Agent-RPA/internal/transport/core"
	"github.com/WW-AI-Lab/Agent-RPA/internal/transport/nodeadapter"
)

// fakeModeFlag 是自我拉起时的模式选择参数：监督器会把它作为 cfg.Args 传给
// "驱动命令"（即测试二进制自身），TestMain 据此切换到假驱动角色。
const fakeModeFlag = "--driverproc-fake="

// TestMain 分流：常规 go test 走 m.Run；携带假驱动模式参数（由本包测试经
// 监督器 spawn 自身时传入）则扮演驱动子进程，绝不进入测试框架。
func TestMain(m *testing.M) {
	mode, uds := fakeArgs(os.Args[1:])
	switch mode {
	case "":
		os.Exit(m.Run())
	case "serve":
		runFakeDriver(uds)
	case "serve-recovery-fail":
		runFakeDriverWithServer(uds, &recoveryFailServer{Server: fake.NewServer()})
	case "serve-require-fingerprint":
		runFakeDriverWithServer(uds, &fingerprintRequiredServer{Server: fake.NewServer()})
	case "hang":
		// 启动后不服务：探活只会得到 Unavailable，用于验证就绪超时分支。
		// 输出一行线索供"错误携带子进程输出"断言；SIGTERM 走默认终止行为。
		fmt.Println("driverproc fake: hang mode, not serving")
		time.Sleep(time.Hour)
		os.Exit(0)
	case "exit":
		// 启动即崩溃：验证"子进程在就绪前退出"分支。
		fmt.Println("driverproc fake: exit mode, refusing to serve")
		os.Exit(3)
	case "stubborn-tree":
		runStubbornTree()
	case "stubborn-grandchild":
		signal.Ignore(syscall.SIGTERM)
		time.Sleep(time.Hour)
		os.Exit(0)
	default:
		fmt.Fprintf(os.Stderr, "未知假驱动模式 %q\n", mode)
		os.Exit(2)
	}
}

// fakeArgs 从 argv 提取假驱动模式与监督器追加的 --uds 路径。
func fakeArgs(args []string) (mode, uds string) {
	for i := 0; i < len(args); i++ {
		switch {
		case strings.HasPrefix(args[i], fakeModeFlag):
			mode = strings.TrimPrefix(args[i], fakeModeFlag)
		case args[i] == "--uds" && i+1 < len(args):
			uds = args[i+1]
			i++
		}
	}
	return mode, uds
}

// runFakeDriver 履行驱动启动契约的最小面：监听 --uds 给定的 UDS、注册
// drivers/fake 的 BrowserNode 实现、收到 SIGTERM 优雅退出并打印 "bye"。
func runFakeDriver(uds string) {
	runFakeDriverWithServer(uds, fake.NewServer())
}

func runFakeDriverWithServer(uds string, node browsernode.BrowserNodeServer) {
	if uds == "" {
		fmt.Fprintln(os.Stderr, "缺少 --uds 参数")
		os.Exit(2)
	}
	lis, err := net.Listen("unix", uds)
	if err != nil {
		fmt.Fprintf(os.Stderr, "监听 UDS 失败: %v\n", err)
		os.Exit(2)
	}
	srv := grpc.NewServer()
	browsernode.RegisterBrowserNodeServer(srv, node)

	sigCh := make(chan os.Signal, 1)
	signal.Notify(sigCh, syscall.SIGTERM)
	go func() {
		<-sigCh
		srv.GracefulStop()
	}()

	if err := srv.Serve(lis); err != nil {
		fmt.Fprintf(os.Stderr, "gRPC Serve 失败: %v\n", err)
		os.Exit(2)
	}
	fmt.Println("bye")
	os.Exit(0)
}

// recoveryFailServer 只允许首次 LaunchSession 成功；之后的恢复重建均失败，
// 用来从行为上确认 lifecycle 收到了非默认 Recovery.MaxRetries。
type recoveryFailServer struct {
	*fake.Server
	launches atomic.Int32
}

type fingerprintRequiredServer struct {
	*fake.Server
}

func (s *fingerprintRequiredServer) LaunchSession(ctx context.Context, req *browsernode.LaunchSessionRequest) (*browsernode.LaunchSessionResponse, error) {
	if req.GetFingerprint() == nil || req.GetFingerprint().GetUserAgent() == "" {
		return nil, status.Error(codes.InvalidArgument, "derived fingerprint required")
	}
	return s.Server.LaunchSession(ctx, req)
}

func (s *recoveryFailServer) LaunchSession(ctx context.Context, req *browsernode.LaunchSessionRequest) (*browsernode.LaunchSessionResponse, error) {
	if s.launches.Add(1) > 1 {
		return nil, status.Error(codes.Internal, "fake relaunch rejected")
	}
	return s.Server.LaunchSession(ctx, req)
}

// runStubbornTree 模拟最坏关闭分支：驱动父进程和其 Chrome 类后代都忽略
// SIGTERM。二者处于监督器创建的同一独立进程组，必须被超时后的整组 SIGKILL
// 一并清理。
func runStubbornTree() {
	signal.Ignore(syscall.SIGTERM)
	child := exec.Command(os.Args[0], fakeModeFlag+"stubborn-grandchild")
	child.Stdout = os.Stdout
	child.Stderr = os.Stderr
	if err := child.Start(); err != nil {
		fmt.Fprintf(os.Stderr, "启动 stubborn grandchild 失败: %v\n", err)
		os.Exit(2)
	}
	fmt.Printf("grandchild-pid=%d\n", child.Process.Pid)
	time.Sleep(time.Hour)
	os.Exit(0)
}

// ---------------------------------------------------------------------------
// 测试助手
// ---------------------------------------------------------------------------

func testLogger() *slog.Logger {
	return slog.New(slog.NewTextHandler(io.Discard, nil))
}

// selfExecConfig 把测试二进制自身配置为"驱动命令"（command 定位模式）。
func selfExecConfig(mode string) core.DriverConfig {
	return core.DriverConfig{
		Enabled: true,
		Command: os.Args[0],
		Args:    []string{fakeModeFlag + mode},
	}
}

func testIdentity() core.Identity {
	return core.Identity{Spec: core.IdentitySpec{Profile: "mac-m4-chrome-stable", Seed: "identity-A"}}
}

// assertChildGone 断言子进程已退出且本地资源已回收（无孤儿守卫）。
func assertChildGone(t *testing.T, proc *driverProcess) {
	t.Helper()
	if proc == nil {
		t.Fatal("监督器未记录子进程句柄")
	}
	select {
	case <-proc.waitDone:
	case <-time.After(defaultShutdownTimeout + shutdownSlack):
		t.Fatalf("子进程未在预算内退出（pid=%d）", proc.pid)
	}
	// cmd.Wait 归位即子进程已被回收，kill(pid, 0) 应报 ESRCH（进程不存在）。
	if err := syscall.Kill(proc.pid, 0); err != syscall.ESRCH {
		t.Errorf("子进程 pid=%d 疑似残留：kill(pid,0) 返回 %v，期望 ESRCH", proc.pid, err)
	}
	if _, err := os.Stat(proc.tmpDir); !os.IsNotExist(err) {
		t.Errorf("socket 临时目录未清理：%s（stat 错误 %v）", proc.tmpDir, err)
	}
}

func waitGrandchildPID(t *testing.T, output *lockedBuffer) int {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		for _, line := range strings.Split(output.String(), "\n") {
			if !strings.HasPrefix(line, "grandchild-pid=") {
				continue
			}
			pid, err := strconv.Atoi(strings.TrimPrefix(line, "grandchild-pid="))
			if err != nil || pid <= 0 {
				t.Fatalf("解析 stubborn grandchild pid 失败：%q（%v）", line, err)
			}
			return pid
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("等待 stubborn grandchild pid 超时，子进程输出：%s", output.String())
	return 0
}

func assertPIDGone(t *testing.T, pid int) {
	t.Helper()
	deadline := time.Now().Add(shutdownSlack)
	for time.Now().Before(deadline) {
		if err := syscall.Kill(pid, 0); errors.Is(err, syscall.ESRCH) {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("进程 pid=%d 在强杀后仍存在", pid)
}

// ---------------------------------------------------------------------------
// 用例
// ---------------------------------------------------------------------------

// 缺失定位字段：Enabled=true 但 venv_python/command 均为空必须在构造期失败。
func TestNewSupervisorRequiresLocator(t *testing.T) {
	if _, err := newSupervisor(core.DriverConfig{Enabled: true}, testLogger()); err == nil {
		t.Fatal("期望缺失驱动定位字段时 newSupervisor 返回 error，实际为 nil")
	}
}

func TestNewSupervisorRejectsInvalidProgrammaticDriverConfig(t *testing.T) {
	tests := []struct {
		name     string
		cfg      core.DriverConfig
		contains string
	}{
		{
			name:     "venv 与 command 冲突",
			cfg:      core.DriverConfig{Enabled: true, VenvPython: "/venv/bin/python", Command: "/bin/driver-cdp"},
			contains: "venv_python 与 command 互斥",
		},
		{
			name:     "未消费的 tier_map",
			cfg:      core.DriverConfig{Enabled: true, Command: "/bin/driver-cdp", TierMap: map[string]string{"T1": "cdp"}},
			contains: "runtime.driver.tier_map.T1",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := newSupervisor(tt.cfg, testLogger())
			if err == nil || !strings.Contains(err.Error(), tt.contains) {
				t.Fatalf("newSupervisor 错误=%v, want 包含 %q", err, tt.contains)
			}
		})
	}
}

func TestDriverEnvironmentUsesMinimalAllowlist(t *testing.T) {
	allowed := map[string]string{
		"PATH":    "/usr/bin:/bin",
		"HOME":    "/safe/home",
		"LANG":    "zh_CN.UTF-8",
		"DISPLAY": ":99",
	}
	for key, value := range allowed {
		t.Setenv(key, value)
	}
	secrets := map[string]string{
		"PRAXIS_VAULT_login_password":    "vault-secret",
		"PRAXIS_VAULT_KEY":               "vault-master-key",
		"AWS_SECRET_ACCESS_KEY":          "aws-secret",
		"GOOGLE_APPLICATION_CREDENTIALS": "/secret/google.json",
		"DATABASE_DSN":                   "postgres://secret",
		"OPENAI_API_KEY":                 "openai-secret",
		"SERVICE_TOKEN":                  "service-token",
		"HTTPS_PROXY":                    "http://user:pass@proxy.invalid",
		"LC_TOKEN":                       "locale-shaped-secret",
	}
	for key, value := range secrets {
		t.Setenv(key, value)
	}
	t.Setenv("PRAXIS_CHROME_PATH", "/host/chrome")
	t.Setenv("PYTHONPATH", "/host/python-secret")
	t.Setenv("PYTHONUNBUFFERED", "0")

	assertSafeBase := func(t *testing.T, env []string) map[string]string {
		t.Helper()
		got := envMap(env)
		for key, want := range allowed {
			if got[key] != want {
				t.Errorf("allowlist 环境 %s=%q, want %q", key, got[key], want)
			}
		}
		for key := range secrets {
			if _, ok := got[key]; ok {
				t.Errorf("敏感宿主环境被透传: %s", key)
			}
		}
		for key := range got {
			if _, ok := driverEnvAllowlist[key]; !ok && key != "PRAXIS_CHROME_PATH" && key != "PYTHONPATH" && key != "PYTHONUNBUFFERED" {
				t.Errorf("非 allowlist 环境被透传: %s", key)
			}
		}
		return got
	}

	t.Run("command 显式 chrome 覆盖且不带宿主秘密", func(t *testing.T) {
		got := assertSafeBase(t, commandEnv("/configured/chrome"))
		if got["PRAXIS_CHROME_PATH"] != "/configured/chrome" {
			t.Fatalf("PRAXIS_CHROME_PATH=%q, want 配置覆盖", got["PRAXIS_CHROME_PATH"])
		}
		if _, ok := got["PYTHONPATH"]; ok {
			t.Fatal("command 模式不应继承宿主 PYTHONPATH")
		}
	})

	t.Run("command 未配置 chrome 时不继承宿主值", func(t *testing.T) {
		got := assertSafeBase(t, commandEnv(""))
		if _, ok := got["PRAXIS_CHROME_PATH"]; ok {
			t.Fatal("未配置 chrome_path 时不得继承宿主 PRAXIS_CHROME_PATH")
		}
	})

	t.Run("venv 仅增加受控 Python 环境", func(t *testing.T) {
		got := assertSafeBase(t, venvEnv("/driver", "/configured/chrome"))
		if got["PYTHONPATH"] != "/driver" || got["PYTHONUNBUFFERED"] != "1" {
			t.Fatalf("venv Python 环境未受控覆盖: PYTHONPATH=%q PYTHONUNBUFFERED=%q", got["PYTHONPATH"], got["PYTHONUNBUFFERED"])
		}
		if got["PRAXIS_CHROME_PATH"] != "/configured/chrome" {
			t.Fatalf("PRAXIS_CHROME_PATH=%q, want 配置覆盖", got["PRAXIS_CHROME_PATH"])
		}
	})
}

func envMap(env []string) map[string]string {
	out := make(map[string]string, len(env))
	for _, kv := range env {
		key, value, ok := strings.Cut(kv, "=")
		if ok {
			out[key] = value
		}
	}
	return out
}

func TestLockedBufferKeepsLatestOutputWithinLimit(t *testing.T) {
	buf := &lockedBuffer{}
	large := strings.Repeat("a", maxDriverOutputBytes+128)
	if n, err := buf.Write([]byte(large)); err != nil || n != len(large) {
		t.Fatalf("首次 Write = (%d,%v), want (%d,nil)", n, err, len(large))
	}
	const tail = "diagnostic-tail"
	if n, err := buf.Write([]byte(tail)); err != nil || n != len(tail) {
		t.Fatalf("尾部 Write = (%d,%v), want (%d,nil)", n, err, len(tail))
	}
	got := buf.String()
	if len(got) != maxDriverOutputBytes {
		t.Fatalf("有界输出长度=%d, want %d", len(got), maxDriverOutputBytes)
	}
	if !strings.HasSuffix(got, tail) {
		t.Fatalf("有界输出未保留最新诊断尾部")
	}
}

func TestDriverEnvironmentConfiguredChromePathOverridesHost(t *testing.T) {
	t.Setenv("PRAXIS_CHROME_PATH", "/host/chrome")
	t.Setenv("PYTHONPATH", "/host/python")
	t.Setenv("PYTHONUNBUFFERED", "0")

	for name, env := range map[string][]string{
		"venv":    venvEnv("/driver", "/configured/chrome"),
		"command": commandEnv("/configured/chrome"),
	} {
		t.Run(name, func(t *testing.T) {
			var got []string
			for _, kv := range env {
				if strings.HasPrefix(kv, "PRAXIS_CHROME_PATH=") {
					got = append(got, strings.TrimPrefix(kv, "PRAXIS_CHROME_PATH="))
				}
			}
			if len(got) != 1 || got[0] != "/configured/chrome" {
				t.Fatalf("PRAXIS_CHROME_PATH values=%v, want [/configured/chrome]", got)
			}
		})
	}
}

// 仓库样例允许 venv_python 使用相对路径；监督器必须在切换 cmd.Dir 前把它
// 绝对化，避免相对路径被按驱动目录二次解析。
func TestNewSupervisorNormalizesRelativeVenvPython(t *testing.T) {
	rel := filepath.Join("drivers", "driver-cdp", ".venv", "bin", "python")
	sup, err := newSupervisor(core.DriverConfig{Enabled: true, VenvPython: rel}, testLogger())
	if err != nil {
		t.Fatalf("newSupervisor 失败: %v", err)
	}
	if !filepath.IsAbs(sup.cfg.VenvPython) {
		t.Fatalf("venv_python 未绝对化: %q", sup.cfg.VenvPython)
	}
	want, err := filepath.Abs(rel)
	if err != nil {
		t.Fatalf("filepath.Abs: %v", err)
	}
	if sup.cfg.VenvPython != want {
		t.Fatalf("venv_python = %q, want %q", sup.cfg.VenvPython, want)
	}
}

// venv 定位字段存在但解释器文件缺失时，Launch 必须在 exec 启动期结构化失败，
// 不创建可遗留的子进程。这覆盖 tasks 4.1 的“缺失 venv 分支”。
func TestLaunchMissingVenvFailsBeforeChildStart(t *testing.T) {
	missing := filepath.Join(t.TempDir(), "missing-venv", "bin", "python")
	sup, err := newSupervisor(core.DriverConfig{Enabled: true, VenvPython: missing}, testLogger())
	if err != nil {
		t.Fatalf("newSupervisor 失败: %v", err)
	}
	_, err = sup.Launch(context.Background(), testIdentity(), core.TierT2, nil)
	if err == nil {
		t.Fatal("缺失 venv python 时 Launch 应失败")
	}
	if !strings.Contains(err.Error(), "启动驱动子进程失败") {
		t.Fatalf("错误未指明子进程启动失败: %v", err)
	}
	if proc := sup.lastProc.Load(); proc != nil {
		t.Fatalf("exec.Start 失败后不应记录子进程，got pid=%d", proc.pid)
	}
}

// 强杀守卫必须覆盖整个驱动进程组，而非只回收 fake 驱动父 PID。
func TestTerminateKillsStubbornParentAndGrandchild(t *testing.T) {
	sup, err := newSupervisor(selfExecConfig("stubborn-tree"), testLogger())
	if err != nil {
		t.Fatalf("newSupervisor 失败: %v", err)
	}
	sup.shutdownTimeout = 200 * time.Millisecond
	proc, err := sup.spawn()
	if err != nil {
		t.Fatalf("spawn stubborn tree 失败: %v", err)
	}
	// 即使断言中途失败也直接整组强杀，避免测试自身制造孤儿。
	t.Cleanup(func() { _ = signalProcessGroup(proc.pgid, syscall.SIGKILL) })

	grandchildPID := waitGrandchildPID(t, proc.output)
	if pgid, err := syscall.Getpgid(grandchildPID); err != nil {
		t.Fatalf("读取 grandchild pgid 失败: %v", err)
	} else if pgid != proc.pgid {
		t.Fatalf("grandchild pgid=%d, want 驱动独立进程组 %d", pgid, proc.pgid)
	}

	if err := proc.terminate(); err != nil {
		t.Fatalf("terminate stubborn tree 失败: %v", err)
	}
	assertChildGone(t, proc)
	assertPIDGone(t, grandchildPID)
}

func TestNewWithRuntimePassesRecoveryConfigToLifecycle(t *testing.T) {
	runtimeCfg := core.DefaultRuntimeConfig()
	runtimeCfg.Recovery.MaxRetries = 1
	launcher, err := NewWithRuntime(selfExecConfig("serve-recovery-fail"), runtimeCfg, testLogger())
	if err != nil {
		t.Fatalf("NewWithRuntime 失败: %v", err)
	}
	sup := launcher.(*supervisor)
	if sup.runtimeCfg.Recovery.MaxRetries != 1 {
		t.Fatalf("监督器未保存非默认 recovery 配置: %+v", sup.runtimeCfg.Recovery)
	}

	ctx := context.Background()
	sess, err := launcher.Launch(ctx, testIdentity(), core.TierT2, nil)
	if err != nil {
		t.Fatalf("首次 Launch 失败: %v", err)
	}
	if err := sess.MarkBusy(ctx); err != nil {
		t.Fatalf("MarkBusy 失败: %v", err)
	}
	err = sess.Recover(ctx, core.Checkpoint{URL: "https://example.com/resume"})
	if err == nil || !strings.Contains(err.Error(), "上限 1") {
		t.Fatalf("Recover 未按非默认 MaxRetries=1 执行: %v", err)
	}
	if err := sess.Close(ctx); err != nil {
		t.Fatalf("失败会话 Close 失败: %v", err)
	}
	assertChildGone(t, sup.lastProc.Load())
}

// happy path：spawn 真实子进程 → 探活 → lifecycle Warming（fake SelfCheck
// 自洽）→ Ready 会话；Drain→Close 后子进程退出、无孤儿、临时目录回收。
func TestLaunchReadySessionAndCloseKillsChild(t *testing.T) {
	sup, err := newSupervisor(selfExecConfig("serve"), testLogger())
	if err != nil {
		t.Fatalf("newSupervisor 失败: %v", err)
	}

	ctx := context.Background()
	sess, err := sup.Launch(ctx, testIdentity(), core.TierT2, nil)
	if err != nil {
		t.Fatalf("Launch 失败: %v", err)
	}
	proc := sup.lastProc.Load()

	if sess.ID() == "" {
		t.Error("session.ID() 为空，期望驱动分配的句柄 ID")
	}
	if got := sess.State(); got != core.StateReady {
		t.Errorf("session.State() = %v，期望 Ready", got)
	}
	node := sess.Node()
	if node == nil {
		t.Fatal("session.Node() 为 nil，期望 nodeadapter 适配器")
	}
	adapter, ok := node.(*nodeadapter.Adapter)
	if !ok {
		t.Fatalf("session.Node() 类型为 %T，期望 *nodeadapter.Adapter", node)
	}
	if adapter.RawClient() == nil {
		t.Fatal("RawClient() 为 nil，期望可供回放借用的契约客户端")
	}
	// RawClient 真实可用：经它直接打一发契约 RPC（回放解释器的借用路径）。
	if _, err := adapter.RawClient().Capabilities(ctx, &browsernode.CapabilitiesRequest{}); err != nil {
		t.Errorf("RawClient().Capabilities 失败: %v", err)
	}
	if sess.Handle().ID != sess.ID() {
		t.Errorf("Handle().ID = %q 与 ID() = %q 不一致", sess.Handle().ID, sess.ID())
	}
	// Close 前子进程应存活。
	if err := syscall.Kill(proc.pid, 0); err != nil {
		t.Fatalf("Close 前子进程已消失（pid=%d）: %v", proc.pid, err)
	}

	// 会话池的常规回收路径：Ready→Draining→Parked→Close。
	if err := sess.Drain(ctx); err != nil {
		t.Fatalf("Drain 失败: %v", err)
	}
	if err := sess.Close(ctx); err != nil {
		t.Fatalf("Close 失败: %v", err)
	}
	assertChildGone(t, proc)
}

func TestLaunchInjectsTierDerivedFingerprint(t *testing.T) {
	sup, err := newSupervisor(selfExecConfig("serve-require-fingerprint"), testLogger())
	if err != nil {
		t.Fatalf("newSupervisor 失败: %v", err)
	}
	ctx := context.Background()
	sess, err := sup.Launch(ctx, testIdentity(), core.TierT2, nil)
	if err != nil {
		t.Fatalf("生产监督器未注入档位派生指纹: %v", err)
	}
	if err := sess.Drain(ctx); err != nil {
		t.Fatalf("Drain 失败: %v", err)
	}
	if err := sess.Close(ctx); err != nil {
		t.Fatalf("Close 失败: %v", err)
	}
	assertChildGone(t, sup.lastProc.Load())
}

// Close 的无孤儿优先语义：从 Ready 直接 Close，契约层状态机会报非法起点，
// 但驱动子进程仍必须被终止（错误照常回传，进程不留）。
func TestCloseFromReadyStillKillsChild(t *testing.T) {
	sup, err := newSupervisor(selfExecConfig("serve"), testLogger())
	if err != nil {
		t.Fatalf("newSupervisor 失败: %v", err)
	}

	ctx := context.Background()
	sess, err := sup.Launch(ctx, testIdentity(), core.TierT2, nil)
	if err != nil {
		t.Fatalf("Launch 失败: %v", err)
	}
	proc := sup.lastProc.Load()

	if err := sess.Close(ctx); err == nil {
		t.Error("从 Ready 直接 Close 期望返回状态机非法起点错误，实际为 nil")
	}
	assertChildGone(t, proc)
}

// 探活超时分支：子进程启动后不服务，Launch 须在 readyTimeout 预算内返回
// error（不 hang、不 panic），错误携带子进程输出线索，且子进程被终止。
func TestLaunchProbeTimeoutKillsChild(t *testing.T) {
	sup, err := newSupervisor(selfExecConfig("hang"), testLogger())
	if err != nil {
		t.Fatalf("newSupervisor 失败: %v", err)
	}
	// 缩短就绪预算：hang 模式注定超时，无需等满生产值 30s。
	sup.readyTimeout = 1500 * time.Millisecond

	start := time.Now()
	_, err = sup.Launch(context.Background(), testIdentity(), core.TierT2, nil)
	if err == nil {
		t.Fatal("期望探活超时返回 error，实际 Launch 成功")
	}
	if elapsed := time.Since(start); elapsed > sup.readyTimeout+defaultShutdownTimeout+shutdownSlack {
		t.Errorf("Launch 耗时 %s 超出超时预算", elapsed)
	}
	if !strings.Contains(err.Error(), "等待驱动就绪超时") {
		t.Errorf("错误未标明就绪超时: %v", err)
	}
	if !strings.Contains(err.Error(), "hang mode") {
		t.Errorf("错误未携带子进程输出线索: %v", err)
	}
	assertChildGone(t, sup.lastProc.Load())
}

// 就绪前退出分支：子进程启动即崩溃，Launch 返回携子进程输出的 error。
func TestLaunchChildEarlyExit(t *testing.T) {
	sup, err := newSupervisor(selfExecConfig("exit"), testLogger())
	if err != nil {
		t.Fatalf("newSupervisor 失败: %v", err)
	}
	sup.readyTimeout = 5 * time.Second

	_, err = sup.Launch(context.Background(), testIdentity(), core.TierT2, nil)
	if err == nil {
		t.Fatal("期望子进程早退返回 error，实际 Launch 成功")
	}
	if !strings.Contains(err.Error(), "就绪前退出") {
		t.Errorf("错误未标明子进程早退: %v", err)
	}
	if !strings.Contains(err.Error(), "exit mode") {
		t.Errorf("错误未携带子进程输出线索: %v", err)
	}
	assertChildGone(t, sup.lastProc.Load())
}
