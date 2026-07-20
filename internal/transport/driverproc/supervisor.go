// supervisor.go 实现生产版驱动进程监督器（tasks 2.1）：把 drivers/cdp/harness.go
// 的测试拉起逻辑提炼为生产逻辑（不依赖 *testing.T，失败一律返回 error）——
// 短 UDS 路径分配、exec.CommandContext 拉起驱动子进程、Capabilities 探活循环、
// SIGTERM 优雅终止 + WaitDelay 强杀兜底、子进程输出随错误回传便于定位。
//
// 会话/进程 1:1（design 接缝 C）：每次 Launch 拉起一个独立驱动子进程（驱动再
// 连带管理其 Chrome），会话 Close 时连带终止子进程，不留孤儿；暖复用归会话池
// 层，本包不做多会话复用。
package driverproc

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	browsernode "github.com/WW-AI-Lab/Agent-RPA/api/proto"
	"github.com/WW-AI-Lab/Agent-RPA/internal/fingerprint"
	transport "github.com/WW-AI-Lab/Agent-RPA/internal/transport"
	"github.com/WW-AI-Lab/Agent-RPA/internal/transport/core"
	"github.com/WW-AI-Lab/Agent-RPA/internal/transport/lifecycle"
	"github.com/WW-AI-Lab/Agent-RPA/internal/transport/nodeadapter"
)

// 时序常量与 drivers/cdp/harness.go 对齐：同一驱动、同一启动契约。
const (
	// defaultReadyTimeout 覆盖"冷启动驱动 + 拉起 Chrome"的最坏情况；超过即
	// 判定启动失败而非慢，尽早失败并携带子进程输出便于定位。
	defaultReadyTimeout = 30 * time.Second
	// probeTimeout 为单次探活 RPC 的预算：本地 UDS 上超过 2s 基本等于未就绪。
	probeTimeout = 2 * time.Second
	// probeInterval 是两次探活之间的间隔。
	probeInterval = 100 * time.Millisecond
	// defaultShutdownTimeout 给驱动优雅关闭（含清理其 Chrome 子进程）的窗口，
	// 超过则监督器向独立进程组发 SIGKILL，避免关闭路径挂死或遗留后代。
	defaultShutdownTimeout = 10 * time.Second
	// shutdownSlack 是强杀生效之外的调度冗余：给父进程 Wait 与孤儿收养回收
	// 留出窗口，仍未归位即报告疑似进程树泄漏。
	shutdownSlack = 5 * time.Second
	// maxUDSPathLen 留在 macOS sockaddr_un.sun_path 上限（约 104 字节）之内。
	maxUDSPathLen = 100
	// maxDriverOutputBytes 只保留驱动最近 1 MiB 输出用于失败诊断，避免长会话
	// 或异常高日志量让监督器内存无界增长。
	maxDriverOutputBytes = 1 << 20
)

// supervisor 实现 core.Launcher：每次 Launch 拉起一个驱动子进程并交
// lifecycle.Manager 完成 Warming 自检门，返回受进程监督的 Ready 会话。
type supervisor struct {
	cfg        core.DriverConfig
	runtimeCfg core.RuntimeConfig
	logger     *slog.Logger

	// readyTimeout/shutdownTimeout 从包常量取默认值；字段化仅为包内测试可
	// 缩短预算，生产路径不提供配置面。
	readyTimeout    time.Duration
	shutdownTimeout time.Duration

	// lastProc 记录最近一次拉起的子进程，仅作包内测试的观察点（断言失败
	// 路径也不留孤儿）；生产代码不读取。
	lastProc atomic.Pointer[driverProcess]
}

var _ core.Launcher = (*supervisor)(nil)

// newSupervisor 校验驱动定位字段并冻结配置形态；构造期不拉起任何进程。
func newSupervisor(cfg core.DriverConfig, logger *slog.Logger) (*supervisor, error) {
	return newSupervisorWithRuntime(cfg, core.DefaultRuntimeConfig(), logger)
}

