// mcpclient.go 实现 type: mcp-client 适配器（tasks 2.1–2.3，design D2/D8）：
// 以 MCP client 身份拉起外部 Agent 的 MCP server 子进程（缺省对齐
// `codex mcp-server` stdio 形态），经会话创建/续写工具承载认知请求，
// 以 run_id → threadId 进程内映射维持 Codex 会话上下文。
//
// 关键约束：
//   - SDK 类型只在包内流转，绝不出现在任何导出签名（design D2，守护 8.6）；
//   - 一次失败即结构化返回，不自行重试（Router 单点重试契约）——唯一例外
//     是 threadId 失效后的单次会话重建，那是 spec 明文的会话语义而非重试；
//   - approval-policy/sandbox 以保守值受控下发：底座只索取结构化认知答案，
//     不授权 Agent 侧本地命令执行与文件写入（spec「受控下发不放权本地执行」）；
//   - Codex stdio 形态无出站凭据需要：secrets 端口仅注入持有，本适配器当前
//     不解析任何占位——无解析点即无明文泄漏面（I-5）。
package adapters

import (
	"container/list"
	"context"
	"encoding/json"
	"fmt"
	"os/exec"
	"strconv"
	"strings"
	"sync"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/WW-AI-Lab/Agent-RPA/internal/cognition"
)

// MCP client 适配器的 params key 约定（spec「MCP client 适配器（Codex 会话
// 保持）」）。工具名与会话参数全部可覆写：codex 版本演进导致协议细节漂移时
// 改配置即可适配，不必改代码（design Risks「协议细节漂移」）。
const (
	paramMCPCommand       = "command"
	paramMCPArgs          = "args"
	paramSessionCacheSize = "session_cache_size"
	paramToolCreate       = "tool_create"
	paramToolReply        = "tool_reply"
	paramThreadParam      = "thread_param"
	paramPromptParam      = "prompt_param"
	paramApprovalPolicy   = "approval_policy"
	paramCodexSandbox     = "codex_sandbox"
)

// 缺省值按实测 codex mcp-server 形态冻结（design Open Questions：params
// 可覆写已为版本漂移留了缓冲）。
const (
	defaultToolCreate  = "codex"
	defaultToolReply   = "codex-reply"
	defaultThreadParam = "threadId"
	defaultPromptParam = "prompt"
	// 保守受控档位：never = 不进入任何批准流程（配合只读沙箱即"无权可批"），
	// read-only = 文件系统只读。合成语义：不授权 Agent 本地命令执行/文件写入。
	defaultApprovalPolicy = "never"
	defaultCodexSandbox   = "read-only"
	// 128 覆盖常规批量并发的活跃 Run 数；逐出只意味着重建会话丢上下文，
	// 不失败，故不设更大缺省值（Risks「映射无界增长」）。
	defaultSessionCacheSize = 128
)

// 发往 codex 工具的受控参数 wire key（Codex CLI 的 kebab-case 约定）。
// 与 params 覆写 key（snake_case）刻意分离：前者是对端协议形状，后者是
// 本仓库配置面约定。
const (
	wireApprovalPolicy = "approval-policy"
	wireSandbox        = "sandbox"
)

// mcpClientSettings 是 Configure 期解析冻结的运行参数（Invoke 期零解析）。
type mcpClientSettings struct {
	command        string
	args           []string
	toolCreate     string
	toolReply      string
	threadParam    string
	promptParam    string
	approvalPolicy string
	sandbox        string
	cacheSize      int
}

