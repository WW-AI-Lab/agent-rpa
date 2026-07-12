// openaicompat.go 实现 type: openai-compatible 适配器（tasks 3.1–3.3）：
// 经标准库 net/http 调用 Chat Completions 形态端点（缺省 dialect，覆盖
// OpenAI 兼容云端点与 Ollama/vLLM 等本地模型）；params dialect:
// anthropic-messages 切换为 Claude Messages API 形态（design D5——Claude
// 与 Chat Completions 的差异是 HTTP 形状差异而非接入形态差异，不扩
// M0 冻结的 AdapterType 枚举）。路径、鉴权 header、请求/响应形状、usage
// 字段名等 dialect 差异全部封装在本文件内：信封与返回类型零 dialect 痕迹。
package adapters

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/WW-AI-Lab/Agent-RPA/internal/cognition"
)

// params key 约定（spec「OpenAI 兼容 HTTP 适配器（含 anthropic-messages
// dialect）」）；能力覆写 key 见 caps.go。
const (
	paramBaseURL        = "base_url"
	paramModel          = "model"
	paramAPIKey         = "api_key"
	paramDialect        = "dialect"
	paramTimeoutSeconds = "timeout_seconds"
)

// dialect 合法取值。缺省 chat-completions；非法取值在 Configure 期拒绝——
// 静默回退缺省会掩盖配置错误，把故障推迟到运行期。
const (
	dialectChatCompletions   = "chat-completions"
	dialectAnthropicMessages = "anthropic-messages"
)

// anthropicVersion 是 Messages API 必带的版本头。固定为代码常量而非配置项：
// 请求/响应形状随该版本冻结在本文件内，允许运维改版本等于允许形状漂移。
const anthropicVersion = "2023-06-01"

// defaultAnthropicMaxTokens 是 Messages API 必填 max_tokens 的缺省值；
// 信封携带更紧的 budget_tokens 时向下裁剪——预算是硬上限（I-4）。
const defaultAnthropicMaxTokens = 4096

// errBodyLimit 限定进入错误信息的响应 body 摘要长度：诊断够用即可。
// 后端出错 body 可能回显请求内容等意外信息，谨慎截断收窄泄漏面（I-5）。
const errBodyLimit = 256

// maxResponseBody 限定响应读取体积（正常认知应答远小于此），防异常后端
// 无界输出耗尽内存。
const maxResponseBody = 4 << 20

// OpenAICompatAdapter 经 HTTP 调用 Chat Completions 形态 API（缺省 dialect），
// dialect: anthropic-messages 承载 Claude Messages API。
// Configure 之后所有字段只读，Invoke 并发安全（http.Client 自身并发安全）。
type OpenAICompatAdapter struct {
	secrets SecretResolver
	client  *http.Client

	baseURL string
	model   string
	dialect string
	// apiKeyRef 只存 %vault:...% 占位引用：Configure 不解析不缓存，明文仅在
	// 出站请求构造瞬间存在并只写入鉴权头（I-5，design D7）。
	apiKeyRef string
	caps      cognition.AgentCaps

	configured bool
}

var _ cognition.Adapter = (*OpenAICompatAdapter)(nil)

// NewOpenAICompatAdapter 创建 OpenAI 兼容 HTTP 适配器。
func NewOpenAICompatAdapter(secrets SecretResolver) *OpenAICompatAdapter {
	return &OpenAICompatAdapter{secrets: secrets}
}

