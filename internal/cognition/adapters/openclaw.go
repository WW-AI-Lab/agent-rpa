// openclaw.go 实现 type: cli 适配器：对接 openclaw 类本地守护/gateway
// （tasks 4.1/4.2，spec「openclaw CLI 适配器沙箱强制」，蓝图 10 §5/§8）。
//
// R11 四重防线中本文件机器强制前三重：
//  1. Configure 拒绝未声明 sandbox: isolated 的装配；
//  2. endpoint 仅接受 loopback 字面 IP / localhost / UDS，非本机地址拒绝；
//  3. Agent 输出只经共享解码器归一化为结构化返回——本文件不 import
//     os/exec，对返回内容不存在任何本机执行路径（写动作建议由 Router
//     写动作护栏拦截，不归适配器）。
//
// 第四重（未隔离 CLI 不得任 detached 默认驱动）由 cognition/config.go 的
// 既有启动校验独立承担，与本文件叠加、互不依赖。
//
// gateway 最小协议面（design Risks「openclaw gateway 协议面不稳定」：
// 只依赖"文本进/文本出 + usage"，endpoint/path 经 params 可配，形状先冻结；
// openclaw 侧协议演进由本机薄网关层吸收，不波及适配器与信封契约）：
//
//	POST {endpoint}{path}    path 缺省 /v1/cognition（params.path 覆写）
//	请求  {"prompt": "<共享 codec 渲染产物>", "budget_tokens": 12345}
//	响应  {"text": "<Agent 原始文本输出>", "model": "...",
//	       "usage": {"input_tokens": 21, "output_tokens": 8}}
//
// usage 缺失上报零值不估算（I-4）；text 经共享 DecodeReturn 严格解码。
package adapters

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"sync"

	"github.com/WW-AI-Lab/Agent-RPA/internal/cognition"
)

// openclaw 适配器的 params key 约定。
const (
	openclawParamEndpoint = "endpoint"
	openclawParamPath     = "path"
	openclawParamAPIKey   = "api_key"
)

// openclawDefaultPath 是 gateway 认知端点的缺省路径。协议面不稳定
// （design Risks），路径经 params.path 覆写即可适配新版本，不改代码。
const openclawDefaultPath = "/v1/cognition"

// openclawUDSHost 是 UDS 形态下请求 URL 的占位 host：HTTP/1.1 请求行
// 语法上需要 host，实际寻址完全由 Transport 的 unix 拨号完成。
const openclawUDSHost = "openclaw-uds"

// openclawMaxResponseBytes 限制 gateway 响应体读取上界。最小协议面是
// 文本问答，正常应答远小于此；上界防失控 gateway 拖垮控制面内存。
const openclawMaxResponseBytes = 8 << 20

// openclawIsolationHint 是隔离约束的统一说明，附在一切 endpoint/sandbox
// 拒绝错误上：拒绝必须可解释，运维才能改对配置而不是绕过约束。
const openclawIsolationHint = "openclaw 类 Agent 具系统级权限且有历史 CVE（蓝图 R11 / 10 §8），" +
	"认知请求只允许发往本机隔离实例：http://127.x.x.x / http://localhost / " +
	"http://[::1]（loopback）或 unix:///path/to.sock（UDS）"

// openclawRequest / openclawResponse 是 gateway 最小协议面的 wire 形状
// （见文件头注释）。形状先冻结：新增字段属协议演进，须回 change 流程。
type openclawRequest struct {
	Prompt       string `json:"prompt"`
	BudgetTokens int64  `json:"budget_tokens"`
}

type openclawUsageWire struct {
	InputTokens  int64 `json:"input_tokens"`
	OutputTokens int64 `json:"output_tokens"`
}

type openclawResponse struct {
	Text  string            `json:"text"`
	Model string            `json:"model"`
	Usage openclawUsageWire `json:"usage"`
}

