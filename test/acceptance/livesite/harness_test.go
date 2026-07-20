package livesite

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

const (
	liveSiteGateEnv = "PRAXIS_LIVESITE_ACCEPTANCE"
	defaultChrome   = "/Applications/Google Chrome.app/Contents/MacOS/Google Chrome"
)

type prerequisiteStatus struct {
	DriverArchive bool
	VenvPython    string
	ChromePath    string
	ChromeVersion string
}

func inspectPrerequisites(t *testing.T) prerequisiteStatus {
	t.Helper()
	root := repoRoot(t)
	status := prerequisiteStatus{
		VenvPython: envOrDefault("PRAXIS_LIVESITE_VENV", filepath.Join(root, "drivers", "driver-cdp", ".venv", "bin", "python")),
		ChromePath: envOrDefault("PRAXIS_LIVESITE_CHROME", defaultChrome),
	}
	matches, err := filepath.Glob(filepath.Join(root, "openspec", "changes", "archive", "*-browser-transport-runtime-wiring"))
	if err != nil {
		t.Fatalf("检查 browser-transport-runtime-wiring 归档: %v", err)
	}
	status.DriverArchive = len(matches) > 0
	if !status.DriverArchive {
		t.Fatalf("blocked-by-dependency: browser-transport-runtime-wiring 尚未归档")
	}
	requireExecutable(t, status.VenvPython, "driver-cdp venv python；先运行 `make driver-cdp-venv`")
	requireExecutable(t, status.ChromePath, "真实 Google Chrome")
	status.ChromeVersion = executableVersion(status.ChromePath)
	return status
}

type synchronizedBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (b *synchronizedBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.b.Write(p)
}

func (b *synchronizedBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.b.String()
}

type daemonHarness struct {
	cmd        *exec.Cmd
	healthAddr string
	apiAddr    string
	dataRoot   string
	output     *synchronizedBuffer
	done       chan error
	stopOnce   sync.Once
	stopErr    error

	responsesMu sync.Mutex
	responses   [][]byte
}