// Configure 校验并装配 params。api_key 只做占位形态校验、绝不解析；
// 明文形态在此拒绝是启动校验之外适配器自身的第二层防线（I-5），错误信息
// 不回显取值——它可能已是明文机密。
func (a *OpenAICompatAdapter) Configure(cfg cognition.AdapterConfig) error {
	baseURL := strings.TrimRight(strings.TrimSpace(cfg.Params[paramBaseURL]), "/")
	if baseURL == "" {
		return fmt.Errorf("%w: params.%s 必填（OpenAI 兼容端点根地址）", ErrConfig, paramBaseURL)
	}
	model := strings.TrimSpace(cfg.Params[paramModel])
	if model == "" {
		return fmt.Errorf("%w: params.%s 必填", ErrConfig, paramModel)
	}

	dialect := cfg.Params[paramDialect]
	if dialect == "" {
		dialect = dialectChatCompletions
	}
	if dialect != dialectChatCompletions && dialect != dialectAnthropicMessages {
		return fmt.Errorf("%w: params.%s 非法取值 %q（合法：%s | %s）",
			ErrConfig, paramDialect, dialect, dialectChatCompletions, dialectAnthropicMessages)
	}

	apiKeyRef := cfg.Params[paramAPIKey]
	if apiKeyRef != "" {
		if !vaultRefPattern.MatchString(apiKeyRef) {
			return fmt.Errorf("%w: params.%s 必须为 %%vault:<key>%% 占位（值已隐去，I-5）",
				ErrConfig, paramAPIKey)
		}
		if a.secrets == nil {
			return fmt.Errorf("%w: 配置了 params.%s 但未注入 SecretResolver", ErrConfig, paramAPIKey)
		}
	}

	var timeout time.Duration
	if raw := cfg.Params[paramTimeoutSeconds]; raw != "" {
		secs, err := strconv.Atoi(raw)
		if err != nil || secs <= 0 {
			return fmt.Errorf("%w: params.%s 须为正整数秒, got %q", ErrConfig, paramTimeoutSeconds, raw)
		}
		timeout = time.Duration(secs) * time.Second
	}

	caps, err := ApplyCapsOverrides(CapsForType(cognition.AdapterOpenAICompatible), cfg.Params)
	if err != nil {
		return err
	}

	a.baseURL = baseURL
	a.model = model
	a.dialect = dialect
	a.apiKeyRef = apiKeyRef
	a.caps = caps
	// Timeout 是整次调用（连接 + 读 body）的兜底；ctx 取消/超时仍是 Router
	// 持有的第一控制面，零值表示只受 ctx 约束。
	a.client = &http.Client{Timeout: timeout}
	a.configured = true
	return nil
}

// Probe 做轻量可达性探测：GET base_url，不带鉴权头也不解析凭据（探测的是
// 网络可达而非鉴权有效，I-5 顺带少一次明文出现）。2xx–4xx 都算可达——
// 4xx 恰说明服务在场只是路径/鉴权不符；5xx 与连接失败归 ErrBackendUnavailable。
func (a *OpenAICompatAdapter) Probe(ctx context.Context) error {
	if !a.configured {
		return ErrNotConfigured
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, a.baseURL, nil)
	if err != nil {
		return fmt.Errorf("%w: %v", ErrBackendUnavailable, err)
	}
	resp, err := a.client.Do(req)
	if err != nil {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return ctxErr
		}
		return fmt.Errorf("%w: %v", ErrBackendUnavailable, err)
	}
	defer func() { _ = resp.Body.Close() }()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, errBodyLimit))
	if resp.StatusCode >= http.StatusInternalServerError {
		return fmt.Errorf("%w: 探测收到 HTTP %d", ErrBackendUnavailable, resp.StatusCode)
	}
	return nil
}

// Invoke 完成一次认知请求全链路：共享 codec 渲染 → dialect 出站调用 →
// 共享解码器严格解码 → usage 归一化。一次失败即结构化返回（无静默重试，
// 重试与降级归 Router）。
func (a *OpenAICompatAdapter) Invoke(ctx context.Context, env *cognition.Envelope) (*cognition.Result, error) {
	if !a.configured {
		return nil, ErrNotConfigured
	}
	prompt, err := RenderPrompt(env)
	if err != nil {
		return nil, err
	}

	var req *http.Request
	switch a.dialect {
	case dialectAnthropicMessages:
		req, err = a.newAnthropicRequest(ctx, env, prompt)
	default:
		req, err = a.newChatCompletionsRequest(ctx, prompt)
	}
	if err != nil {
		return nil, err
	}

	body, err := a.roundTrip(ctx, req)
	if err != nil {
		return nil, err
	}

	var text, model string
	var usage cognition.TokenUsage
	switch a.dialect {
	case dialectAnthropicMessages:
		text, model, usage, err = parseAnthropicResponse(body)
	default:
		text, model, usage, err = parseChatCompletionsResponse(body)
	}
	if err != nil {
		return nil, err
	}

	value, err := DecodeReturn(env.ReturnSchema, text)
	if err != nil {
		return nil, err
	}
	if model == "" {
		model = a.model
	}
	return &cognition.Result{Value: value, Model: model, Usage: usage}, nil
}

