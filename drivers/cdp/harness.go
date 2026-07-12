package cdp

import (
	"bytes"
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/status"

	browsernode "github.com/WW-AI-Lab/Agent-RPA/api/proto"
)

const (
	// readyTimeout 覆盖"冷启动 Python + 拉起 Chrome"的最坏情况；超过即判定
	// 启动失败而非慢，尽早失败并携带子进程输出便于定位。
	readyTimeout = 30 * time.Second
	// probeTimeout 为单次探活 RPC 的预算：本地 UDS 上超过 2s 基本等于未就绪。
	probeTimeout = 2 * time.Second
	// shutdownTimeout 给驱动优雅关闭（含清理其 Chrome 子进程）的窗口，
	// 超过则由 os/exec 强杀，避免测试挂死。
	shutdownTimeout = 10 * time.Second
	// maxUDSPathLen 留在 macOS sockaddr_un.sun_path 上限（约 104 字节）之内。
	maxUDSPathLen = 100
)

// NewHarness 把 Python driver-cdp 作为受控子进程拉起（gRPC over UDS），
// 探活成功后返回已连接的 BrowserNodeClient，签名兼容 contracttest.NewHarness。
//
// venv 缺失时 Skip 而非 Fail：venv 是需手动准备的本机前置条件，不应把
// "环境未就绪"误报为契约违规。
func NewHarness(t *testing.T) browsernode.BrowserNodeClient {
	t.Helper()

	repoRoot := findRepoRoot(t)
	driverDir := filepath.Join(repoRoot, "drivers", "driver-cdp")
	pythonBin := filepath.Join(driverDir, ".venv", "bin", "python")
	if _, err := os.Stat(pythonBin); err != nil {
		t.Skipf("driver-cdp venv python 不存在（%s）：请先在 drivers/driver-cdp 下创建 .venv 并安装依赖（python3 -m venv .venv && .venv/bin/pip install -r requirements.txt）", pythonBin)
	}

	socketPath := newSocketPath(t)

	// 子进程输出统一收进带锁 buffer：启动失败/探活超时时随错误一并打出，
	// 否则 Python 侧 traceback 会随进程消失，无从诊断。
	output := &lockedBuffer{}

	ctx, cancel := context.WithCancel(context.Background())
	cmd := exec.CommandContext(ctx, pythonBin, "-m", "driver_cdp", "--uds", socketPath)
	cmd.Dir = driverDir
	cmd.Stdout = output
	cmd.Stderr = output
	cmd.Env = driverEnv(driverDir)
	// 驱动的启动契约约定 SIGTERM 触发优雅关闭并连带清理 Chrome 子进程，
	// 故 cancel 先发 SIGTERM；WaitDelay 内仍未退出再由 os/exec 强杀。
	cmd.Cancel = func() error { return cmd.Process.Signal(syscall.SIGTERM) }
	cmd.WaitDelay = shutdownTimeout

	if err := cmd.Start(); err != nil {
		cancel()
		t.Fatalf("启动 driver-cdp 子进程失败: %v", err)
	}

	// waitDone 关闭即子进程已退出：探活循环用它检测"启动即崩溃"，清理路径
	// 用它等待优雅退出，二者复用同一次 cmd.Wait（Wait 不可调用两次）。
	waitDone := make(chan struct{})
	var waitErr error
	go func() {
		waitErr = cmd.Wait()
		close(waitDone)
	}()

	t.Cleanup(func() {
		cancel()
		select {
		case <-waitDone:
		case <-time.After(shutdownTimeout + 5*time.Second):
			// 残留守卫（best-effort）：SIGTERM+强杀后仍存活说明进程树泄漏。
			t.Errorf("driver-cdp 子进程在 SIGTERM 与强杀后仍未退出（pid=%d）", cmd.Process.Pid)
		}
		if t.Failed() {
			t.Logf("driver-cdp 子进程输出:\n%s", output.String())
		}
	})

	conn, err := grpc.NewClient(
		"unix:"+socketPath,
		grpc.WithTransportCredentials(insecure.NewCredentials()),
	)
	if err != nil {
		t.Fatalf("创建 gRPC client 失败: %v", err)
	}
	t.Cleanup(func() { _ = conn.Close() })

	client := browsernode.NewBrowserNodeClient(conn)
	waitUntilReady(t, client, waitDone, func() error { return waitErr }, output)
	return client
}

