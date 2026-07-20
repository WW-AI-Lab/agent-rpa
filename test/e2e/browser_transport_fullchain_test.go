// browser_transport_fullchain_test.go 是 browser-transport-runtime-wiring 的
// process-level 验收：测试只把 praxisd 当作黑盒，经 loopback HTTP REST 工具面
// 驱动探索、结晶与回放，不直接构造 ExploreService、ReplayRunner 或会话租约。
//
// PRAXIS_DRIVER_E2E=1 开启真实 driver-cdp + 真实 Chrome 全链；缺省跳过，保证
// `go test ./...` 不拉起浏览器。PRAXIS_DAEMON_E2E=1 开启无驱动 daemon 回滚验收，
// 验证全部组件正常运行且浏览器工具结构化失败。
package e2e

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/WW-AI-Lab/Agent-RPA/internal/registry"
	"github.com/WW-AI-Lab/Agent-RPA/internal/runmodel"
	"github.com/WW-AI-Lab/Agent-RPA/pkg/skillpkg"
)

const (
	driverGateEnv = "PRAXIS_DRIVER_E2E"
	daemonGateEnv = "PRAXIS_DAEMON_E2E"

	fullchainPageHTML = `<!doctype html>
<html><head><meta charset="utf-8"><title>praxis e2e</title></head>
<body><h1 class="title">机械键盘 K870</h1></body></html>`
)

type daemonProcess struct {
	cmd        *exec.Cmd
	healthAddr string
	apiAddr    string
	dataRoot   string
	output     *syncBuffer
	done       chan error
	stopOnce   sync.Once
	stopErr    error
}

type syncBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (b *syncBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.b.Write(p)
}

func (b *syncBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.b.String()
}

type toolEnvelope struct {
	OK     bool            `json:"ok"`
	Result json.RawMessage `json:"result"`
	Error  json.RawMessage `json:"error"`
}

type openSessionResult struct {
	Session        string `json:"session"`
	BrowserSession string `json:"browser_session"`
}

type closeSessionResult struct {
	Session      string `json:"session"`
	Crystallized bool   `json:"crystallized"`
	SkillRef     string `json:"skill_ref"`
	Version      string `json:"version"`
}

type runSkillResult struct {
	RunID string `json:"run_id"`
	Cost  struct {
		Tokens int64 `json:"tokens"`
	} `json:"cost"`
}

type processEntry struct {
	PID     int
	PPID    int
	Command string
}

type browserEvidence struct {
	Driver processEntry
	Chrome processEntry
	PIDs   []int
}