// MCPClientAdapter 以 MCP client 身份对接 Agent 的 MCP server（Codex 缺省档）。
type MCPClientAdapter struct {
	// secrets 是 I-5 消费端口：Codex stdio 形态当前无出站凭据，保留注入
	// 以便未来 params 引入凭据时在出站瞬间解析，不提前实现。
	secrets SecretResolver

	// dialer 是测试注入点：非 nil 时替代子进程拨号（InMemoryTransport
	// 直连进程内 fake server，仍走真实 initialize 握手）。字段非导出且仅
	// 包内测试赋值，SDK 类型不进导出面（design D2）。
	dialer func(ctx context.Context) (*mcp.ClientSession, error)

	mu         sync.Mutex
	settings   mcpClientSettings
	caps       cognition.AgentCaps
	configured bool
	closed     bool
	// conn 懒建立、跨 Invoke 复用；传输层失败时丢弃，下次 Invoke 重拨
	// （子进程崩溃经此路径自愈，design Quality Attributes「可靠性」）。
	conn     *mcp.ClientSession
	sessions *threadCache
}

var _ cognition.Adapter = (*MCPClientAdapter)(nil)

// NewMCPClientAdapter 创建 MCP client 适配器；secrets 供 params 中的
// %vault:...% 占位在出站瞬间解析（Codex stdio 缺省档无此需要）。
func NewMCPClientAdapter(secrets SecretResolver) *MCPClientAdapter {
	return &MCPClientAdapter{secrets: secrets}
}

func (a *MCPClientAdapter) Configure(cfg cognition.AdapterConfig) error {
	caps, err := ApplyCapsOverrides(CapsForType(cognition.AdapterMCPClient), cfg.Params)
	if err != nil {
		return err
	}
	settings, err := parseMCPClientSettings(cfg.Params)
	if err != nil {
		return err
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	a.settings, a.caps = settings, caps
	a.sessions = newThreadCache(settings.cacheSize)
	a.configured = true
	return nil
}

// parseMCPClientSettings 在 Configure 期完成全部 params 解析与校验：
// 配置错误应在装配期暴露（ErrConfig），不留到运行期。
func parseMCPClientSettings(params map[string]string) (mcpClientSettings, error) {
	s := mcpClientSettings{
		toolCreate:     defaultToolCreate,
		toolReply:      defaultToolReply,
		threadParam:    defaultThreadParam,
		promptParam:    defaultPromptParam,
		approvalPolicy: defaultApprovalPolicy,
		sandbox:        defaultCodexSandbox,
		cacheSize:      defaultSessionCacheSize,
	}
	s.command = strings.TrimSpace(params[paramMCPCommand])
	if s.command == "" {
		return s, fmt.Errorf("%w: params.%s 必填（MCP server 启动命令，如 \"codex\"）",
			ErrConfig, paramMCPCommand)
	}
	// args 按空白切分，不支持引号转义：配置面保持简单，复杂命令行
	// 交给用户侧 wrapper 脚本承载。
	if raw := strings.TrimSpace(params[paramMCPArgs]); raw != "" {
		s.args = strings.Fields(raw)
	}
	if raw, ok := params[paramSessionCacheSize]; ok {
		n, err := strconv.Atoi(raw)
		if err != nil || n < 1 {
			return s, fmt.Errorf("%w: params.%s 须为正整数, got %q",
				ErrConfig, paramSessionCacheSize, raw)
		}
		s.cacheSize = n
	}
	for key, dst := range map[string]*string{
		paramToolCreate:     &s.toolCreate,
		paramToolReply:      &s.toolReply,
		paramThreadParam:    &s.threadParam,
		paramPromptParam:    &s.promptParam,
		paramApprovalPolicy: &s.approvalPolicy,
		paramCodexSandbox:   &s.sandbox,
	} {
		if raw, ok := params[key]; ok && strings.TrimSpace(raw) != "" {
			*dst = strings.TrimSpace(raw)
		}
	}
	return s, nil
}

// Probe 做连接 + initialize 握手 + ping 探测；失败包装 ErrBackendUnavailable
// 交由装配链降级告警（design D9：Probe 失败不阻断启动）。
func (a *MCPClientAdapter) Probe(ctx context.Context) error {
	a.mu.Lock()
	configured := a.configured
	a.mu.Unlock()
	if !configured {
		return ErrNotConfigured
	}
	conn, err := a.ensureConn(ctx)
	if err != nil {
		return err
	}
	if err := conn.Ping(ctx, nil); err != nil {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return ctxErr
		}
		a.dropConn(conn)
		return fmt.Errorf("%w: MCP ping 失败: %w", ErrBackendUnavailable, err)
	}
	return nil
}