// waitUntilReady 轮询直到驱动在 UDS 上可达。用真实 RPC 而非仅等 socket 文件
// 出现：socket 创建与 gRPC server 就绪之间存在窗口。
//
// 就绪的判据是"收到任何应用层响应"而非"Capabilities 成功"：探活只负责
// 传输层可达性，Capabilities 语义是否符合契约由契约套件断言；否则一个
// 部分实现的驱动会把"契约违规"伪装成"启动超时"，误导排障方向。
func waitUntilReady(t *testing.T, client browsernode.BrowserNodeClient, waitDone <-chan struct{}, waitErr func() error, output *lockedBuffer) {
	t.Helper()

	deadline := time.Now().Add(readyTimeout)
	for {
		select {
		case <-waitDone:
			t.Fatalf("driver-cdp 子进程在就绪前退出: %v\n子进程输出:\n%s", waitErr(), output.String())
		default:
		}

		probeCtx, cancel := context.WithTimeout(context.Background(), probeTimeout)
		_, err := client.Capabilities(probeCtx, &browsernode.CapabilitiesRequest{})
		cancel()
		if err == nil {
			return
		}
		// Unavailable/DeadlineExceeded 表示尚未连上或未在服务；其余错误码
		// 说明请求已抵达应用层，端点可达即就绪。
		if code := status.Code(err); code != codes.Unavailable && code != codes.DeadlineExceeded {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("等待 driver-cdp 就绪超时（%s），最后一次探活错误: %v\n子进程输出:\n%s", readyTimeout, err, output.String())
		}
		time.Sleep(100 * time.Millisecond)
	}
}

// findRepoRoot 从测试工作目录向上找含 go.mod 的目录。不硬编码相对层级，
// 避免包被移动后 harness 静默指向错误路径。
func findRepoRoot(t *testing.T) string {
	t.Helper()

	dir, err := os.Getwd()
	if err != nil {
		t.Fatalf("获取工作目录失败: %v", err)
	}
	for {
		if _, err := os.Stat(filepath.Join(dir, "go.mod")); err == nil {
			return dir
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			t.Fatalf("向上未找到 go.mod，无法定位 repo 根（起点工作目录经逐级上溯）")
		}
		dir = parent
	}
}

// newSocketPath 在临时目录生成短名 socket 路径。UDS 路径受 sun_path 长度
// 限制（macOS 约 104 字节），默认 TMPDIR 派生路径过长时退回 /tmp。
func newSocketPath(t *testing.T) string {
	t.Helper()

	dir, err := os.MkdirTemp("", "praxis-cdp-*")
	if err != nil {
		t.Fatalf("创建临时目录失败: %v", err)
	}
	sock := filepath.Join(dir, "d.sock")
	if len(sock) > maxUDSPathLen {
		_ = os.RemoveAll(dir)
		dir, err = os.MkdirTemp("/tmp", "praxis-cdp-*")
		if err != nil {
			t.Fatalf("在 /tmp 创建临时目录失败: %v", err)
		}
		sock = filepath.Join(dir, "d.sock")
	}
	// 注册顺序早于子进程终止的 cleanup，t.Cleanup 为 LIFO，故实际删除
	// 发生在子进程退出之后，不会从进程脚下抽走 socket。
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	return sock
}

// driverEnv 继承当前环境并强制 PYTHONPATH 指向 driver 目录：cwd 已保证
// driver_cdp 可 import，这里再去掉宿主既有 PYTHONPATH，避免同名包遮蔽被测
// 代码；PYTHONUNBUFFERED 保证诊断输出不因缓冲而丢失。
//
// 契约套件的 SecretRef 场景用固定引用 %vault:login/password% 触发 HumanType
// 的 secret_ref 路径。按 I-5，驱动只认 Vault 里的引用、不接受明文；因此 harness
// 必须为该引用提供 Vault 后端条目（等同于 orchestration 在拉起会话前把机密写入
// Vault）。这里经 driver-cdp 的本地 Vault 后端（环境变量 PRAXIS_VAULT_<path>）
// 预置该条目——纯属"给驱动配好它自己的 Vault"，不放宽契约任何断言：明文仍绝不
// 过 gRPC 边界（req 只带引用、resp 不回流），套件对此的检查照常生效。
func driverEnv(driverDir string) []string {
	env := os.Environ()
	filtered := make([]string, 0, len(env)+3)
	for _, kv := range env {
		if strings.HasPrefix(kv, "PYTHONPATH=") {
			continue
		}
		filtered = append(filtered, kv)
	}
	return append(filtered,
		"PYTHONPATH="+driverDir,
		"PYTHONUNBUFFERED=1",
		// %vault:login/password% → 环境键 PRAXIS_VAULT_login_password。
		"PRAXIS_VAULT_login_password=contract-harness-provisioned-secret",
	)
}

// lockedBuffer 串行化子进程 stdout/stderr 的并发写，并允许失败路径安全读取。
type lockedBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *lockedBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *lockedBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}