// TestRealChromeFullChain 验证真实 praxisd 进程经 runtime.driver 装配完成
// REST open_session→act→close_session(save_as)→run_skill 的全链闭环。
func TestRealChromeFullChain(t *testing.T) {
	if os.Getenv(driverGateEnv) == "" {
		t.Skip("真实 Chrome gate 默认跳过；设 PRAXIS_DRIVER_E2E=1 后运行")
	}

	repo := repoRoot(t)
	venvPython := envOrDefault("PRAXIS_DRIVER_E2E_VENV",
		filepath.Join(repo, "drivers", "driver-cdp", ".venv", "bin", "python"))
	chromePath := envOrDefault("PRAXIS_DRIVER_E2E_CHROME",
		"/Applications/Google Chrome.app/Contents/MacOS/Google Chrome")
	requireExecutable(t, venvPython, "driver-cdp venv python；先运行 `make driver-cdp-venv`")
	requireExecutable(t, chromePath, "真实 Chrome；可用 PRAXIS_DRIVER_E2E_CHROME 覆盖")

	page := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = io.WriteString(w, fullchainPageHTML)
	}))
	defer page.Close()

	healthAddr := freeLoopbackAddr(t)
	apiAddr := freeLoopbackAddr(t)
	dataRoot := t.TempDir()
	cfg := fmt.Sprintf(`daemon:
  listen: %q
  shutdown_timeout: "20s"
  log:
    format: "text"
    level: "info"
runtime:
  pool:
    warm_reuse: false
  driver:
    enabled: true
    kind: cdp
    venv_python: %q
    chrome_path: %q
adapters:
  mcp:
    enabled: true
    listen: %q
`, healthAddr, venvPython, chromePath, apiAddr)
	d := startPraxisd(t, cfg, dataRoot, healthAddr, apiAddr)
	assertRunningComponents(t, d, 14)

	ctx, cancel := context.WithTimeout(context.Background(), 120*time.Second)
	defer cancel()

	var opened openSessionResult
	mustToolOK(t, ctx, d, "open_session", map[string]any{
		"domain": "127.0.0.1",
		"intent": "打开本地确定性页面",
		"tier":   "T2",
	}, &opened)
	if opened.Session == "" || opened.BrowserSession == "" {
		t.Fatalf("open_session 返回缺少会话句柄: %+v", opened)
	}

	// 会话保持打开时从本次 daemon 的后代树取证；不使用全局 Chrome 计数，避免
	// 用户已有 Chrome 或 pgrep 权限失败造成假阳性。
	evidence := waitBrowserEvidence(t, d.cmd.Process.Pid, chromePath)
	t.Logf("真实传输证据: driver=cdp driver_pid=%d chrome_pid=%d chrome=%q target=%s",
		evidence.Driver.PID, evidence.Chrome.PID, chromeVersion(t, chromePath), page.URL)

	mustToolOK(t, ctx, d, "act", map[string]any{
		"session": opened.Session,
		"action":  "navigate",
		"intent":  "打开本地页面",
		"url":     page.URL + "/",
	}, nil)

	var closed closeSessionResult
	mustToolOK(t, ctx, d, "close_session", map[string]any{
		"session": opened.Session,
		"save_as": "browser-transport-process-e2e@127.0.0.1",
	}, &closed)
	if !closed.Crystallized || closed.SkillRef == "" || closed.Version == "" {
		t.Fatalf("close_session 未结晶入库: %+v", closed)
	}
	waitPIDsGone(t, evidence.PIDs, 15*time.Second)

	var replayed runSkillResult
	mustToolOK(t, ctx, d, "run_skill", map[string]any{
		"skill_ref": closed.SkillRef + "@" + closed.Version,
		"inputs":    map[string]any{},
		"tier":      "T2",
	}, &replayed)
	if replayed.RunID == "" {
		t.Fatal("run_skill 未返回 run_id")
	}
	if replayed.Cost.Tokens != 0 {
		t.Fatalf("run_skill cost.tokens=%d, want 0（I-4）", replayed.Cost.Tokens)
	}
	assertPersistedRunZeroToken(t, filepath.Join(dataRoot, "praxis.db"), replayed.RunID)

	// 探索和回放各应由 production composition root 拉起一次监督驱动；pool 的
	// warm_reuse=false 保证 REST 返回后会话进程已释放。
	if got := strings.Count(d.output.String(), "驱动子进程已拉起"); got < 2 {
		t.Fatalf("daemon 日志仅记录 %d 次驱动拉起，want >=2（探索+回放）\n%s", got, d.output.String())
	}
	// 回放租约 Release 按 session-pool 契约进入 Parked；warm_reuse=false 只禁用
	// 下次命中，不改变归还时 Parked 语义。此时进程仍必须是 daemon 受管后代，
	// daemon Stop 的 pool.Drain 再负责关闭它，不能误判为孤儿。
	replayEvidence := waitBrowserEvidence(t, d.cmd.Process.Pid, chromePath)
	allBrowserPIDs := append(append([]int{}, evidence.PIDs...), replayEvidence.PIDs...)

	d.stop(t)
	waitPortClosed(t, healthAddr, 10*time.Second)
	waitPortClosed(t, apiAddr, 10*time.Second)
	waitPIDsGone(t, allBrowserPIDs, 10*time.Second)
	t.Logf("process-level 全链通过: skill=%s@%s run_id=%s token_cost=0；目标为本地 httptest，不覆盖真实站点抗检测",
		closed.SkillRef, closed.Version, replayed.RunID)
}

