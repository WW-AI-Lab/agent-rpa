// openaicompat_test.go 验证 OpenAI 兼容 HTTP 适配器（tasks 3.1–3.3）：
// 两 dialect 的请求/响应形状、六 request_type 闭环、ctx 取消、无静默重试、
// I-5 凭据边界否定断言、能力覆写与契约套件准入。fake 后端一律 httptest
// （零真实网络零 LLM），不得表述为真实端点验收。
package adapters

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"regexp"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/WW-AI-Lab/Agent-RPA/internal/cognition"
	"github.com/WW-AI-Lab/Agent-RPA/internal/cognition/contracttest"
)

// promptSchemaPattern 从 codec 渲染的提问中提取 return_schema 名：fake
// 后端据此返回对应形状的合法 JSON。示例取渲染侧 schemaSpecs（单源，
// 防 fake 响应与 codec wire 形状漂移）。
var promptSchemaPattern = regexp.MustCompile(`## Return schema: (\w+)`)

func schemaExampleForPrompt(prompt string) (string, bool) {
	m := promptSchemaPattern.FindStringSubmatch(prompt)
	if m == nil {
		return "", false
	}
	spec, ok := schemaSpecs[cognition.ReturnSchema(m[1])]
	if !ok {
		return "", false
	}
	return spec.example, true
}