func newSupervisorWithRuntime(cfg core.DriverConfig, runtimeCfg core.RuntimeConfig, logger *slog.Logger) (*supervisor, error) {
	if err := cfg.Validate(); err != nil {
		return nil, fmt.Errorf("driverproc: 非法 runtime.driver 配置: %w", err)
	}
	if !cfg.DriverLocated() {
		return nil, errors.New("driverproc: 驱动定位字段缺失（runtime.driver 需给出 venv_python 或 command 之一）")
	}
	// venv 模式会把 cmd.Dir 切到驱动目录；若继续把配置里的相对
	// venv_python 原样交给 exec，路径会相对新 cwd 再解析一次，例如
	// drivers/driver-cdp/.venv/bin/python 会错误落到
	// drivers/driver-cdp/drivers/driver-cdp/.venv/bin/python。构造期先按 daemon
	// 启动 cwd 绝对化，既与 praxis.config.example 的仓库相对写法兼容，也让
	// 后续 venvDriverDir 的推导稳定。
	if cfg.VenvPython != "" && !filepath.IsAbs(cfg.VenvPython) {
		abs, err := filepath.Abs(cfg.VenvPython)
		if err != nil {
			return nil, fmt.Errorf("driverproc: 解析 runtime.driver.venv_python 绝对路径失败: %w", err)
		}
		cfg.VenvPython = abs
	}
	if cfg.Kind == "" {
		cfg.Kind = core.DefaultDriverKind
	}
	return &supervisor{
		cfg:             cfg,
		runtimeCfg:      runtimeCfg,
		logger:          logger,
		readyTimeout:    defaultReadyTimeout,
		shutdownTimeout: defaultShutdownTimeout,
	}, nil
}

// Launch 执行 spawn → dial → 探活 → lifecycle Warming 自检门。任一步失败都
// 先终止已拉起的子进程再返回错误（无孤儿）；成功返回的会话在 Close 时连带
// 终止其驱动子进程。
func (s *supervisor) Launch(ctx context.Context, id core.Identity, tier core.Tier, proxy *core.ProxySpec) (core.Session, error) {
	proc, err := s.spawn()
	if err != nil {
		return nil, err
	}
	s.lastProc.Store(proc)
	s.logger.Info("驱动子进程已拉起", "component", "driverproc", "kind", s.cfg.Kind, "pid", proc.pid, "socket", proc.socket)

	client, release, err := transport.NewUDSDialer(proc.socket)(ctx)
	if err != nil {
		return nil, errors.Join(fmt.Errorf("driverproc: 创建 gRPC client 失败: %w", err), proc.terminate())
	}
	proc.release = release

	if err := s.waitUntilReady(ctx, client, proc); err != nil {
		return nil, errors.Join(err, proc.terminate())
	}

	// 生产 LaunchSession 必须走控制面唯一的档位/指纹请求构造器：同一完整
	// Identity 经 fingerprint.Engine 单源派生，避免真实 driver 路径退化为无指纹
	// 默认请求而绕过 I-3。driverproc 只做依赖注入，不复制任何转换规则。
	fingerprintEngine := fingerprint.NewEngine()
	adapter := nodeadapter.New(client, nodeadapter.WithLaunchRequestBuilder(
		func(id core.Identity, tier core.Tier, proxy *core.ProxySpec) (*browsernode.LaunchSessionRequest, error) {
			return transport.BuildLaunchRequestForTier(fingerprintEngine, id, tier, proxy)
		},
	))
	// lifecycle 只消费 RuntimeConfig.Recovery；pool/guardrail 等配置仍由会话池
	// 单点拥有。New 保持默认配置兼容，NewWithRuntime 可传入 daemon 的真实配置。
	mgr := lifecycle.New(adapter, s.runtimeCfg, s.logger)
	sess, err := mgr.Launch(ctx, id, tier, proxy)
	if err != nil {
		return nil, errors.Join(err, proc.terminate())
	}
	return &supervisedSession{Session: sess, proc: proc}, nil
}

