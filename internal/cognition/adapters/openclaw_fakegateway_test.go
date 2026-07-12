// openclaw_fakegateway_test.go 提供 openclaw 本地 fake gateway（tasks 4.2）：
// 进程内 httptest / UDS listener 承接最小协议面，零真实网络、零 LLM。
// fake 按共享 codec 渲染产物中的 "## Return schema: X" 行反推应答形状——
// 与真实 gateway 一样只见文本，不依赖适配器内部实现细节。
package adapters

import (
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"sync"
	"testing"

	"github.com/WW-AI-Lab/Agent-RPA/internal/cognition"
)

// openclawSchemaLine 从渲染产物中提取 return_schema 声明行。
var openclawSchemaLine = regexp.MustCompile(`## Return schema: (\S+)`)

// openclawValidText 是六 schema 的合法 Agent 文本输出样例（与共享 codec
// 的 wire 形状对齐），fake gateway 的缺省应答来源。
var openclawValidText = map[cognition.ReturnSchema]string{
	cognition.SchemaSubTasks:            `{"items":[{"id":"t1","goal":"open the product page"}]}`,
	cognition.SchemaActionDecision:      `{"action":{"kind":"click","target_ref":"#submit","value":"","is_write_action":false},"rationale":"submit is the only actionable candidate"}`,
	cognition.SchemaLocatorBundle:       `{"locators":[{"strategy":"css","value":"#submit","confidence":0.9}]}`,
	cognition.SchemaActionGraphPatch:    `{"ops":[{"op":"replace","step_idx":1,"action":{"kind":"click","target_ref":"#next","value":"","is_write_action":false}}]}`,
	cognition.SchemaVerdictWithReason:   `{"pass":true,"reason":"order confirmation visible"}`,
	cognition.SchemaNamingAndAssertions: `{"skill_name":"search-and-compare","parameter_names":["keyword"],"assertions":[{"kind":"url","target":"location","expect":"/results"}]}`,
}

// openclawFakeGateway 是可配置的最小协议面 fake：记录收到的请求供断言，
// 行为覆写字段用于制造 usage 缺失、错误状态码、挂起等反例路径。
type openclawFakeGateway struct {
	mu         sync.Mutex
	lastPrompt string
	lastBudget int64
	lastAuth   string

	// model / usage 组装应答信封；usage 为 nil 时应答省略 usage 字段
	// （覆盖"usage 缺失上报零值"条款）。
	model string
	usage map[string]int64
	// textFor 覆写指定 schema 的应答文本；返回 false 时回落缺省样例。
	textFor func(schema cognition.ReturnSchema) (string, bool)
	// failStatus 非 0 时直接以该状态码应答（gateway 故障反例）。
	failStatus int
	// blockUntilCancel 为 true 时挂起到请求 ctx 结束（ctx 取消传播用例）。
	blockUntilCancel bool
}

func newOpenClawFakeGateway() *openclawFakeGateway {
	return &openclawFakeGateway{
		model: "openclaw-fake",
		usage: map[string]int64{"input_tokens": 21, "output_tokens": 8},
	}
}

func (g *openclawFakeGateway) handler(t *testing.T, wantPath string) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != wantPath {
			t.Errorf("fake gateway 收到意外请求: %s %s（期望 POST %s）", r.Method, r.URL.Path, wantPath)
			http.NotFound(w, r)
			return
		}
		var req openclawRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			http.Error(w, "bad request", http.StatusBadRequest)
			return
		}

		g.mu.Lock()
		g.lastPrompt = req.Prompt
		g.lastBudget = req.BudgetTokens
		g.lastAuth = r.Header.Get("Authorization")
		failStatus, block := g.failStatus, g.blockUntilCancel
		model, usage, textFor := g.model, g.usage, g.textFor
		g.mu.Unlock()

		if block {
			<-r.Context().Done()
			return
		}
		if failStatus != 0 {
			http.Error(w, "gateway failure", failStatus)
			return
		}

		schema := cognition.ReturnSchema("")
		if m := openclawSchemaLine.FindStringSubmatch(req.Prompt); m != nil {
			schema = cognition.ReturnSchema(m[1])
		}
		text, ok := "", false
		if textFor != nil {
			text, ok = textFor(schema)
		}
		if !ok {
			text, ok = openclawValidText[schema]
			if !ok {
				t.Errorf("fake gateway 无法从 prompt 识别 return_schema（got %q）", schema)
				http.Error(w, "unknown schema", http.StatusInternalServerError)
				return
			}
		}

		// 应答信封手工组装为 map：usage 缺失场景需要真正省略字段，
		// 而非序列化零值。
		resp := map[string]any{"text": text, "model": model}
		if usage != nil {
			resp["usage"] = usage
		}
		w.Header().Set("Content-Type", "application/json")
		if err := json.NewEncoder(w).Encode(resp); err != nil {
			t.Errorf("fake gateway 写应答失败: %v", err)
		}
	})
}

// startHTTP 在 loopback 上启动 fake gateway，返回 http://127.0.0.1:port。
func (g *openclawFakeGateway) startHTTP(t *testing.T) string {
	t.Helper()
	srv := httptest.NewServer(g.handler(t, openclawDefaultPath))
	t.Cleanup(srv.Close)
	return srv.URL
}

// startUDS 在临时 unix socket 上启动 fake gateway，返回 unix:///path 端点。
// socket 放 os.MkdirTemp 而非 t.TempDir：后者路径含测试名，在 macOS 上
// 易超 sun_path 104 字节上限。
func (g *openclawFakeGateway) startUDS(t *testing.T) string {
	t.Helper()
	dir, err := os.MkdirTemp("", "oc-uds")
	if err != nil {
		t.Fatalf("MkdirTemp: %v", err)
	}
	socket := filepath.Join(dir, "gw.sock")
	l, err := net.Listen("unix", socket)
	if err != nil {
		t.Fatalf("listen unix %s: %v", socket, err)
	}
	srv := &http.Server{Handler: g.handler(t, openclawDefaultPath)}
	go func() { _ = srv.Serve(l) }()
	t.Cleanup(func() {
		_ = srv.Close()
		_ = os.RemoveAll(dir)
	})
	return "unix://" + socket
}

func (g *openclawFakeGateway) snapshot() (prompt string, budget int64, auth string) {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.lastPrompt, g.lastBudget, g.lastAuth
}