// newUniversalBackend 起一个同时承接两 dialect 的 fake 后端：按路径分发
// wire 形状，按提问声明的 return_schema 返回合法 JSON 与固定 usage；
// GET 一律 200（供 Probe 探测）。
func newUniversalBackend(t *testing.T) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet {
			w.WriteHeader(http.StatusOK)
			return
		}
		var req struct {
			Model    string        `json:"model"`
			Messages []chatMessage `json:"messages"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil || len(req.Messages) == 0 {
			http.Error(w, "bad request body", http.StatusBadRequest)
			return
		}
		example, ok := schemaExampleForPrompt(req.Messages[0].Content)
		if !ok {
			http.Error(w, "prompt missing return schema", http.StatusBadRequest)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/chat/completions":
			writeJSONResponse(t, w, map[string]any{
				"model":   "fake-" + req.Model,
				"choices": []any{map[string]any{"message": map[string]any{"role": "assistant", "content": example}}},
				"usage":   map[string]any{"prompt_tokens": 11, "completion_tokens": 7},
			})
		case "/v1/messages":
			writeJSONResponse(t, w, map[string]any{
				"model":   "fake-" + req.Model,
				"content": []any{map[string]any{"type": "text", "text": example}},
				"usage":   map[string]any{"input_tokens": 1200, "output_tokens": 340},
			})
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	return srv
}

func writeJSONResponse(t *testing.T, w http.ResponseWriter, v any) {
	t.Helper()
	if err := json.NewEncoder(w).Encode(v); err != nil {
		t.Errorf("fake 后端写响应失败: %v", err)
	}
}

func newConfiguredOpenAICompat(t *testing.T, params map[string]string) *OpenAICompatAdapter {
	t.Helper()
	a := NewOpenAICompatAdapter(NewDevEnvSecretResolver())
	err := a.Configure(cognition.AdapterConfig{
		Name: "openai-test", Type: cognition.AdapterOpenAICompatible, Params: params,
	})
	if err != nil {
		t.Fatalf("Configure: %v", err)
	}
	t.Cleanup(func() { _ = a.Close() })
	return a
}

var sixRequestTypes = []cognition.RequestType{
	cognition.RequestPlan,
	cognition.RequestDecideStep,
	cognition.RequestRelocate,
	cognition.RequestRepairSubflow,
	cognition.RequestValidate,
	cognition.RequestAssistCrystallize,
}

// 六 request_type 闭环（chat-completions 缺省 dialect，task 3.1）。
func TestOpenAICompat_ChatCompletionsAllRequestTypes(t *testing.T) {
	srv := newUniversalBackend(t)
	a := newConfiguredOpenAICompat(t, map[string]string{
		paramBaseURL: srv.URL, paramModel: "m-test",
	})
	for _, rt := range sixRequestTypes {
		t.Run(string(rt), func(t *testing.T) {
			env := contracttest.NewEnvelope(rt, "run-six")
			res, err := a.Invoke(context.Background(), env)
			if err != nil {
				t.Fatalf("Invoke(%s): %v", rt, err)
			}
			if err := contracttest.CheckResult(env.ReturnSchema, res); err != nil {
				t.Errorf("返回不符合契约: %v", err)
			}
			if want := (cognition.TokenUsage{InputTokens: 11, OutputTokens: 7}); res.Usage != want {
				t.Errorf("usage 归一化错误: got %+v want %+v", res.Usage, want)
			}
			if res.Model != "fake-m-test" {
				t.Errorf("Model 应取响应实报值: got %q", res.Model)
			}
		})
	}
}

// chat-completions 请求形状 + Bearer 鉴权 + I-5 状态否定断言（task 3.1）。
func TestOpenAICompat_ChatCompletionsShapeAndAuth(t *testing.T) {
	const secret = "sk-unit-test-secret"
	t.Setenv("PRAXIS_VAULT_LLM_TEST", secret)

	var mu sync.Mutex
	var gotMethod, gotPath, gotAuth, gotContentType string
	var gotBody map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		gotMethod, gotPath = r.Method, r.URL.Path
		gotAuth = r.Header.Get("Authorization")
		gotContentType = r.Header.Get("Content-Type")
		_ = json.NewDecoder(r.Body).Decode(&gotBody)
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"model":"m-echo","choices":[{"message":{"content":"{\"pass\":true,\"reason\":\"ok\"}"}}],"usage":{"prompt_tokens":3,"completion_tokens":2}}`)
	}))
	t.Cleanup(srv.Close)

	a := newConfiguredOpenAICompat(t, map[string]string{
		paramBaseURL: srv.URL + "/", // 尾斜杠应被归一化，不产生双斜杠路径
		paramModel:   "m-test",
		paramAPIKey:  "%vault:llm.test%",
	})

	env := contracttest.NewEnvelope(cognition.RequestValidate, "run-shape")
	res, err := a.Invoke(context.Background(), env)
	if err != nil {
		t.Fatalf("Invoke: %v", err)
	}

	mu.Lock()
	defer mu.Unlock()
	if gotMethod != http.MethodPost || gotPath != "/chat/completions" {
		t.Errorf("请求形状错误: %s %s", gotMethod, gotPath)
	}
	if gotAuth != "Bearer "+secret {
		t.Errorf("Bearer 鉴权头错误: %q", gotAuth)
	}
	if gotContentType != "application/json" {
		t.Errorf("Content-Type 错误: %q", gotContentType)
	}
	if gotBody["model"] != "m-test" {
		t.Errorf("body.model 错误: %v", gotBody["model"])
	}
	msgs, ok := gotBody["messages"].([]any)
	if !ok || len(msgs) != 1 {
		t.Fatalf("body.messages 应为单条 user 消息: %v", gotBody["messages"])
	}
	m0 := msgs[0].(map[string]any)
	if m0["role"] != "user" {
		t.Errorf("消息 role 错误: %v", m0["role"])
	}
	content, _ := m0["content"].(string)
	if !strings.Contains(content, "## Return schema: VerdictWithReason") ||
		!strings.Contains(content, "budget_tokens: 12345") {
		t.Errorf("提问应为共享 codec 渲染产物（含 return_schema 与预算约束）")
	}
	// 结构化输出增强（design D6）：response_format 在场，但正确性仍由严格解码保证。
	rf, ok := gotBody["response_format"].(map[string]any)
	if !ok || rf["type"] != "json_object" {
		t.Errorf("response_format 增强缺失: %v", gotBody["response_format"])
	}

	// I-5：Configure/Invoke 后适配器状态只见占位符，无解析明文。
	state := fmt.Sprintf("%+v", a)
	if strings.Contains(state, secret) {
		t.Errorf("适配器状态泄漏明文凭据")
	}
	if !strings.Contains(state, "%vault:llm.test%") {
		t.Errorf("适配器状态应持有占位引用")
	}

	verdict, ok := res.Value.(*cognition.VerdictWithReason)
	if !ok || !verdict.Pass {
		t.Errorf("返回值解码错误: %+v", res.Value)
	}
	if want := (cognition.TokenUsage{InputTokens: 3, OutputTokens: 2}); res.Usage != want {
		t.Errorf("usage 错误: %+v", res.Usage)
	}
}