// spawn 分配短 UDS 路径并拉起驱动子进程。子进程生命周期由内部 ctx 掌管而非
// Launch 的请求 ctx：会话必须活过 Launch 调用本身，终止只由 terminate（会话
// Close 或失败清理）触发。
func (s *supervisor) spawn() (*driverProcess, error) {
	tmpDir, socket, err := newSocketPath()
	if err != nil {
		return nil, err
	}

	// 子进程输出统一收进带锁 buffer：启动失败/探活超时时随错误一并回传，
	// 否则驱动侧 traceback 会随进程消失，无从诊断。
	output := &lockedBuffer{}
	procCtx, cancel := context.WithCancel(context.Background())

	var cmd *exec.Cmd
	if s.cfg.VenvPython != "" {
		// venv 模式固定 `-m driver_cdp`；cfg.Args 追加在 `--uds <socket>` 之后。
		driverDir := venvDriverDir(s.cfg.VenvPython)
		args := append([]string{"-m", "driver_cdp", "--uds", socket}, s.cfg.Args...)
		cmd = exec.CommandContext(procCtx, s.cfg.VenvPython, args...)
		cmd.Dir = driverDir
		cmd.Env = venvEnv(driverDir, s.cfg.ChromePath)
	} else {
		args := append(append([]string{}, s.cfg.Args...), "--uds", socket)
		cmd = exec.CommandContext(procCtx, s.cfg.Command, args...)
		cmd.Env = commandEnv(s.cfg.ChromePath)
	}
	cmd.Stdout = output
	cmd.Stderr = output
	// 为每次驱动建立独立进程组：Chrome 等后代默认继承该组。取消先向整组
	// SIGTERM；terminate 超时后再向整组 SIGKILL，避免只杀 Python 父进程而留下
	// Chrome 孤儿。WaitDelay 保留为 os/exec 对父进程 Wait 的最终保险。
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error { return signalProcessGroup(cmd.Process.Pid, syscall.SIGTERM) }
	cmd.WaitDelay = s.shutdownTimeout

	if err := cmd.Start(); err != nil {
		cancel()
		_ = os.RemoveAll(tmpDir)
		return nil, fmt.Errorf("driverproc: 启动驱动子进程失败: %w", err)
	}

	proc := &driverProcess{
		cancel:          cancel,
		waitDone:        make(chan struct{}),
		output:          output,
		tmpDir:          tmpDir,
		socket:          socket,
		pid:             cmd.Process.Pid,
		pgid:            cmd.Process.Pid,
		shutdownTimeout: s.shutdownTimeout,
	}
	// waitDone 关闭即子进程已退出：探活循环用它检测"启动即崩溃"，terminate
	// 用它等待优雅退出，二者复用同一次 cmd.Wait（Wait 不可调用两次）。
	go func() {
		proc.waitErr = cmd.Wait()
		close(proc.waitDone)
	}()
	return proc, nil
}

// waitUntilReady 轮询直到驱动在 UDS 上可达（从 harness waitUntilReady 提炼为
// 返回 error）。用真实 RPC 而非仅等 socket 文件出现：socket 创建与 gRPC server
// 就绪之间存在窗口。就绪判据是"收到任何应用层响应"而非"Capabilities 成功"：
// 探活只负责传输层可达性，语义正确性由 Warming 自检门与契约套件把关。
func (s *supervisor) waitUntilReady(ctx context.Context, client browsernode.BrowserNodeClient, proc *driverProcess) error {
	deadline := time.Now().Add(s.readyTimeout)
	for {
		select {
		case <-proc.waitDone:
			return fmt.Errorf("driverproc: 驱动子进程在就绪前退出: %v\n子进程输出:\n%s", proc.waitErr, proc.output.String())
		default:
		}

		probeCtx, cancel := context.WithTimeout(ctx, probeTimeout)
		_, err := client.Capabilities(probeCtx, &browsernode.CapabilitiesRequest{})
		cancel()
		if err == nil {
			return nil
		}
		if ctx.Err() != nil {
			// Launch 被取消：Canceled 状态码不可与"应用层已响应"混淆。
			return fmt.Errorf("driverproc: 等待驱动就绪被取消: %w", ctx.Err())
		}
		// Unavailable/DeadlineExceeded 表示尚未连上或未在服务；其余错误码
		// 说明请求已抵达应用层，端点可达即就绪。
		if code := status.Code(err); code != codes.Unavailable && code != codes.DeadlineExceeded {
			return nil
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("driverproc: 等待驱动就绪超时（%s），最后一次探活错误: %v\n子进程输出:\n%s", s.readyTimeout, err, proc.output.String())
		}
		time.Sleep(probeInterval)
	}
}

// ---------------------------------------------------------------------------
// 受监督的子进程句柄与会话包装
// ---------------------------------------------------------------------------

// driverProcess 是一次 Launch 拉起的驱动子进程的受监督句柄。
type driverProcess struct {
	cancel   context.CancelFunc
	waitDone chan struct{}
	waitErr  error // 仅在 waitDone 关闭后可读（channel close 建立 happens-before）
	output   *lockedBuffer
	tmpDir   string
	socket   string
	pid      int
	pgid     int
	release  func() error // gRPC conn 的关闭函数；建连成功后由 Launch 填入

	shutdownTimeout time.Duration
	terminateOnce   sync.Once
	terminateErr    error
}

