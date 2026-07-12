//go:build integration

// sc9_driver_swap_test.go 是 M5 里程碑验收的驱动侧自动化资产（tasks 6.3/8.8，
// spec「M5 里程碑验收（SC9 驱动侧）」）：
//
//   - 可替换性：同一条 detached 自愈路径（Relocate 信封经 Router.Dispatch →
//     default_healer → LocatorBundle 归一化 → schema 校验通过 → 审计条目含
//     适配器标识/模型/TokenUsage）分别以 mcp-client（真实 stdio 子进程）、
//     openai-compatible（chat-completions 与 anthropic-messages 两 dialect）、
//     cli（openclaw fake gateway）为 default_healer 完成闭环——各 case 只有
//     "配置 map"不同，装配与断言代码完全共用（换驱动只改配置）；
//   - attached 路径：Cursor 回调适配器以 fake 在场会话完成同一闭环；
//   - 无驱动底线（I-6）与坏驱动 Probe 降级：见 sc9 后缀的两个用例。
//
// 全部后端为本地 fake（helper 子进程 / httptest），零真实网络、零 LLM；
// 真实外部 Agent 的验收见 docs/acceptance/sc9-agent-drivers.md 手动清单。
package integration

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"regexp"
	"strings"
	"sync"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/WW-AI-Lab/Agent-RPA/internal/cognition"
	"github.com/WW-AI-Lab/Agent-RPA/internal/cognition/adapters"
)

// sc9LocatorJSON 是 Relocate 闭环里 fake Agent 统一返回的合法 LocatorBundle
// wire JSON（与共享 codec 的解码形状一致）。
const sc9LocatorJSON = `{"locators":[{"strategy":"css","value":"#relocated-submit","confidence":0.92}]}`

// sc9Secret 是脱敏样本：密码输入框 value 中的明文。Router Sanitizer 必须
// 在信封出站前遮罩，任何 fake 后端收到的 prompt 都不得含它（I-5，8.2d）。
const sc9Secret = "hunter2-super-secret"

// sc9Usage 是各 fake 后端实报的 token 用量；审计条目必须与之一致（I-4，8.5）。
var sc9Usage = cognition.TokenUsage{InputTokens: 321, OutputTokens: 54}

// sc9AuditLog 收集 Router 产生的审计条目。
type sc9AuditLog struct {
	mu      sync.Mutex
	entries []cognition.AuditEntry
}

func (l *sc9AuditLog) Record(e cognition.AuditEntry) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.entries = append(l.entries, e)
}

func (l *sc9AuditLog) all() []cognition.AuditEntry {
	l.mu.Lock()
	defer l.mu.Unlock()
	return append([]cognition.AuditEntry(nil), l.entries...)
}

// sc9RelocateEnvelope 构造 SC9 闭环用的 Relocate 信封：带密码输入框脱敏
// 样本与非零预算。
func sc9RelocateEnvelope(runID string) *cognition.Envelope {
	return &cognition.Envelope{
		RequestType: cognition.RequestRelocate,
		RunID:       runID,
		SkillRef:    "skill://sc9/demo@1.0.0",
		Step:        &cognition.StepRef{Idx: 2, Intent: "click submit"},
		MultimodalCtx: &cognition.MultimodalContext{
			AXTree:     "root > button:Submit",
			DOMExcerpt: `<form><input type="password" value="` + sc9Secret + `"><button id="old-submit">Go</button></form>`,
			Candidates: []cognition.Candidate{{Ref: 7, Role: "button", Name: "Submit"}},
		},
		Constraints:  cognition.Constraints{BudgetTokens: 4000},
		ReturnSchema: cognition.SchemaLocatorBundle,
		Relocate: &cognition.RelocateInput{
			StepIntent:     "click submit",
			FailedLocators: []cognition.Locator{{Strategy: "css", Value: "#old-submit", Confidence: 0.4}},
		},
	}
}