// anthropic-messages dialect：路径/鉴权头/max_tokens/usage 映射（task 3.2）。
func TestOpenAICompat_AnthropicMessagesDialect(t *testing.T) {
	const secret = "sk-claude-secret"
	t.Setenv("PRAXIS_VAULT_LLM_CLAUDE", secret)

	var mu sync.Mutex
	var gotPath, gotAPIKey, gotVersion, gotAuth string
	var gotMaxTokens []int64
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			MaxTokens int64 `json:"max_tokens"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		mu.Lock()
		gotPath = r.URL.Path
		gotAPIKey = r.Header.Get("x-api-key")
		gotVersion = r.Header.Get("anthropic-version")
		gotAuth = r.Header.Get("Authorization")
		gotMaxTokens = append(gotMaxTokens, req.MaxTokens)
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"model":"claude-fake","content":[{"type":"text","text":"{\"locators\":[{\"strategy\":\"css\",\"value\":\"#x\",\"confidence\":0.9}]}"}],"usage":{"input_tokens":1200,"output_tokens":340}}`)
	}))
	t.Cleanup(srv.Close)

	a := newConfiguredOpenAICompat(t, map[string]string{
		paramBaseURL: srv.URL,
		paramModel:   "claude-model",
		paramDialect: dialectAnthropicMessages,
		paramAPIKey:  "%vault:llm.claude%",
	})

	env := contracttest.NewEnvelope(cognition.RequestRelocate, "run-anthropic") // budget 12345
	res, err := a.Invoke(context.Background(), env)
	if err != nil {
		t.Fatalf("Invoke: %v", err)
	}

	mu.Lock()
	if gotPath != "/v1/messages" {
		t.Errorf("dialect 路径错误: %q", gotPath)
	}
	if gotAPIKey != secret {
		t.Errorf("x-api-key 头错误: %q", gotAPIKey)
	}
	if gotVersion != anthropicVersion {
		t.Errorf("anthropic-version 头错误: %q", gotVersion)
	}
	if gotAuth != "" {
		t.Errorf("anthropic dialect 不应携带 Authorization 头: %q", gotAuth)
	}
	if len(gotMaxTokens) != 1 || gotMaxTokens[0] != defaultAnthropicMaxTokens {
		t.Errorf("预算(12345)宽于缺省时 max_tokens 应为缺省 %d: %v", defaultAnthropicMaxTokens, gotMaxTokens)
	}
	mu.Unlock()

	if want := (cognition.TokenUsage{InputTokens: 1200, OutputTokens: 340}); res.Usage != want {
		t.Errorf("usage input/output_tokens 归一化错误: %+v", res.Usage)
	}
	wantBundle := &cognition.LocatorBundle{Locators: []cognition.Locator{
		{Strategy: "css", Value: "#x", Confidence: 0.9},
	}}
	if !reflect.DeepEqual(res.Value, wantBundle) {
		t.Errorf("LocatorBundle 解码错误: %+v", res.Value)
	}
	if res.Model != "claude-fake" {
		t.Errorf("Model 应取响应实报值: %q", res.Model)
	}

	// 信封预算更紧时 max_tokens 向下裁剪。
	env2 := contracttest.NewEnvelope(cognition.RequestRelocate, "run-anthropic-2")
	env2.Constraints.BudgetTokens = 500
	if _, err := a.Invoke(context.Background(), env2); err != nil {
		t.Fatalf("Invoke(裁剪): %v", err)
	}
	mu.Lock()
	if len(gotMaxTokens) != 2 || gotMaxTokens[1] != 500 {
		t.Errorf("max_tokens 未按 budget_tokens 裁剪: %v", gotMaxTokens)
	}
	mu.Unlock()
}