// terminate 终止驱动进程组并回收其全部本地资源，幂等（sync.Once）。顺序：
// 整组 SIGTERM + cancel 内部 ctx → 等优雅退出 → 超时则整组 SIGKILL → 确认父进程
// Wait 归位且进程组消失 → 关闭 gRPC conn → 清理 socket 临时目录。
func (p *driverProcess) terminate() error {
	p.terminateOnce.Do(func() {
		// 先显式发一次，避免仅依赖 CommandContext watcher 的调度时机；cancel
		// 仍需调用以启动 os/exec 的 WaitDelay 保险。macOS 上组恰好消失的竞态
		// 可能让 kill(-pgid, sig) 短暂返回 EPERM；信号返回值不是最终资源状态，
		// 因此这里以稍后的“父进程已 Wait + 进程组消失”作为成功判据。
		_ = signalProcessGroup(p.pgid, syscall.SIGTERM)
		p.cancel()

		timer := time.NewTimer(p.shutdownTimeout)
		select {
		case <-p.waitDone:
			timer.Stop()
		case <-timer.C:
			_ = signalProcessGroup(p.pgid, syscall.SIGKILL)
			select {
			case <-p.waitDone:
			case <-time.After(shutdownSlack):
				p.terminateErr = errors.Join(p.terminateErr, fmt.Errorf("driverproc: 驱动父进程在整组 SIGKILL 后仍未退出（pid=%d, pgid=%d）", p.pid, p.pgid))
			}
		}

		// 父进程可能已优雅退出但留下忽略 SIGTERM 的后代；再检查一次进程组，
		// 必要时强杀残留并等待内核/收养进程完成回收。
		if processGroupAlive(p.pgid) {
			killErr := signalProcessGroup(p.pgid, syscall.SIGKILL)
			if !waitProcessGroupGone(p.pgid, shutdownSlack) {
				if killErr != nil {
					p.terminateErr = errors.Join(p.terminateErr, fmt.Errorf("driverproc: 清理残留驱动后代失败（pgid=%d）: %w", p.pgid, killErr))
				}
				p.terminateErr = errors.Join(p.terminateErr, fmt.Errorf("driverproc: 驱动进程组在强杀后仍残留（pgid=%d）", p.pgid))
			}
		}
		if p.release != nil {
			_ = p.release()
		}
		_ = os.RemoveAll(p.tmpDir)
	})
	return p.terminateErr
}

// signalProcessGroup 向独立驱动进程组发信号。负 pid 是 POSIX 的进程组寻址；
// ESRCH 表示目标已退出，按幂等终止语义视为成功。
func signalProcessGroup(pgid int, sig syscall.Signal) error {
	if pgid <= 0 {
		return fmt.Errorf("无效 pgid %d", pgid)
	}
	err := syscall.Kill(-pgid, sig)
	if errors.Is(err, syscall.ESRCH) {
		return nil
	}
	return err
}

func processGroupAlive(pgid int) bool {
	if pgid <= 0 {
		return false
	}
	err := syscall.Kill(-pgid, 0)
	return err == nil || errors.Is(err, syscall.EPERM)
}

func waitProcessGroupGone(pgid int, timeout time.Duration) bool {
	deadline := time.Now().Add(timeout)
	for processGroupAlive(pgid) {
		if time.Now().After(deadline) {
			return false
		}
		time.Sleep(10 * time.Millisecond)
	}
	return true
}

// supervisedSession 在 lifecycle 会话之上叠加进程监督。Node()/Handle() 等其余
// core.Session 方法由内嵌会话提供（Node() 返回 nodeadapter 适配器，回放经其
// RawClient 借用客户端），只覆盖 Close 以连带终止驱动子进程。
type supervisedSession struct {
	core.Session
	proc *driverProcess
}

var _ core.Session = (*supervisedSession)(nil)

// Close 先走契约层关闭（内嵌 session.Close → CloseSession，驱动优雅收尾其
// 会话与 Chrome），再终止子进程本身。即便契约层关闭失败（例如状态机起点
// 非法）也照样终止子进程：无孤儿优先于状态机结果。
func (s *supervisedSession) Close(ctx context.Context) error {
	closeErr := s.Session.Close(ctx)
	return errors.Join(closeErr, s.proc.terminate())
}

// ---------------------------------------------------------------------------
// 从 harness 提炼的定位/路径/环境助手
// ---------------------------------------------------------------------------

// newSocketPath 在临时目录生成短名 socket 路径。UDS 路径受 sun_path 长度限制
// （macOS 约 104 字节），默认 TMPDIR 派生路径过长时退回 /tmp。
func newSocketPath() (dir, socket string, err error) {
	dir, err = os.MkdirTemp("", "praxis-drv-*")
	if err != nil {
		return "", "", fmt.Errorf("driverproc: 创建 socket 临时目录失败: %w", err)
	}
	socket = filepath.Join(dir, "d.sock")
	if len(socket) > maxUDSPathLen {
		_ = os.RemoveAll(dir)
		dir, err = os.MkdirTemp("/tmp", "praxis-drv-*")
		if err != nil {
			return "", "", fmt.Errorf("driverproc: 在 /tmp 创建 socket 临时目录失败: %w", err)
		}
		socket = filepath.Join(dir, "d.sock")
	}
	return dir, socket, nil
}