// assembleSC9 按"生产同构"路径装配 cognition 组件：ParseConfig → Validate →
// 真实 adapters 注册表/工厂 → Start。返回组件与审计记录器。
func assembleSC9(t *testing.T, rawConfig map[string]any, sessions cognition.CallerSessionSource, deps adapters.Deps) (*cognition.Service, *sc9AuditLog) {
	t.Helper()
	settings, err := cognition.ParseConfig(rawConfig)
	if err != nil {
		t.Fatalf("ParseConfig: %v", err)
	}
	if err := settings.Validate(); err != nil {
		t.Fatalf("Validate: %v", err)
	}
	audit := &sc9AuditLog{}
	svc := cognition.New(
		cognition.WithSettings(settings),
		cognition.WithAdapterRuntime(adapters.NewRegistry(), func(cfg cognition.AdapterConfig) (cognition.Adapter, error) {
			return adapters.New(cfg.Type, deps)
		}),
		cognition.WithSessions(sessions),
		cognition.WithAudit(audit),
	)
	if err := svc.Start(context.Background()); err != nil {
		t.Fatalf("cognition Start: %v", err)
	}
	t.Cleanup(func() { _ = svc.Stop(context.Background()) })
	return svc, audit
}

// runSC9Loop 执行一次 Relocate 闭环并做全部公共断言（换驱动只改配置的
// "同一代码路径"就是本函数）。
func runSC9Loop(t *testing.T, svc *cognition.Service, audit *sc9AuditLog, adapterName, wantModel string) {
	t.Helper()
	router := svc.Router()
	if router == nil {
		t.Fatal("Router 未装配")
	}
	res, err := router.Dispatch(context.Background(), sc9RelocateEnvelope("run-sc9-"+adapterName))
	if err != nil {
		t.Fatalf("Dispatch: %v", err)
	}
	if res.NeedsHuman {
		t.Fatalf("闭环不应降级人工: %+v", res.Escalation)
	}
	bundle, ok := res.Value.(*cognition.LocatorBundle)
	if !ok {
		t.Fatalf("返回类型应为 *LocatorBundle, got %T", res.Value)
	}
	if err := cognition.NewReturnValidator().Validate(cognition.SchemaLocatorBundle, bundle); err != nil {
		t.Fatalf("返回未过 schema 校验: %v", err)
	}
	if bundle.Locators[0].Value != "#relocated-submit" {
		t.Errorf("解码字段错位: %+v", bundle.Locators[0])
	}
	if res.Usage != sc9Usage {
		t.Errorf("Result.Usage 与后端实报不一致: got %+v want %+v", res.Usage, sc9Usage)
	}

	// 审计条目：适配器标识 / 模型 / TokenUsage 与后端实报一致（I-4）。
	entries := audit.all()
	if len(entries) == 0 {
		t.Fatal("Dispatch 未产生审计条目")
	}
	last := entries[len(entries)-1]
	if last.AdapterName != adapterName {
		t.Errorf("审计适配器标识: got %q want %q", last.AdapterName, adapterName)
	}
	if wantModel != "" && last.Model != wantModel {
		t.Errorf("审计模型: got %q want %q", last.Model, wantModel)
	}
	if last.Usage != sc9Usage {
		t.Errorf("AuditEntry.Usage 与后端实报不一致: got %+v want %+v", last.Usage, sc9Usage)
	}
	if !last.SchemaValid || last.NeedsHuman || last.Err != "" {
		t.Errorf("审计条目状态异常: %+v", last)
	}

	// I-5：审计面不得出现脱敏样本明文，也不得出现已解析的 %vault% 凭据明文
	// （claude-api case 的 x-api-key 只允许存在于出站请求头的瞬间）。
	raw, _ := json.Marshal(entries)
	for _, leak := range []string{sc9Secret, "sk-sc9-claude-secret"} {
		if strings.Contains(string(raw), leak) {
			t.Errorf("审计条目泄漏明文 %q（Sanitizer 失效或凭据出站边界被破坏）", leak)
		}
	}
}