// Capabilities 返回 Configure 期算好的声明（HTTP 类保守基线 + params 覆写）。
func (a *OpenAICompatAdapter) Capabilities() cognition.AgentCaps { return a.caps }

// Close 释放空闲连接。无子进程、无会话状态，天然幂等。
func (a *OpenAICompatAdapter) Close() error {
	if a.client != nil {
		a.client.CloseIdleConnections()
	}
	return nil
}

// chatMessage 是两 dialect 共用的消息形状（单轮 user 提问：认知请求的
// 全部上下文已由 codec 渲染进 prompt，不需要多轮会话）。
type chatMessage struct {
	Role    string `json:"role"`
	Content string `json:"content"`
}

// newChatCompletionsRequest 构造缺省 dialect 的出站请求：
// POST {base_url}/chat/completions（base_url 含版本段与否由端点决定，如
// OpenAI 形态惯例 base_url 以 /v1 结尾），Bearer 鉴权。response_format 是
// 结构化输出增强（design D6）：提高 JSON 首发成功率，失败判定仍只看
// 共享解码器的严格解码，不支持该字段的端点忽略之即可。
func (a *OpenAICompatAdapter) newChatCompletionsRequest(ctx context.Context, prompt string) (*http.Request, error) {
	payload := map[string]any{
		"model":           a.model,
		"messages":        []chatMessage{{Role: "user", Content: prompt}},
		"response_format": map[string]string{"type": "json_object"},
	}
	req, err := a.newJSONRequest(ctx, a.baseURL+"/chat/completions", payload)
	if err != nil {
		return nil, err
	}
	if a.apiKeyRef != "" {
		key, err := a.resolveAPIKey()
		if err != nil {
			return nil, err
		}
		req.Header.Set("Authorization", "Bearer "+key)
	}
	return req, nil
}

// newAnthropicRequest 构造 anthropic-messages dialect 的出站请求：
// POST {base_url}/v1/messages + x-api-key / anthropic-version 鉴权头。
// 路径约定：base_url 不含版本段（如 https://api.anthropic.com）——适配器
// 固定拼 /v1/messages，不对 base_url 做去重启发式（配置错误应显式暴露，
// 正确写法由手动验收清单的配置示例给出）。
func (a *OpenAICompatAdapter) newAnthropicRequest(ctx context.Context, env *cognition.Envelope, prompt string) (*http.Request, error) {
	// Messages API 强制 max_tokens；信封预算更紧时向下裁剪（预算是硬上限）。
	maxTokens := int64(defaultAnthropicMaxTokens)
	if b := env.Constraints.BudgetTokens; b > 0 && b < maxTokens {
		maxTokens = b
	}
	payload := map[string]any{
		"model":      a.model,
		"max_tokens": maxTokens,
		"messages":   []chatMessage{{Role: "user", Content: prompt}},
	}
	req, err := a.newJSONRequest(ctx, a.baseURL+"/v1/messages", payload)
	if err != nil {
		return nil, err
	}
	req.Header.Set("anthropic-version", anthropicVersion)
	if a.apiKeyRef != "" {
		key, err := a.resolveAPIKey()
		if err != nil {
			return nil, err
		}
		req.Header.Set("x-api-key", key)
	}
	return req, nil
}

func (a *OpenAICompatAdapter) newJSONRequest(ctx context.Context, url string, payload any) (*http.Request, error) {
	body, err := json.Marshal(payload)
	if err != nil {
		return nil, fmt.Errorf("%w: 编码请求失败: %v", ErrBackendUnavailable, err)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(body))
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrBackendUnavailable, err)
	}
	req.Header.Set("Content-Type", "application/json")
	return req, nil
}

// resolveAPIKey 在出站瞬间解析凭据占位（design D7）：返回值只写入请求
// 鉴权头，绝不落适配器字段。失败包装 ErrSecretResolve——错误信息只含
// 占位符名；resolver 自身错误按 SecretResolver 契约同样不含明文。
func (a *OpenAICompatAdapter) resolveAPIKey() (string, error) {
	key, err := a.secrets.Resolve(a.apiKeyRef)
	if err != nil {
		return "", fmt.Errorf("%w: 解析 %s 失败: %v", ErrSecretResolve, a.apiKeyRef, err)
	}
	return key, nil
}