// venvDriverDir 由 venv python 路径推导驱动目录：定位约定为
// <driverDir>/.venv/bin/python（与 drivers/cdp harness 一致），剥三级即得。
func venvDriverDir(venvPython string) string {
	return filepath.Dir(filepath.Dir(filepath.Dir(venvPython)))
}

// venvEnv 从安全最小宿主环境出发，额外固定 PYTHONPATH/PYTHONUNBUFFERED；
// chromePath 非空时经 PRAXIS_CHROME_PATH 明确覆盖。宿主 PRAXIS_VAULT_*、云凭据、
// DSN/token 等不在 allowlist，绝不因启动驱动而跨进程泄漏。
func venvEnv(driverDir, chromePath string) []string {
	filtered := safeDriverBaseEnv()
	filtered = setDriverEnv(filtered, "PYTHONPATH", driverDir)
	filtered = setDriverEnv(filtered, "PYTHONUNBUFFERED", "1")
	if chromePath != "" {
		filtered = setDriverEnv(filtered, "PRAXIS_CHROME_PATH", chromePath)
	}
	return filtered
}

// commandEnv 是直接命令模式的最小环境；仅按需显式注入 PRAXIS_CHROME_PATH。
func commandEnv(chromePath string) []string {
	env := safeDriverBaseEnv()
	if chromePath != "" {
		env = setDriverEnv(env, "PRAXIS_CHROME_PATH", chromePath)
	}
	return env
}

// driverEnvAllowlist 只包含解释器、Chrome 与桌面会话启动所需的非机密系统环境。
// 刻意不含任何 PRAXIS_VAULT_*、*_TOKEN、*_KEY、*_SECRET、*_DSN、代理或云厂商
// 凭据变量；新增继承项必须逐项评估后显式加入。
var driverEnvAllowlist = map[string]struct{}{
	"PATH": {}, "HOME": {}, "TMPDIR": {}, "TMP": {}, "TEMP": {},
	"LANG": {}, "LANGUAGE": {}, "LC_ALL": {}, "LC_ADDRESS": {},
	"LC_COLLATE": {}, "LC_CTYPE": {}, "LC_IDENTIFICATION": {},
	"LC_MEASUREMENT": {}, "LC_MESSAGES": {}, "LC_MONETARY": {},
	"LC_NAME": {}, "LC_NUMERIC": {}, "LC_PAPER": {}, "LC_TELEPHONE": {},
	"LC_TIME": {}, "TZ": {},
	"DISPLAY": {}, "WAYLAND_DISPLAY": {}, "XDG_RUNTIME_DIR": {},
	"DBUS_SESSION_BUS_ADDRESS": {}, "SSL_CERT_FILE": {}, "SSL_CERT_DIR": {},
	"SYSTEMROOT": {}, "WINDIR": {}, "COMSPEC": {}, "PATHEXT": {},
	"USERPROFILE": {}, "APPDATA": {}, "LOCALAPPDATA": {},
}

func safeDriverBaseEnv() []string {
	host := os.Environ()
	filtered := make([]string, 0, len(driverEnvAllowlist))
	for _, kv := range host {
		key, _, ok := strings.Cut(kv, "=")
		if !ok {
			continue
		}
		if _, allowed := driverEnvAllowlist[key]; allowed {
			filtered = append(filtered, kv)
		}
	}
	return filtered
}

// setDriverEnv 用显式配置覆盖同名宿主值，且保证返回列表中同一 key 最多一项。
func setDriverEnv(env []string, key, value string) []string {
	prefix := key + "="
	out := env[:0]
	for _, kv := range env {
		if !strings.HasPrefix(kv, prefix) {
			out = append(out, kv)
		}
	}
	return append(out, prefix+value)
}

// lockedBuffer 串行化子进程 stdout/stderr 的并发写，并允许失败路径安全读取。
type lockedBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *lockedBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	originalLen := len(p)
	if len(p) >= maxDriverOutputBytes {
		b.buf.Reset()
		_, err := b.buf.Write(p[len(p)-maxDriverOutputBytes:])
		return originalLen, err
	}
	if excess := b.buf.Len() + len(p) - maxDriverOutputBytes; excess > 0 {
		b.buf.Next(excess)
	}
	_, err := b.buf.Write(p)
	return originalLen, err
}

func (b *lockedBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}
