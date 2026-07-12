// mcptools_i5_test.go 守护工具面机密不入入参的全链路否定用例
// （mcp-agent-interface tasks 7.3，spec「工具入参机密守卫（I-5）」）：
//   - 凭据语义位置传明文口令 / Bearer 特征串 → 调用被拒（SECRET_REJECTED）
//     且指明参数路径，明文不出现在响应、日志与状态查询任何出口；
//   - act 的 secret_ref 占位受理：全链路只见 %vault:...% 占位本身；
//   - search_skills/get_skill/diff_skill/run_batch 报告出口无明文。
//
// 装配姿势：真实 13 工具注册表（deps 全空——守卫在 handler 之前触发）+
// 真实组件 Start 于 loopback 随机端口，对真实监听发 HTTP（非 httptest
// 短路），覆盖到与 daemon 一致的传输形态。
package invariants

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"strings"
	"sync"
	"testing"

	"github.com/WW-AI-Lab/Agent-RPA/internal/agenttools"
	"github.com/WW-AI-Lab/Agent-RPA/internal/mcpserver"
)

// i5SyncBuffer 给 bytes.Buffer 加锁：组件 serve goroutine 与测试 goroutine
// 并发写读同一 logger 出口，裸 Buffer 在 -race 下必然触发 data race。
type i5SyncBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *i5SyncBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *i5SyncBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

// startI5Component 装配真实 13 工具注册表（deps 全空）+ mcp-server 组件，
// Start 于 loopback 随机端口；返回 REST base URL 与捕获全部结构化日志的
// buffer。组件经 t.Cleanup 停止。
func startI5Component(t *testing.T) (string, *i5SyncBuffer) {
	t.Helper()
	reg, err := agenttools.NewToolset(agenttools.Deps{})
	if err != nil {
		t.Fatalf("NewToolset: %v", err)
	}
	logs := &i5SyncBuffer{}
	comp := mcpserver.New(mcpserver.Config{
		Enabled:     true,
		Listen:      "127.0.0.1:0",
		MaxSessions: 4,
		MaxRuns:     16,
		AdapterName: mcpserver.DefaultAdapterName,
	}, reg, mcpserver.WithLogger(slog.New(slog.NewTextHandler(logs, nil))))
	if err := comp.Start(context.Background()); err != nil {
		t.Fatalf("Start: %v", err)
	}
	t.Cleanup(func() {
		// 先归还 http.DefaultClient 的空闲长连接：连接池 dial race 可能留下
		// 一条从未发过请求的连接，服务端视其为 StateNew，http.Server.Shutdown
		// 对 StateNew 要等满 5s 才按空闲关闭——恰好耗尽 Stop 的 5s 预算造成
		// 假超时（envelope 测试实测复现过）。
		http.DefaultClient.CloseIdleConnections()
		if err := comp.Stop(context.Background()); err != nil {
			t.Errorf("Stop: %v", err)
		}
	})
	return "http://" + comp.Endpoint(), logs
}

// postI5Tool 对真实监听 POST /api/tools/{name}，返回状态码与完整响应体。
func postI5Tool(t *testing.T, baseURL, tool, body string) (int, string) {
	t.Helper()
	resp, err := http.Post(baseURL+"/api/tools/"+tool, "application/json",
		strings.NewReader(body))
	if err != nil {
		t.Fatalf("POST /api/tools/%s: %v", tool, err)
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatalf("读取响应失败: %v", err)
	}
	return resp.StatusCode, string(raw)
}

// i5Envelope 是断言用的响应线格式投影（与 mcpserver.Response 同形状，
// 本包按黑盒线格式消费而不 import 其内部类型细节）。
type i5Envelope struct {
	OK    bool `json:"ok"`
	Error *struct {
		Code    string `json:"code"`
		Param   string `json:"param"`
		Message string `json:"message"`
	} `json:"error"`
}