// Invoke 完成全链路：共享渲染 → 会话工具调用（首请求建会话/后续续写）→
// 文本提取 → 共享严格解码 → usage 归一化 → Result。
func (a *MCPClientAdapter) Invoke(ctx context.Context, env *cognition.Envelope) (*cognition.Result, error) {
	a.mu.Lock()
	if !a.configured {
		a.mu.Unlock()
		return nil, ErrNotConfigured
	}
	if a.closed {
		a.mu.Unlock()
		return nil, fmt.Errorf("%w: 适配器已关闭", ErrBackendUnavailable)
	}
	settings, sessions := a.settings, a.sessions
	a.mu.Unlock()

	// 已取消的 ctx 必须在任何出站动作（拨号/工具调用）之前及时返回。
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	prompt, err := RenderPrompt(env)
	if err != nil {
		return nil, err
	}
	conn, err := a.ensureConn(ctx)
	if err != nil {
		return nil, err
	}

	// 同 Run 的会话往返在 entry 锁内串行化：并发请求最多触发一次会话创建，
	// 也不会交叉写坏 threadId 映射（design Risks「并发串扰」）。
	entry := sessions.entryFor(env.RunID)
	entry.mu.Lock()
	defer entry.mu.Unlock()

	ex, err := a.callCodex(ctx, conn, settings, entry.threadID, prompt)
	if err != nil {
		return nil, a.transportFailure(ctx, conn, err)
	}
	if ex.isError && entry.threadID != "" && codexStaleThreadError(ex.text) {
		// threadId 失效重建一次（spec：MUST 重建会话而非失败）。仅此一次：
		// 重建后仍失败则交 Router 降级，防止重试放大。
		entry.threadID = ""
		ex, err = a.callCodex(ctx, conn, settings, "", prompt)
		if err != nil {
			return nil, a.transportFailure(ctx, conn, err)
		}
	}
	if ex.isError {
		return nil, fmt.Errorf("%w: 后端工具报错: %s", ErrBackendUnavailable, ex.text)
	}
	if ex.threadID != "" {
		entry.threadID = ex.threadID
	}

	value, err := DecodeReturn(env.ReturnSchema, ex.text)
	if err != nil {
		return nil, err
	}
	return &cognition.Result{
		Value: value,
		Model: ex.model,
		Usage: NormalizeUsage(ex.usageIn, ex.usageOut),
	}, nil
}

func (a *MCPClientAdapter) Capabilities() cognition.AgentCaps {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.caps
}

// Close 终止到 MCP server 的连接并清空会话映射；幂等。stdio 形态下由 SDK
// 关闭子进程 stdin 等待退出、超时升级 SIGTERM/kill，不遗留孤儿进程。
func (a *MCPClientAdapter) Close() error {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.closed = true
	if a.sessions != nil {
		a.sessions.purge()
	}
	conn := a.conn
	a.conn = nil
	if conn == nil {
		return nil
	}
	return conn.Close()
}

// ensureConn 懒建立并复用连接。拨号在适配器锁内串行：MCP server 子进程是
// 单实例资源，并发重复拨号会拉起多个子进程。
func (a *MCPClientAdapter) ensureConn(ctx context.Context) (*mcp.ClientSession, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.closed {
		return nil, fmt.Errorf("%w: 适配器已关闭", ErrBackendUnavailable)
	}
	if a.conn != nil {
		return a.conn, nil
	}
	conn, err := a.dial(ctx)
	if err != nil {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return nil, ctxErr
		}
		return nil, fmt.Errorf("%w: 连接 MCP 后端失败: %w", ErrBackendUnavailable, err)
	}
	a.conn = conn
	return conn, nil
}