// sc9PromptGuard 断言 fake 后端收到的 prompt：已脱敏（无明文密码）、
// 含遮罩痕迹与预算约束——证明信封经 Router Sanitizer 后才到适配器，
// 且适配器未解除脱敏（8.2d）。顺带断言凭据明文不混入 prompt 正文
// （明文只允许在鉴权头，I-5）。
func sc9PromptGuard(t *testing.T, prompt string) {
	t.Helper()
	if strings.Contains(prompt, sc9Secret) {
		t.Errorf("后端收到未脱敏的密码明文（I-5 违规）")
	}
	if strings.Contains(prompt, "sk-sc9-claude-secret") {
		t.Errorf("凭据明文混入 prompt 正文（只允许存在于鉴权头，I-5 违规）")
	}
	if !strings.Contains(prompt, "***") {
		t.Errorf("prompt 中未见密码遮罩痕迹，脱敏链路可疑:\n%s", prompt)
	}
	if !strings.Contains(prompt, "budget_tokens: 4000") {
		t.Errorf("prompt 缺预算约束")
	}
}

// ---- fake 后端们 ----

var sc9SchemaRe = regexp.MustCompile(`## Return schema: ([A-Za-z]+)`)

// newSC9HTTPBackend 起一个同时承载三种 HTTP 形态（chat-completions /
// anthropic-messages / openclaw gateway）的 httptest server：按路径分发，
// 记录收到的 prompt 与调用次数。
type sc9HTTPBackend struct {
	server *httptest.Server

	mu      sync.Mutex
	prompts []string
	calls   int
}