// roundTrip 执行一次出站调用并读回 2xx 响应体。传输失败与非 2xx 归
// ErrBackendUnavailable；ctx 取消/超时原样上抛（Router 契约要求可辨识）。
func (a *OpenAICompatAdapter) roundTrip(ctx context.Context, req *http.Request) ([]byte, error) {
	resp, err := a.client.Do(req)
	if err != nil {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return nil, ctxErr
		}
		return nil, fmt.Errorf("%w: %v", ErrBackendUnavailable, err)
	}
	defer func() { _ = resp.Body.Close() }()
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxResponseBody))
	if err != nil {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return nil, ctxErr
		}
		return nil, fmt.Errorf("%w: 读取响应失败: %v", ErrBackendUnavailable, err)
	}
	if resp.StatusCode < http.StatusOK || resp.StatusCode >= http.StatusMultipleChoices {
		return nil, fmt.Errorf("%w: HTTP %d: %s", ErrBackendUnavailable, resp.StatusCode, summarizeBody(body))
	}
	return body, nil
}

// parseChatCompletionsResponse 提取 choices[0].message.content 与
// usage.prompt_tokens/completion_tokens。usage 缺失时字段零值直接归一化
// 上报零值——不做任何本地估算（I-4）。
func parseChatCompletionsResponse(body []byte) (text, model string, usage cognition.TokenUsage, err error) {
	var resp struct {
		Model   string `json:"model"`
		Choices []struct {
			Message struct {
				Content string `json:"content"`
			} `json:"message"`
		} `json:"choices"`
		Usage struct {
			PromptTokens     int64 `json:"prompt_tokens"`
			CompletionTokens int64 `json:"completion_tokens"`
		} `json:"usage"`
	}
	if uerr := json.Unmarshal(body, &resp); uerr != nil {
		return "", "", cognition.TokenUsage{},
			fmt.Errorf("%w: 响应不是合法 chat-completions 形状: %v", ErrBackendUnavailable, uerr)
	}
	if len(resp.Choices) == 0 {
		return "", "", cognition.TokenUsage{}, fmt.Errorf("%w: 响应缺 choices", ErrBackendUnavailable)
	}
	return resp.Choices[0].Message.Content, resp.Model,
		NormalizeUsage(resp.Usage.PromptTokens, resp.Usage.CompletionTokens), nil
}

// parseAnthropicResponse 提取首个 text 内容块与 usage.input_tokens/
// output_tokens（Messages API 的 usage 字段名差异在此收敛，I-4 同上）。
func parseAnthropicResponse(body []byte) (text, model string, usage cognition.TokenUsage, err error) {
	var resp struct {
		Model   string `json:"model"`
		Content []struct {
			Type string `json:"type"`
			Text string `json:"text"`
		} `json:"content"`
		Usage struct {
			InputTokens  int64 `json:"input_tokens"`
			OutputTokens int64 `json:"output_tokens"`
		} `json:"usage"`
	}
	if uerr := json.Unmarshal(body, &resp); uerr != nil {
		return "", "", cognition.TokenUsage{},
			fmt.Errorf("%w: 响应不是合法 anthropic-messages 形状: %v", ErrBackendUnavailable, uerr)
	}
	for _, block := range resp.Content {
		if block.Type == "text" {
			return block.Text, resp.Model,
				NormalizeUsage(resp.Usage.InputTokens, resp.Usage.OutputTokens), nil
		}
	}
	return "", "", cognition.TokenUsage{}, fmt.Errorf("%w: 响应缺 text 内容块", ErrBackendUnavailable)
}

// summarizeBody 截断响应 body 用于错误信息：诊断够用即可，防止超长或
// 意外回显的内容进入日志与审计面（I-5）。
func summarizeBody(body []byte) string {
	s := strings.TrimSpace(string(body))
	if len(s) > errBodyLimit {
		s = s[:errBodyLimit] + "…(截断)"
	}
	return s
}