// dial 建立 MCP 会话（含 initialize 握手）。ctx 只控制握手过程；连接生命
// 周期由 Close 显式回收，不绑定单次调用的 ctx。
func (a *MCPClientAdapter) dial(ctx context.Context) (*mcp.ClientSession, error) {
	if a.dialer != nil {
		return a.dialer(ctx)
	}
	transport := &mcp.CommandTransport{Command: exec.Command(a.settings.command, a.settings.args...)}
	client := mcp.NewClient(&mcp.Implementation{Name: "praxis-cognition", Version: "0.1.0"}, nil)
	return client.Connect(ctx, transport, nil)
}

// dropConn 丢弃疑似失效的缓存连接，让下次 Invoke 重拨。只在传入连接仍是
// 当前缓存时生效：并发路径下避免误杀他人刚建好的新连接。
func (a *MCPClientAdapter) dropConn(conn *mcp.ClientSession) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.conn == conn {
		a.conn = nil
	}
	_ = conn.Close()
}

// transportFailure 归一化协议层调用失败：ctx 已取消时如实上报取消（契约
// 要求 errors.Is(err, context.Canceled)，取消不是后端故障不丢连接）；
// 否则视连接不可信予以丢弃并包装 ErrBackendUnavailable。
func (a *MCPClientAdapter) transportFailure(ctx context.Context, conn *mcp.ClientSession, err error) error {
	if ctxErr := ctx.Err(); ctxErr != nil {
		return ctxErr
	}
	a.dropConn(conn)
	return fmt.Errorf("%w: MCP 工具调用失败: %w", ErrBackendUnavailable, err)
}

// callCodex 发出一次会话工具调用：threadID 为空走会话创建工具（携带保守
// 受控参数），否则走续写工具携带 threadId。
func (a *MCPClientAdapter) callCodex(ctx context.Context, conn *mcp.ClientSession, s mcpClientSettings, threadID, prompt string) (codexExchange, error) {
	name := s.toolReply
	args := map[string]any{s.promptParam: prompt}
	if threadID == "" {
		name = s.toolCreate
		args[wireApprovalPolicy] = s.approvalPolicy
		args[wireSandbox] = s.sandbox
	} else {
		args[s.threadParam] = threadID
	}
	res, err := conn.CallTool(ctx, &mcp.CallToolParams{Name: name, Arguments: args})
	if err != nil {
		return codexExchange{}, err
	}
	return parseCodexToolResult(res, s.threadParam), nil
}

// codexExchange 是一次工具调用的归一化观测值：SDK 响应类型在此收敛为
// 包内纯值，后续链路（解码/归一化）不再触碰 SDK 类型。
type codexExchange struct {
	text     string
	threadID string
	model    string
	usageIn  int64
	usageOut int64
	isError  bool
}

// parseCodexToolResult 从 CallToolResult 提取文本输出与会话/计量元信息。
// threadId/model/usage 依次在 structuredContent、_meta 中查找；usage 取不到
// 一律零值，绝不本地估算（I-4）。
func parseCodexToolResult(res *mcp.CallToolResult, threadKey string) codexExchange {
	ex := codexExchange{isError: res.IsError}
	var parts []string
	for _, c := range res.Content {
		if tc, ok := c.(*mcp.TextContent); ok {
			parts = append(parts, tc.Text)
		}
	}
	ex.text = strings.Join(parts, "\n")

	structured, _ := res.StructuredContent.(map[string]any)
	sources := []map[string]any{structured, map[string]any(res.Meta)}

	ex.threadID = codexFirstString(sources, threadKey)
	if ex.threadID == "" {
		// 兜底：部分版本把会话信息随文本 JSON 返回。只在结构化通道缺失时
		// 扫描，正常输出的严格解码路径不受影响。
		for _, p := range parts {
			var obj map[string]any
			if json.Unmarshal([]byte(p), &obj) == nil {
				if v, ok := obj[threadKey].(string); ok && v != "" {
					ex.threadID = v
					break
				}
			}
		}
	}
	ex.model = codexFirstString(sources, "model")
	for _, src := range sources {
		usage, ok := src["usage"].(map[string]any)
		if !ok {
			continue
		}
		// Codex 生态存在 snake_case（事件流）与 camelCase（JS 侧）两种拼写，
		// 都按实报读取；这是取值兼容而非估算。
		ex.usageIn = codexTokenCount(usage, "input_tokens", "inputTokens")
		ex.usageOut = codexTokenCount(usage, "output_tokens", "outputTokens")
		break
	}
	return ex
}