func startDaemon(t *testing.T, prereq prerequisiteStatus, driverEnabled bool) *daemonHarness {
	t.Helper()
	root := repoRoot(t)
	work := t.TempDir()
	binary := filepath.Join(work, "praxisd-livesite")
	build := exec.Command("go", "build", "-o", binary, "./cmd/praxisd")
	build.Dir = root
	if output, err := build.CombinedOutput(); err != nil {
		t.Fatalf("构建 praxisd live-site 二进制失败: %v\n%s", err, output)
	}

	healthAddr, apiAddr := freeLoopbackAddr(t), freeLoopbackAddr(t)
	dataRoot := filepath.Join(work, "data")
	config := fmt.Sprintf(`daemon:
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
	if driverEnabled {
		config += fmt.Sprintf(`runtime:
  pool:
    warm_reuse: false
  driver:
    enabled: true
    kind: cdp
    venv_python: %q
    chrome_path: %q
`, prereq.VenvPython, prereq.ChromePath)
	}
	configPath := filepath.Join(work, "praxis.config")
	if err := os.WriteFile(configPath, []byte(config), 0o600); err != nil {
		t.Fatalf("写临时 praxis.config: %v", err)
	}

	output := &synchronizedBuffer{}
	cmd := exec.Command(binary, "--config", configPath)
	cmd.Dir = root
	cmd.Env = append(os.Environ(), "PRAXIS_DATA_DIR="+dataRoot)
	cmd.Stdout, cmd.Stderr = output, output
	if err := cmd.Start(); err != nil {
		t.Fatalf("启动 praxisd: %v", err)
	}
	h := &daemonHarness{
		cmd: cmd, healthAddr: healthAddr, apiAddr: apiAddr, dataRoot: dataRoot,
		output: output, done: make(chan error, 1),
	}
	go func() { h.done <- cmd.Wait() }()
	t.Cleanup(func() { h.stop(t) })
	h.waitReady(t, "http://"+healthAddr+"/healthz")
	h.waitReady(t, "http://"+apiAddr+"/api/tools")
	return h
}

func (h *daemonHarness) waitReady(t *testing.T, endpoint string) {
	t.Helper()
	deadline := time.Now().Add(45 * time.Second)
	client := acceptanceHTTPClient(2 * time.Second)
	for time.Now().Before(deadline) {
		select {
		case err := <-h.done:
			t.Fatalf("praxisd 就绪前退出: %v\n%s", err, h.output.String())
		default:
		}
		resp, err := client.Get(endpoint)
		if err == nil {
			_ = resp.Body.Close()
			if resp.StatusCode == http.StatusOK {
				return
			}
		}
		time.Sleep(100 * time.Millisecond)
	}
	t.Fatalf("等待 %s 就绪超时\n%s", endpoint, h.output.String())
}

func (h *daemonHarness) stop(t *testing.T) {
	t.Helper()
	h.stopOnce.Do(func() {
		select {
		case err := <-h.done:
			h.stopErr = fmt.Errorf("praxisd 提前退出: %w\n%s", err, h.output.String())
			return
		default:
		}
		if err := h.cmd.Process.Signal(os.Interrupt); err != nil && !errors.Is(err, os.ErrProcessDone) {
			h.stopErr = fmt.Errorf("停止 praxisd: %w", err)
			return
		}
		select {
		case err := <-h.done:
			if err != nil {
				h.stopErr = fmt.Errorf("praxisd 非零退出: %w\n%s", err, h.output.String())
			}
		case <-time.After(30 * time.Second):
			_ = h.cmd.Process.Kill()
			<-h.done
			h.stopErr = fmt.Errorf("praxisd 优雅停止超时，已强制结束\n%s", h.output.String())
		}
	})
	if h.stopErr != nil {
		t.Errorf("%v", h.stopErr)
	}
}

type toolEnvelope struct {
	OK     bool            `json:"ok"`
	Result json.RawMessage `json:"result"`
	Error  json.RawMessage `json:"error"`
}

func (h *daemonHarness) callTool(ctx context.Context, tool string, args map[string]any) (int, []byte, toolEnvelope, error) {
	body, err := json.Marshal(args)
	if err != nil {
		return 0, nil, toolEnvelope{}, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, "http://"+h.apiAddr+"/api/tools/"+tool, bytes.NewReader(body))
	if err != nil {
		return 0, nil, toolEnvelope{}, err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := acceptanceHTTPClient(90 * time.Second).Do(req)
	if err != nil {
		return 0, nil, toolEnvelope{}, err
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	if err != nil {
		return resp.StatusCode, nil, toolEnvelope{}, err
	}
	h.recordResponse(raw)
	var envelope toolEnvelope
	if err := json.Unmarshal(raw, &envelope); err != nil {
		return resp.StatusCode, raw, envelope, err
	}
	return resp.StatusCode, raw, envelope, nil
}

func (h *daemonHarness) mustToolOK(t *testing.T, ctx context.Context, tool string, args map[string]any, out any) {
	t.Helper()
	status, raw, envelope, err := h.callTool(ctx, tool, args)
	if err != nil || status != http.StatusOK || !envelope.OK {
		t.Fatalf("REST tool %s 未成功: status=%d err=%v body=%s", tool, status, err, raw)
	}
	if out != nil {
		if err := json.Unmarshal(envelope.Result, out); err != nil {
			t.Fatalf("REST tool %s result 解码: %v payload=%s", tool, err, envelope.Result)
		}
	}
}

func (h *daemonHarness) mcpSmoke(t *testing.T, ctx context.Context) {
	t.Helper()
	client := mcp.NewClient(&mcp.Implementation{Name: "live-site-acceptance", Version: "1.0.0"}, nil)
	session, err := client.Connect(ctx, &mcp.StreamableClientTransport{Endpoint: "http://" + h.apiAddr + "/mcp"}, nil)
	if err != nil {
		t.Fatalf("连接 MCP /mcp: %v", err)
	}
	defer session.Close() //nolint:errcheck
	result, err := session.CallTool(ctx, &mcp.CallToolParams{Name: "search_skills", Arguments: map[string]any{"query": "live-site-acceptance-smoke"}})
	if err != nil || result.IsError || len(result.Content) == 0 {
		t.Fatalf("MCP search_skills 冒烟失败: err=%v result=%+v", err, result)
	}
	text, ok := result.Content[0].(*mcp.TextContent)
	if !ok {
		t.Fatalf("MCP search_skills content=%T", result.Content[0])
	}
	h.recordResponse([]byte(text.Text))
	var envelope toolEnvelope
	if err := json.Unmarshal([]byte(text.Text), &envelope); err != nil || !envelope.OK {
		t.Fatalf("MCP search_skills 信封无效: err=%v payload=%s", err, text.Text)
	}
}

func (h *daemonHarness) getWeb(ctx context.Context, path string) (int, []byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://"+h.healthAddr+path, nil)
	if err != nil {
		return 0, nil, err
	}
	resp, err := acceptanceHTTPClient(30 * time.Second).Do(req)
	if err != nil {
		return 0, nil, err
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	if err == nil {
		h.recordResponse(raw)
	}
	return resp.StatusCode, raw, err
}

func (h *daemonHarness) recordResponse(raw []byte) {
	h.responsesMu.Lock()
	defer h.responsesMu.Unlock()
	h.responses = append(h.responses, append([]byte(nil), raw...))
}

func (h *daemonHarness) assertNoSecretPlaintext(t *testing.T) {
	t.Helper()
	sentinel := os.Getenv("PRAXIS_LIVESITE_SECRET_SENTINEL")
	if sentinel == "" {
		return
	}
	h.responsesMu.Lock()
	defer h.responsesMu.Unlock()
	for i, raw := range h.responses {
		if bytes.Contains(raw, []byte(sentinel)) {
			t.Fatalf("I-5 违规：响应 %d 含 PRAXIS_LIVESITE_SECRET_SENTINEL 明文", i)
		}
	}
}

func acceptanceHTTPClient(timeout time.Duration) *http.Client {
	return &http.Client{Timeout: timeout, Transport: &http.Transport{DisableKeepAlives: true}}
}

func freeLoopbackAddr(t *testing.T) string {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("分配 loopback 端口: %v", err)
	}
	addr := listener.Addr().String()
	if err := listener.Close(); err != nil {
		t.Fatalf("释放 loopback 端口: %v", err)
	}
	return addr
}

func requireExecutable(t *testing.T, path, description string) {
	t.Helper()
	info, err := os.Stat(path)
	if err != nil {
		t.Fatalf("缺少 %s（%s）: %v", description, path, err)
	}
	if info.IsDir() || info.Mode()&0o111 == 0 {
		t.Fatalf("%s 不是可执行文件（%s）", description, path)
	}
}

func executableVersion(path string) string {
	out, err := exec.Command(path, "--version").CombinedOutput()
	if err != nil {
		return "unknown"
	}
	return strings.TrimSpace(string(out))
}

func envOrDefault(key, fallback string) string {
	if value := os.Getenv(key); value != "" {
		return value
	}
	return fallback
}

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