// 同一信封两 dialect 产出相同返回值；信封与返回值零 dialect 痕迹（task 3.2）。
func TestOpenAICompat_DialectParityAndNoTrace(t *testing.T) {
	const locatorJSON = `{"locators":[{"strategy":"css","value":"#x","confidence":0.9}]}`
	chatSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		writeJSONResponse(t, w, map[string]any{
			"choices": []any{map[string]any{"message": map[string]any{"content": locatorJSON}}},
			"usage":   map[string]any{"prompt_tokens": 5, "completion_tokens": 6},
		})
	}))
	t.Cleanup(chatSrv.Close)
	anthSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		writeJSONResponse(t, w, map[string]any{
			"content": []any{map[string]any{"type": "text", "text": locatorJSON}},
			"usage":   map[string]any{"input_tokens": 5, "output_tokens": 6},
		})
	}))
	t.Cleanup(anthSrv.Close)

	chatAdapter := newConfiguredOpenAICompat(t, map[string]string{
		paramBaseURL: chatSrv.URL, paramModel: "m",
	})
	anthAdapter := newConfiguredOpenAICompat(t, map[string]string{
		paramBaseURL: anthSrv.URL, paramModel: "m", paramDialect: dialectAnthropicMessages,
	})

	envChat := contracttest.NewEnvelope(cognition.RequestRelocate, "run-parity")
	envAnth := contracttest.NewEnvelope(cognition.RequestRelocate, "run-parity")
	beforeAnth, err := json.Marshal(envAnth)
	if err != nil {
		t.Fatal(err)
	}

	resChat, err := chatAdapter.Invoke(context.Background(), envChat)
	if err != nil {
		t.Fatalf("chat-completions Invoke: %v", err)
	}
	resAnth, err := anthAdapter.Invoke(context.Background(), envAnth)
	if err != nil {
		t.Fatalf("anthropic Invoke: %v", err)
	}

	if !reflect.DeepEqual(resChat.Value, resAnth.Value) {
		t.Errorf("两 dialect 对同一信封应产出相同返回值:\n chat=%+v\n anth=%+v", resChat.Value, resAnth.Value)
	}
	if resChat.Usage != resAnth.Usage {
		t.Errorf("两 dialect usage 归一化应一致: %+v vs %+v", resChat.Usage, resAnth.Usage)
	}

	// 否定断言：dialect 差异不外泄——信封未被改写，返回值无 dialect 痕迹。
	afterAnth, err := json.Marshal(envAnth)
	if err != nil {
		t.Fatal(err)
	}
	if string(beforeAnth) != string(afterAnth) {
		t.Errorf("Invoke 不得改写信封:\n before=%s\n after=%s", beforeAnth, afterAnth)
	}
	for _, res := range []*cognition.Result{resChat, resAnth} {
		dump := fmt.Sprintf("%+v", res)
		for _, trace := range []string{"anthropic", "dialect", "max_tokens", "x-api-key", "chat-completions"} {
			if strings.Contains(dump, trace) {
				t.Errorf("返回值携带 dialect 痕迹 %q: %s", trace, dump)
			}
		}
	}
}

// ctx 取消中断进行中的 HTTP 调用（task 3.1）。
func TestOpenAICompat_ContextCancelInterruptsCall(t *testing.T) {
	entered := make(chan struct{})
	release := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		close(entered)
		// 未读尽请求体时 net/http 不开启断连探测，r.Context() 不会因客户端
		// 取消而结束；用测试自有的 release 通道保证 handler 可退出，
		// 否则 srv.Close 会永久等待活跃连接（曾致测试二进制超时）。
		select {
		case <-r.Context().Done():
		case <-release:
		}
	}))
	t.Cleanup(srv.Close)
	t.Cleanup(func() { close(release) }) // LIFO：先放行 handler，再 Close

	a := newConfiguredOpenAICompat(t, map[string]string{
		paramBaseURL: srv.URL, paramModel: "m",
	})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	go func() {
		_, err := a.Invoke(ctx, contracttest.NewEnvelope(cognition.RequestRelocate, "run-cancel"))
		done <- err
	}()
	<-entered
	cancel()
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Errorf("取消后应返回 context.Canceled, got %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("ctx 取消后 Invoke 未及时返回")
	}
}