func decodeI5Envelope(t *testing.T, body string) i5Envelope {
	t.Helper()
	var env i5Envelope
	if err := json.Unmarshal([]byte(body), &env); err != nil {
		t.Fatalf("响应不是信封 JSON: %v\n%s", err, body)
	}
	return env
}

// assertI5Rejected 断言一次调用被机密守卫拒绝：HTTP 200（信封是业务状态）
// + ok=false + SECRET_REJECTED + param 指明参数路径。
func assertI5Rejected(t *testing.T, status int, body, wantParamSubstr string) {
	t.Helper()
	if status != http.StatusOK {
		t.Fatalf("status = %d, want 200（守卫拒绝是信封业务状态）\n%s", status, body)
	}
	env := decodeI5Envelope(t, body)
	if env.OK {
		t.Fatalf("ok = true, want false: %s", body)
	}
	if env.Error == nil || env.Error.Code != "SECRET_REJECTED" {
		t.Fatalf("error = %+v, want code SECRET_REJECTED", env.Error)
	}
	if !strings.Contains(env.Error.Param, wantParamSubstr) {
		t.Errorf("error.param = %q, 未指明参数路径（want 含 %q）",
			env.Error.Param, wantParamSubstr)
	}
}

// assertI5NoPlaintext 是否定断言本体：明文机密不得出现在任何出口串中。
func assertI5NoPlaintext(t *testing.T, surface, content, plaintext string) {
	t.Helper()
	if strings.Contains(content, plaintext) {
		t.Errorf("I-5 违反：%s 泄漏明文机密 %q", surface, plaintext)
	}
}

// TestI5MCPToolsCredentialPlaintextRejected：用例 A——凭据语义位置
// （inputs.password）传明文口令，调用被拒且指明参数路径；明文不出现在
// 响应体、日志 buffer 与 GET /api/status 任何出口（spec scenario
// 「疑似明文机密入参被拒绝」）。
func TestI5MCPToolsCredentialPlaintextRejected(t *testing.T) {
	const plaintext = "P@ssw0rd123"
	base, logs := startI5Component(t)

	status, body := postI5Tool(t, base, "run_skill",
		`{"skill_ref":"x@y","inputs":{"password":"`+plaintext+`"}}`)
	assertI5Rejected(t, status, body, "password")
	// (a) 响应体整体不含明文（入参不回显，错误串不携带被拒值）。
	assertI5NoPlaintext(t, "响应体", body, plaintext)
	// (b) 捕获的全部结构化日志不含明文（被拒入参不落任何日志/留痕）。
	assertI5NoPlaintext(t, "日志", logs.String(), plaintext)
	// (c) 服务器状态查询出口不含明文。
	statusCode, statusBody := httpGetBody(t, base+"/api/status")
	if statusCode != http.StatusOK {
		t.Fatalf("GET /api/status = %d, want 200", statusCode)
	}
	assertI5NoPlaintext(t, "GET /api/status", statusBody, plaintext)
}

// TestI5MCPToolsBearerTokenRejected：用例 B——非凭据键位置携带 Bearer
// 特征串同样被守卫拒绝（特征扫描不依赖字段名语义），日志无该串。
func TestI5MCPToolsBearerTokenRejected(t *testing.T) {
	const token = "abcdefghijklmnopqrst1234"
	base, logs := startI5Component(t)

	status, body := postI5Tool(t, base, "run_skill",
		`{"inputs":{"note":"Bearer `+token+`"}}`)
	assertI5Rejected(t, status, body, "note")
	assertI5NoPlaintext(t, "响应体", body, token)
	assertI5NoPlaintext(t, "日志", logs.String(), token)
}