// openclawEndpoint 是 endpoint 校验通过后缓存的出站寻址信息。
type openclawEndpoint struct {
	// requestBase 是出站 HTTP URL 的 scheme://host[:port][/base] 前缀。
	requestBase string
	// network/dialAddr 供 Probe 直接拨号（tcp host:port 或 unix socket 路径）。
	network  string
	dialAddr string
	// socketPath 仅 UDS 形态非空。
	socketPath string
}

// OpenClawAdapter 对接 openclaw 类本地守护/gateway（R11 沙箱强制）。
type OpenClawAdapter struct {
	secrets SecretResolver

	// mu 保护配置态：Configure 归装配期，但 Router 可能并发 Invoke，
	// Close 也可能与进行中的调用并发，读写一律过锁取快照。
	mu         sync.Mutex
	configured bool
	caps       cognition.AgentCaps
	requestURL string
	network    string
	dialAddr   string
	// apiKeyRef 只存 %vault:...% 占位；明文仅在出站构造瞬间存在（I-5/D7）。
	apiKeyRef string
	client    *http.Client
}

var _ cognition.Adapter = (*OpenClawAdapter)(nil)

// NewOpenClawAdapter 创建 openclaw CLI 适配器。
func NewOpenClawAdapter(secrets SecretResolver) *OpenClawAdapter {
	return &OpenClawAdapter{secrets: secrets}
}

// Configure 执行三重隔离强制（全部包装 ErrConfig）后缓存配置与能力声明。
// 通过校验才置 configured：半配置状态不可用，失败的适配器不得进注册表。
func (a *OpenClawAdapter) Configure(cfg cognition.AdapterConfig) error {
	if cfg.Sandbox != cognition.SandboxIsolated {
		return fmt.Errorf("%w: type: cli 适配器必须声明 sandbox: %s 才能装配；%s",
			ErrConfig, cognition.SandboxIsolated, openclawIsolationHint)
	}

	ep, err := parseOpenClawEndpoint(cfg.Params[openclawParamEndpoint])
	if err != nil {
		return err
	}

	// 机密参数 Configure 期只查占位形态，不解析不缓存明文（I-5/D7）；
	// 错误信息只报字段名——错误串是日志面，绝不回显疑似明文的值。
	for key, value := range cfg.Params {
		if openclawIsSecretParamKey(key) && !vaultRefPattern.MatchString(value) {
			return fmt.Errorf("%w: params.%s 疑似明文机密，只允许 %%vault:...%% 占位引用（值已隐去）",
				ErrConfig, key)
		}
	}

	caps, err := ApplyCapsOverrides(CapsForType(cognition.AdapterCLI), cfg.Params)
	if err != nil {
		return err
	}

	path := cfg.Params[openclawParamPath]
	if path == "" {
		path = openclawDefaultPath
	} else if !strings.HasPrefix(path, "/") {
		path = "/" + path
	}

	transport := &http.Transport{}
	if ep.network == "unix" {
		socket := ep.socketPath
		transport.DialContext = func(ctx context.Context, _, _ string) (net.Conn, error) {
			return (&net.Dialer{}).DialContext(ctx, "unix", socket)
		}
	}

	a.mu.Lock()
	defer a.mu.Unlock()
	if a.client != nil {
		// 重复 Configure 时先释放旧连接池，避免旧端点连接泄漏。
		a.client.CloseIdleConnections()
	}
	a.caps = caps
	a.requestURL = ep.requestBase + path
	a.network = ep.network
	a.dialAddr = ep.dialAddr
	a.apiKeyRef = cfg.Params[openclawParamAPIKey]
	// 不设 client 级 Timeout：超时与取消统一由 Router 经 ctx 下发。
	a.client = &http.Client{Transport: transport}
	a.configured = true
	return nil
}