// TestNoDriverDaemonFallback 验证删除 runtime.driver 后真实 daemon 仍完整启动，
// open_session 与 run_skill 都以 JSON 结构化错误诚实失败而不崩溃（I-6）。
func TestNoDriverDaemonFallback(t *testing.T) {
	if os.Getenv(daemonGateEnv) == "" {
		t.Skip("no-driver daemon gate 默认跳过；设 PRAXIS_DAEMON_E2E=1 后运行")
	}

	healthAddr := freeLoopbackAddr(t)
	apiAddr := freeLoopbackAddr(t)
	dataRoot := t.TempDir()
	seedNoDriverSkill(t, filepath.Join(dataRoot, "praxis.db"))
	cfg := fmt.Sprintf(`daemon:
  listen: %q
  shutdown_timeout: "20s"
  log:
    format: "text"
    level: "info"
adapters:
  mcp:
    enabled: true
    listen: %q
`, healthAddr, apiAddr)
	d := startPraxisd(t, cfg, dataRoot, healthAddr, apiAddr)
	assertRunningComponents(t, d, 14)

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	assertStructuredFailure(t, ctx, d, "open_session", map[string]any{
		"domain": "127.0.0.1",
		"tier":   "T2",
	}, "no browser transport driver configured")
	assertStructuredFailure(t, ctx, d, "run_skill", map[string]any{
		"skill_ref": "no-driver-e2e@local@1.0.0",
		"inputs":    map[string]any{},
		"tier":      "T2",
	}, "未装配")
	assertNoDriverChildren(t, d.cmd.Process.Pid)

	// 两次失败后 daemon 仍 ready，证明错误没有把进程或组件状态打崩。
	assertRunningComponents(t, d, 14)
	d.stop(t)
	waitPortClosed(t, healthAddr, 10*time.Second)
	waitPortClosed(t, apiAddr, 10*time.Second)
}

func startPraxisd(t *testing.T, configText, dataRoot, healthAddr, apiAddr string) *daemonProcess {
	t.Helper()
	root := repoRoot(t)
	work := t.TempDir()
	binary := filepath.Join(work, "praxisd-e2e")
	build := exec.Command("go", "build", "-o", binary, "./cmd/praxisd")
	build.Dir = root
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("构建 praxisd e2e 二进制失败: %v\n%s", err, out)
	}
	configPath := filepath.Join(work, "praxis.config")
	if err := os.WriteFile(configPath, []byte(configText), 0o600); err != nil {
		t.Fatalf("写临时 praxis.config: %v", err)
	}

	output := &syncBuffer{}
	cmd := exec.Command(binary, "--config", configPath)
	cmd.Dir = root
	cmd.Env = append(os.Environ(), "PRAXIS_DATA_DIR="+dataRoot)
	cmd.Stdout = output
	cmd.Stderr = output
	if err := cmd.Start(); err != nil {
		t.Fatalf("启动 praxisd 子进程: %v", err)
	}
	d := &daemonProcess{
		cmd: cmd, healthAddr: healthAddr, apiAddr: apiAddr, dataRoot: dataRoot,
		output: output, done: make(chan error, 1),
	}
	go func() { d.done <- cmd.Wait() }()
	t.Cleanup(func() { d.stop(t) })

	waitHTTPReady(t, d, "http://"+healthAddr+"/healthz", 30*time.Second)
	waitHTTPReady(t, d, "http://"+apiAddr+"/api/tools", 30*time.Second)
	return d
}

func (d *daemonProcess) stop(t *testing.T) {
	t.Helper()
	d.stopOnce.Do(func() {
		select {
		case err := <-d.done:
			d.stopErr = fmt.Errorf("praxisd 提前退出: %w\n%s", err, d.output.String())
			return
		default:
		}
		if err := d.cmd.Process.Signal(os.Interrupt); err != nil && !errors.Is(err, os.ErrProcessDone) {
			d.stopErr = fmt.Errorf("向 praxisd 发送 SIGINT: %w", err)
			return
		}
		select {
		case err := <-d.done:
			if err != nil {
				d.stopErr = fmt.Errorf("praxisd 非零退出: %w\n%s", err, d.output.String())
			}
		case <-time.After(30 * time.Second):
			_ = d.cmd.Process.Kill()
			<-d.done
			d.stopErr = fmt.Errorf("praxisd 优雅停止超时，已强杀\n%s", d.output.String())
		}
	})
	if d.stopErr != nil {
		t.Errorf("%v", d.stopErr)
	}
}

func waitHTTPReady(t *testing.T, d *daemonProcess, url string, timeout time.Duration) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	client := newHTTPClient()
	for time.Now().Before(deadline) {
		select {
		case err := <-d.done:
			t.Fatalf("praxisd 就绪前退出: %v\n%s", err, d.output.String())
		default:
		}
		resp, err := client.Get(url)
		if err == nil {
			_ = resp.Body.Close()
			if resp.StatusCode == http.StatusOK {
				return
			}
		}
		time.Sleep(100 * time.Millisecond)
	}
	t.Fatalf("等待 %s 就绪超时\n%s", url, d.output.String())
}