// TestI5MCPToolsVaultPlaceholderAccepted：用例 C——act 以 secret_ref 传
// %vault:...% 占位被守卫放行（deps 空时 handler 返回 UNAVAILABLE 信封即
// 证明调用穿过了守卫），且响应与日志中该 vault 路径只以占位本身形态出现
// （spec scenario「vault 占位入参被受理」）。
func TestI5MCPToolsVaultPlaceholderAccepted(t *testing.T) {
	const (
		vaultPath   = "ecom-x.login"
		placeholder = "%vault:" + vaultPath + "%"
	)
	base, logs := startI5Component(t)

	status, body := postI5Tool(t, base, "act",
		`{"session":"run-x","action":"type","ref":1,"secret_ref":"`+placeholder+`"}`)
	if status != http.StatusOK {
		t.Fatalf("status = %d, want 200\n%s", status, body)
	}
	env := decodeI5Envelope(t, body)
	if env.Error != nil && env.Error.Code == "SECRET_REJECTED" {
		t.Fatalf("合法 %%vault:...%% 占位被守卫误拒: %s", body)
	}
	// deps 全空：放行后 handler 以 UNAVAILABLE 诚实失败（I-6），
	// 这是"守卫已放行、调用到达语义层"的证据。
	if env.OK || env.Error == nil || env.Error.Code != "UNAVAILABLE" {
		t.Fatalf("deps 空时 act 应返回 UNAVAILABLE 信封, got %s", body)
	}
	// vault 路径若出现，必须整体是占位形态——不允许剥离 %vault:...% 包装的
	// 变体（那是解引用/变形的征兆）。
	for surface, content := range map[string]string{
		"响应体": body,
		"日志":  logs.String(),
	} {
		if strings.Count(content, vaultPath) != strings.Count(content, placeholder) {
			t.Errorf("I-5 违反：%s 中 vault 路径以非占位形态出现（%q 出现 %d 次，完整占位 %d 次）",
				surface, vaultPath, strings.Count(content, vaultPath),
				strings.Count(content, placeholder))
		}
	}
}

// TestI5MCPToolsReportSurfacesNoPlaintext：用例 D——检索/查看/批量四工具
// 的报告出口否定断言：入参携带 password=<明文> 形态时，无论被拒还是正常
// 处理，响应与日志均不得出现该明文值（spec「工具面的全部日志、审计与
// 返回值出口 MUST 只见 %vault:...% 占位」）。
func TestI5MCPToolsReportSurfacesNoPlaintext(t *testing.T) {
	const plaintext = "Hunter2!"
	base, logs := startI5Component(t)

	cases := []struct {
		tool string
		body string
	}{
		{"search_skills", `{"query":"订单导出 password=` + plaintext + `"}`},
		{"get_skill", `{"skill_ref":"orders@shop.example","version":"password=` + plaintext + `"}`},
		{"diff_skill", `{"skill_ref":"orders@shop.example","from":"password=` + plaintext + `","to":"v2"}`},
		{"run_batch", `{"skill_ref":"orders@shop.example","file":"/tmp/rows-password=` + plaintext + `.csv"}`},
	}
	for _, tc := range cases {
		t.Run(tc.tool, func(t *testing.T) {
			status, body := postI5Tool(t, base, tc.tool, tc.body)
			// 被拒（SECRET_REJECTED 信封）或正常处理（deps 空的 UNAVAILABLE
			// 等信封/协议错误）都合法——不变量只在出口：无明文。
			if status == http.StatusOK {
				env := decodeI5Envelope(t, body)
				if !env.OK && env.Error == nil {
					t.Errorf("ok=false 时必须携带 error 信封: %s", body)
				}
			}
			assertI5NoPlaintext(t, "响应体", body, plaintext)
		})
	}
	assertI5NoPlaintext(t, "日志", logs.String(), plaintext)

	statusCode, statusBody := httpGetBody(t, base+"/api/status")
	if statusCode != http.StatusOK {
		t.Fatalf("GET /api/status = %d, want 200", statusCode)
	}
	assertI5NoPlaintext(t, "GET /api/status", statusBody, plaintext)
}