// 无静默重试：任何失败形态下 fake 后端只被调用一次（Router 持有重试权）。
func TestOpenAICompat_SingleAttemptNoRetry(t *testing.T) {
	t.Run("HTTP 5xx", func(t *testing.T) {
		var calls atomic.Int64
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			calls.Add(1)
			http.Error(w, "backend exploded", http.StatusInternalServerError)
		}))
		t.Cleanup(srv.Close)
		a := newConfiguredOpenAICompat(t, map[string]string{
			paramBaseURL: srv.URL, paramModel: "m",
		})
		_, err := a.Invoke(context.Background(), contracttest.NewEnvelope(cognition.RequestValidate, "run-5xx"))
		if !errors.Is(err, ErrBackendUnavailable) {
			t.Errorf("非 2xx 应包装 ErrBackendUnavailable, got %v", err)
		}
		if !strings.Contains(err.Error(), "HTTP 500") {
			t.Errorf("错误应含状态码摘要: %v", err)
		}
		if got := calls.Load(); got != 1 {
			t.Errorf("失败后不得重试: 后端被调 %d 次", got)
		}
	})

	t.Run("解码失败", func(t *testing.T) {
		var calls atomic.Int64
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			calls.Add(1)
			w.Header().Set("Content-Type", "application/json")
			writeJSONResponse(t, w, map[string]any{
				"choices": []any{map[string]any{"message": map[string]any{"content": "definitely not json"}}},
			})
		}))
		t.Cleanup(srv.Close)
		a := newConfiguredOpenAICompat(t, map[string]string{
			paramBaseURL: srv.URL, paramModel: "m",
		})
		_, err := a.Invoke(context.Background(), contracttest.NewEnvelope(cognition.RequestValidate, "run-decode"))
		if !errors.Is(err, ErrDecode) {
			t.Errorf("非法输出应包装 ErrDecode, got %v", err)
		}
		if got := calls.Load(); got != 1 {
			t.Errorf("解码失败不得重试: 后端被调 %d 次", got)
		}
	})
}

// 凭据解析失败：结构化返回、错误串只含占位符名、不发出任何出站请求（I-5）。
func TestOpenAICompat_SecretResolveFailureStructured(t *testing.T) {
	t.Setenv("PRAXIS_VAULT_LLM_ABSENT", "") // 强制未映射
	var calls atomic.Int64
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
	}))
	t.Cleanup(srv.Close)

	for _, dialect := range []string{dialectChatCompletions, dialectAnthropicMessages} {
		t.Run(dialect, func(t *testing.T) {
			a := newConfiguredOpenAICompat(t, map[string]string{
				paramBaseURL: srv.URL, paramModel: "m",
				paramDialect: dialect, paramAPIKey: "%vault:llm.absent%",
			})
			_, err := a.Invoke(context.Background(), contracttest.NewEnvelope(cognition.RequestValidate, "run-secret"))
			if !errors.Is(err, ErrSecretResolve) {
				t.Fatalf("解析失败应包装 ErrSecretResolve, got %v", err)
			}
			if !strings.Contains(err.Error(), "%vault:llm.absent%") {
				t.Errorf("错误串应含占位符名: %v", err)
			}
			// 否定断言：错误串无任何鉴权明文痕迹。
			for _, leak := range []string{"Bearer ", "sk-"} {
				if strings.Contains(err.Error(), leak) {
					t.Errorf("错误串疑似泄漏凭据片段 %q: %v", leak, err)
				}
			}
		})
	}
	if got := calls.Load(); got != 0 {
		t.Errorf("解析失败即结构化返回，不得发出出站请求: 后端被调 %d 次", got)
	}
}