func mustToolOK(t *testing.T, ctx context.Context, d *daemonProcess, tool string, args map[string]any, result any) {
	t.Helper()
	status, body, env, err := callTool(ctx, d.apiAddr, tool, args)
	if err != nil {
		t.Fatalf("REST tool %s 调用失败: %v", tool, err)
	}
	if status != http.StatusOK || !env.OK {
		t.Fatalf("REST tool %s 未成功: status=%d body=%s\ndaemon:\n%s", tool, status, body, d.output.String())
	}
	if result != nil {
		if err := json.Unmarshal(env.Result, result); err != nil {
			t.Fatalf("解码 REST tool %s result: %v body=%s", tool, err, body)
		}
	}
}

func assertStructuredFailure(t *testing.T, ctx context.Context, d *daemonProcess, tool string, args map[string]any, want string) {
	t.Helper()
	status, body, env, err := callTool(ctx, d.apiAddr, tool, args)
	if err != nil {
		t.Fatalf("REST tool %s 调用失败: %v", tool, err)
	}
	if status == http.StatusOK && env.OK {
		t.Fatalf("无驱动时 %s 不应成功: %s", tool, body)
	}
	if !json.Valid(body) || len(env.Error) == 0 {
		t.Fatalf("%s 失败必须是含 error 的 JSON 结构: status=%d body=%s", tool, status, body)
	}
	if !strings.Contains(string(body), want) {
		t.Fatalf("%s 错误未包含 %q: status=%d body=%s", tool, want, status, body)
	}
}

func callTool(ctx context.Context, apiAddr, tool string, args map[string]any) (int, []byte, toolEnvelope, error) {
	var env toolEnvelope
	body, err := json.Marshal(args)
	if err != nil {
		return 0, nil, env, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost,
		"http://"+apiAddr+"/api/tools/"+tool, bytes.NewReader(body))
	if err != nil {
		return 0, nil, env, err
	}
	req.Header.Set("Content-Type", "application/json")
	// open_session/run_skill 包含真实 Chrome 冷启动，不能复用探活用的 2s client
	// deadline；总预算由调用方 ctx 控制并贯穿 HTTP→daemon→driver。
	client := newHTTPClient()
	client.Timeout = 0
	resp, err := client.Do(req)
	if err != nil {
		return 0, nil, env, err
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		return resp.StatusCode, raw, env, err
	}
	if err := json.Unmarshal(raw, &env); err != nil {
		return resp.StatusCode, raw, env, err
	}
	return resp.StatusCode, raw, env, nil
}