func codexFirstString(sources []map[string]any, key string) string {
	for _, src := range sources {
		if v, ok := src[key].(string); ok && v != "" {
			return v
		}
	}
	return ""
}

func codexTokenCount(usage map[string]any, keys ...string) int64 {
	for _, k := range keys {
		switch n := usage[k].(type) {
		case float64:
			return int64(n)
		case int64:
			return n
		case int:
			return int64(n)
		case json.Number:
			if i, err := n.Int64(); err == nil {
				return i
			}
		}
	}
	return 0
}

// codexStaleThreadError 判定工具报错是否"会话不存在/失效"。codex 各版本
// 措辞不一，按「会话名词 + 失效谓词」组合保守匹配；漏判只是少一次重建
// （Router 照常降级人工），不会造成重试放大。
func codexStaleThreadError(text string) bool {
	t := strings.ToLower(text)
	hasNoun := false
	for _, noun := range []string{"thread", "session", "conversation"} {
		if strings.Contains(t, noun) {
			hasNoun = true
			break
		}
	}
	if !hasNoun {
		return false
	}
	for _, pred := range []string{"not found", "unknown", "invalid", "expired", "does not exist", "no longer", "missing"} {
		if strings.Contains(t, pred) {
			return true
		}
	}
	return false
}

// threadCache 是 run_id → threadId 的并发安全 LRU 映射（design D8 +
// Risks「映射无界增长」）：容量上界逐出最久未用的 Run；被逐出的 Run 下次
// 请求重建会话——丢历史但不失败。
type threadCache struct {
	mu    sync.Mutex
	limit int
	order *list.List // front = 最近使用；element.Value 为 *threadLRUItem
	byRun map[string]*list.Element
}

type threadLRUItem struct {
	runID string
	entry *threadEntry
}

// threadEntry 持有单个 Run 的会话状态。mu 串行化「查 threadId → 工具调用 →
// 存 threadId」全程：同 Run 并发请求最多一次会话创建，且不会打乱续写顺序。
type threadEntry struct {
	mu       sync.Mutex
	threadID string
}

func newThreadCache(limit int) *threadCache {
	return &threadCache{limit: limit, order: list.New(), byRun: map[string]*list.Element{}}
}

// entryFor 取（或新建）runID 的会话条目并刷新其 LRU 位次，超上界逐出最旧
// 条目。已被逐出条目上的在途调用不受影响：它写回的 threadId 随条目一起
// 废弃，该 Run 下次请求自然重建。
func (c *threadCache) entryFor(runID string) *threadEntry {
	c.mu.Lock()
	defer c.mu.Unlock()
	if el, ok := c.byRun[runID]; ok {
		c.order.MoveToFront(el)
		return el.Value.(*threadLRUItem).entry
	}
	item := &threadLRUItem{runID: runID, entry: &threadEntry{}}
	c.byRun[runID] = c.order.PushFront(item)
	for len(c.byRun) > c.limit {
		back := c.order.Back()
		c.order.Remove(back)
		delete(c.byRun, back.Value.(*threadLRUItem).runID)
	}
	return item.entry
}

func (c *threadCache) purge() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.order.Init()
	c.byRun = map[string]*list.Element{}
}