// 非法配置在 Configure 期拒绝（task 3.1/3.3）。
func TestOpenAICompat_ConfigureRejectsInvalid(t *testing.T) {
	const plaintextKey = "sk-live-plain-secret"
	cases := []struct {
		name   string
		params map[string]string
	}{
		{"缺 base_url", map[string]string{paramModel: "m"}},
		{"缺 model", map[string]string{paramBaseURL: "http://127.0.0.1:1"}},
		{"非法 dialect", map[string]string{paramBaseURL: "http://127.0.0.1:1", paramModel: "m", paramDialect: "grpc"}},
		{"明文 api_key", map[string]string{paramBaseURL: "http://127.0.0.1:1", paramModel: "m", paramAPIKey: plaintextKey}},
		{"非法 timeout_seconds", map[string]string{paramBaseURL: "http://127.0.0.1:1", paramModel: "m", paramTimeoutSeconds: "abc"}},
		{"负 timeout_seconds", map[string]string{paramBaseURL: "http://127.0.0.1:1", paramModel: "m", paramTimeoutSeconds: "-3"}},
		{"非法能力覆写", map[string]string{paramBaseURL: "http://127.0.0.1:1", paramModel: "m", ParamVision: "nope"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			a := NewOpenAICompatAdapter(NewDevEnvSecretResolver())
			err := a.Configure(cognition.AdapterConfig{
				Name: "bad", Type: cognition.AdapterOpenAICompatible, Params: tc.params,
			})
			if !errors.Is(err, ErrConfig) {
				t.Errorf("应返回 ErrConfig, got %v", err)
			}
			// I-5：明文 api_key 的拒绝错误不得回显值。
			if err != nil && strings.Contains(err.Error(), plaintextKey) {
				t.Errorf("错误串回显了疑似明文机密: %v", err)
			}
		})
	}

	t.Run("未 Configure 先用", func(t *testing.T) {
		a := NewOpenAICompatAdapter(NewDevEnvSecretResolver())
		if _, err := a.Invoke(context.Background(), contracttest.NewEnvelope(cognition.RequestValidate, "r")); !errors.Is(err, ErrNotConfigured) {
			t.Errorf("Invoke 应返回 ErrNotConfigured, got %v", err)
		}
		if err := a.Probe(context.Background()); !errors.Is(err, ErrNotConfigured) {
			t.Errorf("Probe 应返回 ErrNotConfigured, got %v", err)
		}
		if err := a.Close(); err != nil {
			t.Errorf("未配置时 Close 也应幂等成功: %v", err)
		}
	})
}

// Probe：2xx–4xx 可达、5xx/连接失败不可达、不解析凭据（task 3.3）。
func TestOpenAICompat_Probe(t *testing.T) {
	newProbeServer := func(t *testing.T, status int) *httptest.Server {
		t.Helper()
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(status)
		}))
		t.Cleanup(srv.Close)
		return srv
	}

	t.Run("2xx 可达且不解析凭据", func(t *testing.T) {
		srv := newProbeServer(t, http.StatusOK)
		// 故意配置无法解析的占位：Probe 成功即证明它没有触发凭据解析。
		a := newConfiguredOpenAICompat(t, map[string]string{
			paramBaseURL: srv.URL, paramModel: "m", paramAPIKey: "%vault:probe.never-mapped%",
		})
		if err := a.Probe(context.Background()); err != nil {
			t.Errorf("Probe 应成功: %v", err)
		}
	})
	t.Run("4xx 仍算网络可达", func(t *testing.T) {
		srv := newProbeServer(t, http.StatusUnauthorized)
		a := newConfiguredOpenAICompat(t, map[string]string{paramBaseURL: srv.URL, paramModel: "m"})
		if err := a.Probe(context.Background()); err != nil {
			t.Errorf("4xx（服务在场）应视为可达: %v", err)
		}
	})
	t.Run("5xx 后端异常", func(t *testing.T) {
		srv := newProbeServer(t, http.StatusInternalServerError)
		a := newConfiguredOpenAICompat(t, map[string]string{paramBaseURL: srv.URL, paramModel: "m"})
		if err := a.Probe(context.Background()); !errors.Is(err, ErrBackendUnavailable) {
			t.Errorf("5xx 应返回 ErrBackendUnavailable, got %v", err)
		}
	})
	t.Run("连接失败", func(t *testing.T) {
		srv := httptest.NewServer(http.NotFoundHandler())
		url := srv.URL
		srv.Close()
		a := newConfiguredOpenAICompat(t, map[string]string{paramBaseURL: url, paramModel: "m"})
		if err := a.Probe(context.Background()); !errors.Is(err, ErrBackendUnavailable) {
			t.Errorf("连接失败应返回 ErrBackendUnavailable, got %v", err)
		}
	})
}