func assertRunningComponents(t *testing.T, d *daemonProcess, minimum int) {
	t.Helper()
	resp, err := newHTTPClient().Get("http://" + d.healthAddr + "/statusz")
	if err != nil {
		t.Fatalf("GET /statusz: %v", err)
	}
	defer resp.Body.Close()
	var status struct {
		Components []struct {
			Name  string `json:"name"`
			State string `json:"state"`
		} `json:"components"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&status); err != nil {
		t.Fatalf("decode /statusz: %v", err)
	}
	if len(status.Components) < minimum {
		t.Fatalf("running 组件数=%d, want >=%d: %+v", len(status.Components), minimum, status.Components)
	}
	for _, c := range status.Components {
		if c.State != "running" {
			t.Fatalf("组件 %s 状态=%s, want running", c.Name, c.State)
		}
	}
	t.Logf("daemon components: %d/%d running", len(status.Components), len(status.Components))
}

func waitBrowserEvidence(t *testing.T, daemonPID int, chromePath string) browserEvidence {
	t.Helper()
	deadline := time.Now().Add(20 * time.Second)
	for time.Now().Before(deadline) {
		entries, err := descendantProcesses(daemonPID)
		if err != nil {
			t.Fatalf("读取 praxisd 子进程树失败: %v", err)
		}
		var ev browserEvidence
		for _, p := range entries {
			if strings.Contains(p.Command, "driver_cdp") && ev.Driver.PID == 0 {
				ev.Driver = p
			}
			if isChromeCommand(p.Command, chromePath) {
				ev.PIDs = append(ev.PIDs, p.PID)
				if strings.Contains(p.Command, "--remote-debugging-pipe") && ev.Chrome.PID == 0 {
					ev.Chrome = p
				}
			}
		}
		if ev.Driver.PID != 0 {
			ev.PIDs = append(ev.PIDs, ev.Driver.PID)
		}
		if ev.Driver.PID != 0 && ev.Chrome.PID != 0 {
			if strings.Contains(ev.Chrome.Command, "--headless") {
				t.Fatalf("真实 Chrome gate 不允许 headless: %s", ev.Chrome.Command)
			}
			if strings.Contains(ev.Chrome.Command, "--remote-debugging-port") {
				t.Fatalf("真实 Chrome 不得暴露调试 TCP port: %s", ev.Chrome.Command)
			}
			return ev
		}
		time.Sleep(100 * time.Millisecond)
	}
	t.Fatalf("未在 daemon 子进程树发现 driver_cdp + remote-debugging-pipe Chrome")
	return browserEvidence{}
}

func descendantProcesses(rootPID int) ([]processEntry, error) {
	out, err := exec.Command("ps", "-axo", "pid=,ppid=,command=").Output()
	if err != nil {
		return nil, err
	}
	var all []processEntry
	for _, line := range strings.Split(string(out), "\n") {
		fields := strings.Fields(line)
		if len(fields) < 3 {
			continue
		}
		pid, err1 := strconv.Atoi(fields[0])
		ppid, err2 := strconv.Atoi(fields[1])
		if err1 != nil || err2 != nil {
			continue
		}
		all = append(all, processEntry{PID: pid, PPID: ppid, Command: strings.Join(fields[2:], " ")})
	}
	desc := map[int]bool{rootPID: true}
	changed := true
	for changed {
		changed = false
		for _, p := range all {
			if desc[p.PPID] && !desc[p.PID] {
				desc[p.PID] = true
				changed = true
			}
		}
	}
	var outEntries []processEntry
	for _, p := range all {
		if p.PID != rootPID && desc[p.PID] {
			outEntries = append(outEntries, p)
		}
	}
	return outEntries, nil
}

func assertNoDriverChildren(t *testing.T, daemonPID int) {
	t.Helper()
	entries, err := descendantProcesses(daemonPID)
	if err != nil {
		t.Fatalf("读取 no-driver daemon 子进程树失败: %v", err)
	}
	for _, p := range entries {
		if strings.Contains(p.Command, "driver_cdp") || strings.Contains(p.Command, "praxis-cdp-") {
			t.Fatalf("无驱动配置不得拉起 driver/Chrome 子进程: pid=%d command=%s", p.PID, p.Command)
		}
	}
}

func isChromeCommand(command, chromePath string) bool {
	return strings.Contains(command, chromePath) ||
		(strings.Contains(command, filepath.Base(chromePath)) && strings.Contains(command, "praxis-cdp-"))
}

func waitPIDsGone(t *testing.T, pids []int, timeout time.Duration) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		alive := false
		for _, pid := range pids {
			running, err := pidExists(pid)
			if err != nil {
				t.Fatalf("检查进程 pid=%d 是否退出失败: %v", pid, err)
			}
			if running {
				alive = true
				break
			}
		}
		if !alive {
			return
		}
		time.Sleep(100 * time.Millisecond)
	}
	t.Fatalf("进程未在预算内退出: %v", pids)
}

// pidExists 只把 `ps -p <pid>` 的标准“未找到进程”（exit=1 且 stdout 为空）
// 当作已退出；命令缺失、权限错误、参数错误等执行故障必须上抛，防止取证假阳性。
func pidExists(pid int) (bool, error) {
	out, err := exec.Command("ps", "-p", strconv.Itoa(pid), "-o", "pid=").Output()
	if err == nil {
		return strings.TrimSpace(string(out)) != "", nil
	}
	var exitErr *exec.ExitError
	if errors.As(err, &exitErr) && exitErr.ExitCode() == 1 && strings.TrimSpace(string(out)) == "" {
		return false, nil
	}
	return false, fmt.Errorf("ps -p %d: %w", pid, err)
}

func assertPersistedRunZeroToken(t *testing.T, dbPath, runID string) {
	t.Helper()
	store, err := runmodel.OpenSQLite(dbPath)
	if err != nil {
		t.Fatalf("打开 daemon run-model 取证: %v", err)
	}
	defer store.Close()
	run, err := store.GetRun(context.Background(), runID)
	if err != nil {
		t.Fatalf("读取持久 Run %s: %v", runID, err)
	}
	if run.Status != runmodel.StatusSucceeded || run.TokenCost != 0 {
		t.Fatalf("持久 Run=%s/%d, want succeeded/0", run.Status, run.TokenCost)
	}
}

func seedNoDriverSkill(t *testing.T, dbPath string) {
	t.Helper()
	reg, err := registry.OpenSQLite(dbPath)
	if err != nil {
		t.Fatalf("打开 no-driver fixture registry: %v", err)
	}
	defer reg.Close()
	pkg := skillpkg.SkillPackage{
		Manifest: skillpkg.Manifest{
			SkillRef: "no-driver-e2e@local", Version: "1.0.0", Site: "127.0.0.1",
			Name: "no driver e2e", Description: "验证空池结构化失败", WhenToUse: "仅 e2e",
			Status: skillpkg.StatusDraft,
		},
		IO: skillpkg.IO{Inputs: map[string]skillpkg.InputSpec{}, Secrets: []string{}, OutputSchema: map[string]any{}},
		ActionGraph: skillpkg.ActionGraph{Entry: "n1", Nodes: map[string]skillpkg.Node{
			"n1": {
				Type: skillpkg.NodeNavigate, Intent: "打开本地页",
				Args: &skillpkg.NodeArgs{URL: "http://127.0.0.1/"},
				Assertions: []skillpkg.Assertion{{
					Kind: skillpkg.AssertURLMatches, Expr: `^http://127\.0\.0\.1/`, OnFail: skillpkg.OnFailFail,
				}},
				Next: skillpkg.NextDone,
			},
		}},
		Provenance: skillpkg.Provenance{ExploredBy: skillpkg.ExploredBy{Model: "fixture", At: "2026-07-20T00:00:00Z"}},
	}
	doc, err := json.Marshal(pkg)
	if err != nil {
		t.Fatalf("marshal no-driver fixture: %v", err)
	}
	if _, err := reg.RegisterVersion(context.Background(), doc); err != nil {
		t.Fatalf("注册 no-driver fixture: %v", err)
	}
}