func newSC9HTTPBackend(t *testing.T) *sc9HTTPBackend {
	t.Helper()
	b := &sc9HTTPBackend{}
	mux := http.NewServeMux()
	mux.HandleFunc("POST /chat/completions", func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Messages []struct {
				Content string `json:"content"`
			} `json:"messages"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		b.record(req.Messages[0].Content)
		writeJSON(w, map[string]any{
			"model":   "gpt-fake",
			"choices": []map[string]any{{"message": map[string]any{"content": sc9LocatorJSON}}},
			"usage":   map[string]any{"prompt_tokens": sc9Usage.InputTokens, "completion_tokens": sc9Usage.OutputTokens},
		})
	})
	mux.HandleFunc("POST /v1/messages", func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Messages []struct {
				Content string `json:"content"`
			} `json:"messages"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		b.record(req.Messages[0].Content)
		writeJSON(w, map[string]any{
			"model":   "claude-fake",
			"content": []map[string]any{{"type": "text", "text": sc9LocatorJSON}},
			"usage":   map[string]any{"input_tokens": sc9Usage.InputTokens, "output_tokens": sc9Usage.OutputTokens},
		})
	})
	mux.HandleFunc("POST /v1/cognition", func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Prompt string `json:"prompt"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		b.record(req.Prompt)
		writeJSON(w, map[string]any{
			"text":  sc9LocatorJSON,
			"model": "openclaw-fake",
			"usage": map[string]any{"input_tokens": sc9Usage.InputTokens, "output_tokens": sc9Usage.OutputTokens},
		})
	})
	// Probe 的 GET 探测：任意路径 404 即"可达"（4xx 算在场）。
	b.server = httptest.NewServer(mux)
	t.Cleanup(b.server.Close)
	return b
}

func (b *sc9HTTPBackend) record(prompt string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.prompts = append(b.prompts, prompt)
	b.calls++
}

func (b *sc9HTTPBackend) lastPrompt(t *testing.T) string {
	b.mu.Lock()
	defer b.mu.Unlock()
	if len(b.prompts) == 0 {
		t.Fatal("fake 后端未收到任何请求")
	}
	return b.prompts[len(b.prompts)-1]
}

func (b *sc9HTTPBackend) callCount() int {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.calls
}

func writeJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(v)
}

// ---- helper 子进程：真实 stdio MCP server（mcp-client 闭环用）----

// sc9HelperEnv 置 1 时本测试二进制作为 codex 形态的 stdio MCP server 运行
// （os/exec TestHelperProcess 模式）：mcp-client 适配器以生产同款
// CommandTransport 拉起它，闭环覆盖真实子进程生命周期。
const sc9HelperEnv = "PRAXIS_SC9_MCP_HELPER"

func TestSC9HelperMCPServer(t *testing.T) {
	if os.Getenv(sc9HelperEnv) != "1" {
		t.Skip("helper 进程专用入口（由 mcp-client 闭环用例经子进程调用）")
	}
	server := mcp.NewServer(&mcp.Implementation{Name: "sc9-fake-codex", Version: "0.0.1"}, nil)
	anyObject := map[string]any{"type": "object"}
	respond := func(prompt, threadID string) *mcp.CallToolResult {
		if m := sc9SchemaRe.FindStringSubmatch(prompt); m == nil || m[1] != string(cognition.SchemaLocatorBundle) {
			return &mcp.CallToolResult{IsError: true,
				Content: []mcp.Content{&mcp.TextContent{Text: "unexpected schema in prompt"}}}
		}
		if strings.Contains(prompt, sc9Secret) {
			// 子进程侧的 I-5 守护：收到明文说明脱敏链路被绕过，直接报错
			// 让父进程用例失败。
			return &mcp.CallToolResult{IsError: true,
				Content: []mcp.Content{&mcp.TextContent{Text: "PLAINTEXT SECRET LEAKED TO BACKEND"}}}
		}
		return &mcp.CallToolResult{
			Content: []mcp.Content{&mcp.TextContent{Text: sc9LocatorJSON}},
			StructuredContent: map[string]any{
				"threadId": threadID,
				"model":    "codex-fake",
				"usage": map[string]any{
					"input_tokens":  sc9Usage.InputTokens,
					"output_tokens": sc9Usage.OutputTokens,
				},
			},
		}
	}
	server.AddTool(&mcp.Tool{Name: "codex", InputSchema: anyObject},
		func(ctx context.Context, req *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
			var args struct {
				Prompt string `json:"prompt"`
			}
			_ = json.Unmarshal(req.Params.Arguments, &args)
			return respond(args.Prompt, "thread-sc9-1"), nil
		})
	server.AddTool(&mcp.Tool{Name: "codex-reply", InputSchema: anyObject},
		func(ctx context.Context, req *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
			var args struct {
				Prompt   string `json:"prompt"`
				ThreadID string `json:"threadId"`
			}
			_ = json.Unmarshal(req.Params.Arguments, &args)
			return respond(args.Prompt, args.ThreadID), nil
		})
	_ = server.Run(context.Background(), &mcp.StdioTransport{})
	// 阻止 go test 框架把 "PASS" 写进已作为 MCP stdio 通道的 stdout。
	os.Exit(0)
}

// ---- SC9 场景一：换驱动只改配置（detached 参数化闭环）----

func TestSC9DriverSwapOnlyConfigChanges(t *testing.T) {
	backend := newSC9HTTPBackend(t)
	t.Setenv(sc9HelperEnv, "1") // mcp-client 子进程继承，其余 case 不受影响
	t.Setenv("PRAXIS_VAULT_LLM_CLAUDE", "sk-sc9-claude-secret")

	// 每个 case 只是一份 cognition 段原始配置——换驱动 = 换配置（SC9 判据）。
	cases := []struct {
		adapterName string
		wantModel   string
		httpPrompt  bool // fake 后端可自省 prompt（HTTP 类）
		rawAdapters map[string]any
	}{
		{
			adapterName: "codex-mcp",
			wantModel:   "codex-fake",
			rawAdapters: map[string]any{
				"codex-mcp": map[string]any{
					"type":    "mcp-client",
					"command": os.Args[0],
					"args":    "-test.run=^TestSC9HelperMCPServer$",
				},
			},
		},
		{
			adapterName: "local-openai",
			wantModel:   "gpt-fake",
			httpPrompt:  true,
			rawAdapters: map[string]any{
				"local-openai": map[string]any{
					"type":     "openai-compatible",
					"base_url": backend.server.URL,
					"model":    "gpt-fake",
				},
			},
		},
		{
			adapterName: "claude-api",
			wantModel:   "claude-fake",
			httpPrompt:  true,
			rawAdapters: map[string]any{
				"claude-api": map[string]any{
					"type":     "openai-compatible",
					"dialect":  "anthropic-messages",
					"base_url": backend.server.URL,
					"model":    "claude-fake",
					"api_key":  "%vault:llm.claude%",
				},
			},
		},
		{
			adapterName: "openclaw",
			wantModel:   "openclaw-fake",
			httpPrompt:  true,
			rawAdapters: map[string]any{
				"openclaw": map[string]any{
					"type":     "cli",
					"sandbox":  "isolated",
					"endpoint": backend.server.URL,
				},
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.adapterName, func(t *testing.T) {
			raw := map[string]any{
				"default_healer": map[string]any{
					"adapter":                tc.adapterName,
					"model":                  "fable-5",
					"budget_tokens_per_step": 4000,
				},
				"adapters": tc.rawAdapters,
			}
			svc, audit := assembleSC9(t, raw, nil, adapters.Deps{
				Secrets: adapters.NewDevEnvSecretResolver(),
			})
			runSC9Loop(t, svc, audit, tc.adapterName, tc.wantModel)
			if tc.httpPrompt {
				sc9PromptGuard(t, backend.lastPrompt(t))
			}
		})
	}
}

// ---- SC9 场景二：attached 路径经 Cursor 回调闭环 ----

// sc9FakeSession 同时实现 cognition.CallerSessionSource（路由判在场）与
// adapters.CallbackSessionSource（回调执行）——正是 mcp-agent-interface
// 会话表须满足的双接口形态（design「Boundaries and Ownership」协调点）。
type sc9FakeSession struct {
	adapterName string

	mu      sync.Mutex
	prompts []string
}

func (s *sc9FakeSession) SessionForRun(runID string) (cognition.CallerSession, bool) {
	return cognition.CallerSession{CallerID: "cursor-1", AdapterName: s.adapterName, Present: true}, true
}

func (s *sc9FakeSession) CallbackSessionForRun(runID string) (adapters.CallbackSession, bool) {
	return sc9FakeCallbackChannel{parent: s}, true
}

type sc9FakeCallbackChannel struct{ parent *sc9FakeSession }

func (c sc9FakeCallbackChannel) SupportsCallback() bool { return true }

func (c sc9FakeCallbackChannel) Callback(ctx context.Context, req adapters.CallbackRequest) (*adapters.CallbackResponse, error) {
	c.parent.mu.Lock()
	c.parent.prompts = append(c.parent.prompts, req.Prompt)
	c.parent.mu.Unlock()
	if m := sc9SchemaRe.FindStringSubmatch(req.Prompt); m == nil || m[1] != string(cognition.SchemaLocatorBundle) {
		return nil, errors.New("unexpected schema in prompt")
	}
	return &adapters.CallbackResponse{
		Text:         sc9LocatorJSON,
		Model:        "cursor-agent",
		InputTokens:  sc9Usage.InputTokens,
		OutputTokens: sc9Usage.OutputTokens,
	}, nil
}

func TestSC9AttachedCursorCallbackLoop(t *testing.T) {
	session := &sc9FakeSession{adapterName: "cursor-mcp"}
	raw := map[string]any{
		"attached_prefer_caller": true,
		"adapters": map[string]any{
			"cursor-mcp": map[string]any{"type": "mcp-server-inbound"},
		},
	}
	svc, audit := assembleSC9(t, raw, session, adapters.Deps{Sessions: session})
	// attached：无 default_healer，闭环仍成立（路由回发起会话而非默认驱动）。
	runSC9Loop(t, svc, audit, "cursor-mcp", "cursor-agent")

	session.mu.Lock()
	defer session.mu.Unlock()
	if len(session.prompts) != 1 {
		t.Fatalf("回调会话应恰好收到一次请求, got %d", len(session.prompts))
	}
	sc9PromptGuard(t, session.prompts[0])
}

// ---- SC9 场景三：无驱动底线（I-6，8.1 装配半边）----

func TestSC9NoDriverBaseline(t *testing.T) {
	// 零 cognition 配置 + 真实 adapters 工厂：装配成功仅含 human。
	svc, audit := assembleSC9(t, nil, nil, adapters.Deps{})
	res, err := svc.Router().Dispatch(context.Background(), sc9RelocateEnvelope("run-sc9-nodriver"))
	if err != nil {
		t.Fatalf("无驱动 Dispatch 必须降级而非报错: %v", err)
	}
	if !res.NeedsHuman || res.Escalation == nil {
		t.Fatal("L2 需求必须经 human fallback 产生 needs-human 结果")
	}
	if res.Usage.Total() != 0 {
		t.Errorf("无驱动路径 token 必须为 0, got %+v", res.Usage)
	}
	entries := audit.all()
	if len(entries) == 0 {
		t.Fatal("降级必须留审计记录")
	}
	if entries[len(entries)-1].AdapterName != cognition.HumanAdapterName {
		t.Errorf("审计应记录 human 兜底, got %q", entries[len(entries)-1].AdapterName)
	}
}

// ---- SC9 场景四：坏驱动 Probe 失败不阻断启动（I-6，8.1 坏驱动半边）----

func TestSC9BadDriverProbeDoesNotBlockStartup(t *testing.T) {
	raw := map[string]any{
		"default_healer": map[string]any{"adapter": "dead-endpoint"},
		"adapters": map[string]any{
			// 显式 loopback 未监听端口：Probe 必然连接失败。
			"dead-endpoint": map[string]any{
				"type":     "openai-compatible",
				"base_url": "http://127.0.0.1:1",
				"model":    "dead",
			},
		},
	}
	settings, err := cognition.ParseConfig(raw)
	if err != nil {
		t.Fatalf("ParseConfig: %v", err)
	}
	if err := settings.Validate(); err != nil {
		t.Fatalf("Validate: %v", err)
	}
	var alerts []string
	audit := &sc9AuditLog{}
	svc := cognition.New(
		cognition.WithSettings(settings),
		cognition.WithAdapterRuntime(adapters.NewRegistry(), func(cfg cognition.AdapterConfig) (cognition.Adapter, error) {
			return adapters.New(cfg.Type, adapters.Deps{})
		}),
		cognition.WithAudit(audit),
		cognition.WithAssemblyAlert(func(name string, err error) {
			alerts = append(alerts, fmt.Sprintf("%s: %v", name, err))
		}),
	)
	if err := svc.Start(context.Background()); err != nil {
		t.Fatalf("Probe 失败不得阻断启动: %v", err)
	}
	t.Cleanup(func() { _ = svc.Stop(context.Background()) })
	if len(alerts) != 1 {
		t.Fatalf("应产生一条结构化 Probe 告警, got %v", alerts)
	}

	// 运行期 Invoke 失败经 Router 既有降级兜底：请求仍得到 needs-human 结果。
	res, err := svc.Router().Dispatch(context.Background(), sc9RelocateEnvelope("run-sc9-baddriver"))
	if err != nil {
		t.Fatalf("坏驱动 Dispatch 必须降级而非报错: %v", err)
	}
	if !res.NeedsHuman {
		t.Fatal("坏驱动请求必须降级人工")
	}
}