// usage 缺失上报零值、负值按缺失处理，不做任何估算（I-4）。
func TestOpenAICompat_UsageMissingOrNegativeReportsZero(t *testing.T) {
	const verdictJSON = `{"pass":true,"reason":"ok"}`
	cases := []struct {
		name string
		body map[string]any
	}{
		{"缺 usage", map[string]any{
			"choices": []any{map[string]any{"message": map[string]any{"content": verdictJSON}}},
		}},
		{"负值 usage", map[string]any{
			"choices": []any{map[string]any{"message": map[string]any{"content": verdictJSON}}},
			"usage":   map[string]any{"prompt_tokens": -5, "completion_tokens": -1},
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				writeJSONResponse(t, w, tc.body)
			}))
			t.Cleanup(srv.Close)
			a := newConfiguredOpenAICompat(t, map[string]string{paramBaseURL: srv.URL, paramModel: "m-cfg"})
			res, err := a.Invoke(context.Background(), contracttest.NewEnvelope(cognition.RequestValidate, "run-usage"))
			if err != nil {
				t.Fatalf("Invoke: %v", err)
			}
			if res.Usage != (cognition.TokenUsage{}) {
				t.Errorf("usage 缺失/负值应上报零值: %+v", res.Usage)
			}
			if res.Model != "m-cfg" {
				t.Errorf("响应缺 model 时应回落配置值: %q", res.Model)
			}
		})
	}
}

// 能力声明：HTTP 类保守基线 + params 覆写在 Configure 期生效（task 3.3）。
func TestOpenAICompat_CapabilitiesBaselineAndOverride(t *testing.T) {
	base := newConfiguredOpenAICompat(t, map[string]string{
		paramBaseURL: "http://127.0.0.1:1", paramModel: "m",
	})
	caps := base.Capabilities()
	if caps.Vision || caps.ToolUse || caps.LongContext || !caps.StructuredOutput {
		t.Errorf("HTTP 类基线应仅 structured_output=true: %+v", caps)
	}

	overridden := newConfiguredOpenAICompat(t, map[string]string{
		paramBaseURL: "http://127.0.0.1:1", paramModel: "m",
		ParamVision: "true", ParamLongContext: "true",
	})
	caps = overridden.Capabilities()
	if !caps.Vision || !caps.LongContext || caps.ToolUse || !caps.StructuredOutput {
		t.Errorf("params 覆写未生效: %+v", caps)
	}
}

// 契约套件准入（task 3.1/3.3）：两 dialect 均以 httptest fixture 通过
// RunAdapterContract 全部子测试。
func TestOpenAICompat_AdapterContract(t *testing.T) {
	factory := func() cognition.Adapter {
		return NewOpenAICompatAdapter(NewDevEnvSecretResolver())
	}
	newFixture := func(extra map[string]string) func(t *testing.T) cognition.AdapterConfig {
		return func(t *testing.T) cognition.AdapterConfig {
			t.Setenv("PRAXIS_VAULT_CONTRACT_OPENAI", "sk-contract-secret")
			srv := newUniversalBackend(t)
			params := map[string]string{
				paramBaseURL: srv.URL,
				paramModel:   "contract-model",
				paramAPIKey:  "%vault:contract.openai%",
			}
			for k, v := range extra {
				params[k] = v
			}
			return cognition.AdapterConfig{
				Name: "openai-compat", Type: cognition.AdapterOpenAICompatible, Params: params,
			}
		}
	}

	contracttest.RunAdapterContract(t, "OpenAICompat", factory,
		contracttest.WithBackendFixture(newFixture(nil)))
	contracttest.RunAdapterContract(t, "OpenAICompatAnthropic", factory,
		contracttest.WithBackendFixture(newFixture(map[string]string{paramDialect: dialectAnthropicMessages})))
}