// Probe 轻量探测 endpoint 可达：只做 TCP/UDS 拨号，不依赖 gateway 的
// HTTP 路由面——协议面不稳定，健康路径未冻结（design Risks），传输可达
// 已足够支撑"启动期告警降级"的判定（I-6）。
func (a *OpenClawAdapter) Probe(ctx context.Context) error {
	a.mu.Lock()
	configured, network, dialAddr := a.configured, a.network, a.dialAddr
	a.mu.Unlock()
	if !configured {
		return ErrNotConfigured
	}

	conn, err := (&net.Dialer{}).DialContext(ctx, network, dialAddr)
	if err != nil {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return ctxErr
		}
		return fmt.Errorf("%w: %v", ErrBackendUnavailable, err)
	}
	_ = conn.Close()
	return nil
}

// Invoke 完成最小交互面全链路：共享 codec 渲染 → POST 本地 gateway →
// 响应 text 经共享解码器严格解码 → usage 归一化。无静默重试（Router 契约）。
func (a *OpenClawAdapter) Invoke(ctx context.Context, env *cognition.Envelope) (*cognition.Result, error) {
	a.mu.Lock()
	configured := a.configured
	client, requestURL, apiKeyRef := a.client, a.requestURL, a.apiKeyRef
	a.mu.Unlock()
	if !configured {
		return nil, ErrNotConfigured
	}

	prompt, err := RenderPrompt(env)
	if err != nil {
		return nil, err
	}
	body, err := json.Marshal(openclawRequest{
		Prompt:       prompt,
		BudgetTokens: env.Constraints.BudgetTokens,
	})
	if err != nil {
		return nil, fmt.Errorf("adapters: openclaw 请求序列化失败: %v", err)
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, requestURL, bytes.NewReader(body))
	if err != nil {
		return nil, fmt.Errorf("%w: 构造 gateway 请求失败: %v", ErrBackendUnavailable, err)
	}
	req.Header.Set("Content-Type", "application/json")
	if apiKeyRef != "" {
		// I-5：出站瞬间解析占位符，明文只写入本次请求的鉴权头，
		// 不落任何字段、日志或错误串（resolver 失败信息只含占位符名）。
		key, err := a.secrets.Resolve(apiKeyRef)
		if err != nil {
			return nil, err
		}
		req.Header.Set("Authorization", "Bearer "+key)
	}

	resp, err := client.Do(req)
	if err != nil {
		// ctx 取消优先于"后端不可达"：Router 依赖取消语义区分主动中断
		// 与后端故障，两者的降级路径不同。
		if ctxErr := ctx.Err(); ctxErr != nil {
			return nil, ctxErr
		}
		return nil, fmt.Errorf("%w: %v", ErrBackendUnavailable, err)
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("%w: gateway 返回 HTTP %d", ErrBackendUnavailable, resp.StatusCode)
	}
	raw, err := io.ReadAll(io.LimitReader(resp.Body, openclawMaxResponseBytes))
	if err != nil {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return nil, ctxErr
		}
		return nil, fmt.Errorf("%w: 读取 gateway 响应失败: %v", ErrBackendUnavailable, err)
	}

	// gateway 信封宽容读取（多余字段不拒）：协议面不稳定，信封破损属
	// 后端协议故障归 ErrBackendUnavailable；严格性只施加在 Agent 文本
	// 输出的共享解码上（ErrDecode），两级判据不混同。
	var wire openclawResponse
	if err := json.Unmarshal(raw, &wire); err != nil {
		return nil, fmt.Errorf("%w: gateway 响应非法 JSON: %v", ErrBackendUnavailable, err)
	}

	// R11 第三重防线：wire.Text 无论内容为何（含命令式建议），只经共享
	// 解码器归一化为结构化返回值交给 Router——本适配器没有执行路径。
	value, err := DecodeReturn(env.ReturnSchema, wire.Text)
	if err != nil {
		return nil, err
	}
	return &cognition.Result{
		Value: value,
		Model: wire.Model,
		Usage: NormalizeUsage(wire.Usage.InputTokens, wire.Usage.OutputTokens),
	}, nil
}