func freeLoopbackAddr(t *testing.T) string {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("分配 loopback 测试端口: %v", err)
	}
	addr := ln.Addr().String()
	if err := ln.Close(); err != nil {
		t.Fatalf("释放 loopback 测试端口: %v", err)
	}
	return addr
}

func waitPortClosed(t *testing.T, addr string, timeout time.Duration) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		conn, err := net.DialTimeout("tcp", addr, 100*time.Millisecond)
		if err != nil {
			return
		}
		_ = conn.Close()
		time.Sleep(100 * time.Millisecond)
	}
	t.Fatalf("监听端口未释放: %s", addr)
}

func newHTTPClient() *http.Client {
	return &http.Client{
		Timeout: 2 * time.Second,
		Transport: &http.Transport{
			DisableKeepAlives: true,
		},
	}
}

func requireExecutable(t *testing.T, path, description string) {
	t.Helper()
	info, err := os.Stat(path)
	if err != nil {
		t.Fatalf("显式开启真实 Chrome gate 后缺少 %s（%s）: %v", description, path, err)
	}
	if info.IsDir() || info.Mode()&0o111 == 0 {
		t.Fatalf("显式开启真实 Chrome gate 后 %s 不是可执行文件（%s）", description, path)
	}
}

func chromeVersion(t *testing.T, chromePath string) string {
	t.Helper()
	out, err := exec.Command(chromePath, "--version").CombinedOutput()
	if err != nil {
		return "unknown (" + err.Error() + ")"
	}
	return strings.TrimSpace(string(out))
}

func envOrDefault(key, fallback string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return fallback
}

// repoRoot 从本测试文件向上定位含 go.mod 的仓库根。
func repoRoot(t *testing.T) string {
	t.Helper()
	_, file, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatal("runtime.Caller 失败")
	}
	dir := filepath.Dir(file)
	for {
		if _, err := os.Stat(filepath.Join(dir, "go.mod")); err == nil {
			return dir
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			t.Fatal("向上未找到 go.mod")
		}
		dir = parent
	}
}