// Capabilities 返回 Configure 期缓存的能力声明（CLI 保守基线 + params 覆写）。
func (a *OpenClawAdapter) Capabilities() cognition.AgentCaps {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.caps
}

// Close 幂等释放：连接池只需收回空闲连接，进行中的请求由各自 ctx 管辖。
func (a *OpenClawAdapter) Close() error {
	a.mu.Lock()
	client := a.client
	a.mu.Unlock()
	if client != nil {
		client.CloseIdleConnections()
	}
	return nil
}

// parseOpenClawEndpoint 落实 R11 第二重防线：endpoint 仅接受 loopback
// 字面 IP / localhost / UDS。scheme 只收 http 与 unix——TLS 对 loopback/UDS
// 无增益且徒增证书配置面，最小面不冻结 https。
func parseOpenClawEndpoint(raw string) (*openclawEndpoint, error) {
	if raw == "" {
		return nil, fmt.Errorf("%w: params.%s 必填；%s",
			ErrConfig, openclawParamEndpoint, openclawIsolationHint)
	}
	u, err := url.Parse(raw)
	if err != nil {
		return nil, fmt.Errorf("%w: params.%s %q 无法解析；%s",
			ErrConfig, openclawParamEndpoint, raw, openclawIsolationHint)
	}

	switch u.Scheme {
	case "unix":
		// 只认 unix:///abs/path.sock 三斜线形态：unix://host/path 中的
		// host 语义不明（易被误解为远端寻址），一律拒绝。
		if u.Host != "" || u.Path == "" {
			return nil, fmt.Errorf("%w: params.%s %q 非法 UDS 形态（须形如 unix:///path/to.sock）；%s",
				ErrConfig, openclawParamEndpoint, raw, openclawIsolationHint)
		}
		return &openclawEndpoint{
			requestBase: "http://" + openclawUDSHost,
			network:     "unix",
			dialAddr:    u.Path,
			socketPath:  u.Path,
		}, nil
	case "http":
		host := u.Hostname()
		if !openclawIsLoopbackHost(host) {
			return nil, fmt.Errorf("%w: params.%s %q 指向非本机地址；%s",
				ErrConfig, openclawParamEndpoint, raw, openclawIsolationHint)
		}
		port := u.Port()
		if port == "" {
			port = "80"
		}
		return &openclawEndpoint{
			requestBase: u.Scheme + "://" + u.Host + strings.TrimSuffix(u.Path, "/"),
			network:     "tcp",
			dialAddr:    net.JoinHostPort(host, port),
		}, nil
	default:
		return nil, fmt.Errorf("%w: params.%s %q 的 scheme %q 不受支持；%s",
			ErrConfig, openclawParamEndpoint, raw, u.Scheme, openclawIsolationHint)
	}
}

// openclawIsLoopbackHost 判定 host 是否本机：localhost 字面量按约定放行
// （解析归本机 resolver），其余必须是可静态判定的 loopback 字面 IP——
// 域名不做 DNS 解析，解析结果运行期可变，无法作为隔离约束的静态判据
// （0.0.0.0、公网域名、内网地址在此全部落到拒绝分支）。
func openclawIsLoopbackHost(host string) bool {
	if strings.EqualFold(host, "localhost") {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

// openclawSecretKeyMarkers 与 cognition/config.go 的启动校验语义对齐
// （api_key/auth_token/client_secret/password 等变体子串命中即机密）；
// 在本文件内以 openclaw 前缀私有实现，避免与并行切片在同包撞符号。
var openclawSecretKeyMarkers = []string{"api_key", "token", "secret", "password"}

func openclawIsSecretParamKey(key string) bool {
	lower := strings.ToLower(key)
	for _, marker := range openclawSecretKeyMarkers {
		if strings.Contains(lower, marker) {
			return true
		}
	}
	return false
}
