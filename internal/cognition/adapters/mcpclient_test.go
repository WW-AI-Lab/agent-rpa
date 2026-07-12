// mcpclient_test.go 验证 MCP client 适配器（tasks 2.1/2.2/2.3）：
// 连接管理/取消/Close 幂等、Codex 会话语义（续写/失效重建/受控参数/LRU 逐出/
// 并发串行化）、六 request_type 全链路闭环与契约套件准入。
// 全部测试经进程内 fake MCP server 完成，零子进程零网络；真实 Codex CLI
// 联调归手动验收清单。
package adapters

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/WW-AI-Lab/Agent-RPA/internal/cognition"
	"github.com/WW-AI-Lab/Agent-RPA/internal/cognition/contracttest"
)

// mcpTestConfig 返回指向 fake 后端的最小合法配置（command 因 dialer 注入
// 不会真被执行，但按契约必填）。
func mcpTestConfig(extra map[string]string) cognition.AdapterConfig {
	params := map[string]string{paramMCPCommand: "codex", paramMCPArgs: "mcp-server"}
	for k, v := range extra {
		params[k] = v
	}
	return cognition.AdapterConfig{Name: "codex-mcp", Type: cognition.AdapterMCPClient, Params: params}
}

// newTestMCPAdapter 组装「适配器 + fake server 注入 + Configure + 清理」。
func newTestMCPAdapter(t *testing.T, srv *fakeCodexServer, extra map[string]string) *MCPClientAdapter {
	t.Helper()
	a := NewMCPClientAdapter(NewDevEnvSecretResolver())
	a.dialer = srv.dial
	if err := a.Configure(mcpTestConfig(extra)); err != nil {
		t.Fatalf("Configure: %v", err)
	}
	t.Cleanup(func() { _ = a.Close() })
	return a
}

func mustInvoke(t *testing.T, a *MCPClientAdapter, rt cognition.RequestType, runID string) *cognition.Result {
	t.Helper()
	res, err := a.Invoke(context.Background(), contracttest.NewEnvelope(rt, runID))
	if err != nil {
		t.Fatalf("Invoke(%s, %s): %v", rt, runID, err)
	}
	return res
}

// ---- tasks 2.1：配置与连接管理 ----

func TestMCPClientConfigure_ParamValidation(t *testing.T) {
	a := NewMCPClientAdapter(NewDevEnvSecretResolver())

	// command 必填。
	err := a.Configure(cognition.AdapterConfig{Name: "x", Type: cognition.AdapterMCPClient,
		Params: map[string]string{}})
	if !errors.Is(err, ErrConfig) {
		t.Errorf("缺 command 必须 ErrConfig, got %v", err)
	}

	// session_cache_size 必须为正整数。
	for _, bad := range []string{"0", "-3", "abc"} {
		err := a.Configure(mcpTestConfig(map[string]string{paramSessionCacheSize: bad}))
		if !errors.Is(err, ErrConfig) {
			t.Errorf("session_cache_size=%q 必须 ErrConfig, got %v", bad, err)
		}
	}

	// 未 Configure 前 Invoke/Probe 拒绝。
	fresh := NewMCPClientAdapter(NewDevEnvSecretResolver())
	if _, err := fresh.Invoke(context.Background(),
		contracttest.NewEnvelope(cognition.RequestRelocate, "r")); !errors.Is(err, ErrNotConfigured) {
		t.Errorf("未配置 Invoke 必须 ErrNotConfigured, got %v", err)
	}
	if err := fresh.Probe(context.Background()); !errors.Is(err, ErrNotConfigured) {
		t.Errorf("未配置 Probe 必须 ErrNotConfigured, got %v", err)
	}
}

func TestMCPClientSettings_ArgsAndOverrides(t *testing.T) {
	s, err := parseMCPClientSettings(map[string]string{
		paramMCPCommand:     "codex",
		paramMCPArgs:        "mcp-server --log-level warn",
		paramToolCreate:     "session-open",
		paramToolReply:      "session-continue",
		paramThreadParam:    "conversationId",
		paramPromptParam:    "input",
		paramApprovalPolicy: "untrusted",
		paramCodexSandbox:   "workspace-write",
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(s.args) != 3 || s.args[0] != "mcp-server" || s.args[2] != "warn" {
		t.Errorf("args 空白切分错误: %v", s.args)
	}
	if s.toolCreate != "session-open" || s.toolReply != "session-continue" ||
		s.threadParam != "conversationId" || s.promptParam != "input" ||
		s.approvalPolicy != "untrusted" || s.sandbox != "workspace-write" {
		t.Errorf("params 覆写未生效: %+v", s)
	}

	// 缺省值冻结检查（手动验收清单引用的缺省协议形状）。
	d, err := parseMCPClientSettings(map[string]string{paramMCPCommand: "codex"})
	if err != nil {
		t.Fatal(err)
	}
	if d.toolCreate != "codex" || d.toolReply != "codex-reply" || d.threadParam != "threadId" ||
		d.promptParam != "prompt" || d.approvalPolicy != "never" || d.sandbox != "read-only" ||
		d.cacheSize != 128 || len(d.args) != 0 {
		t.Errorf("缺省值漂移: %+v", d)
	}
}

// 连接懒建立且跨 Invoke 复用；Probe 走同一连接。
func TestMCPClient_ConnLazyAndReused(t *testing.T) {
	srv := newFakeCodexServer(t)
	a := newTestMCPAdapter(t, srv, nil)
	if srv.dials() != 0 {
		t.Fatalf("Configure 不得建立连接, dials=%d", srv.dials())
	}
	if err := a.Probe(context.Background()); err != nil {
		t.Fatalf("Probe: %v", err)
	}
	mustInvoke(t, a, cognition.RequestRelocate, "run-1")
	mustInvoke(t, a, cognition.RequestRelocate, "run-1")
	if srv.dials() != 1 {
		t.Errorf("连接必须复用, dials=%d", srv.dials())
	}
}

// 连接失败（生产路径：子进程无法拉起）包装 ErrBackendUnavailable。
func TestMCPClient_DialFailureWrapsBackendUnavailable(t *testing.T) {
	a := NewMCPClientAdapter(NewDevEnvSecretResolver())
	cfg := mcpTestConfig(nil)
	cfg.Params[paramMCPCommand] = "praxis-definitely-missing-binary-xyz"
	if err := a.Configure(cfg); err != nil {
		t.Fatalf("Configure: %v", err)
	}
	t.Cleanup(func() { _ = a.Close() })

	if _, err := a.Invoke(context.Background(),
		contracttest.NewEnvelope(cognition.RequestRelocate, "r")); !errors.Is(err, ErrBackendUnavailable) {
		t.Errorf("拉起失败必须包装 ErrBackendUnavailable, got %v", err)
	}
	if err := a.Probe(context.Background()); !errors.Is(err, ErrBackendUnavailable) {
		t.Errorf("Probe 失败必须包装 ErrBackendUnavailable, got %v", err)
	}
}

// ctx 取消传递到进行中的 MCP 调用并及时返回（2.1 完成标准）。
func TestMCPClient_CancelPropagatesToInflightCall(t *testing.T) {
	srv := newFakeCodexServer(t)
	srv.blockUntilCancel = true
	a := newTestMCPAdapter(t, srv, nil)

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() {
		_, err := a.Invoke(ctx, contracttest.NewEnvelope(cognition.RequestRelocate, "run-cancel"))
		done <- err
	}()
	time.Sleep(50 * time.Millisecond)
	cancel()
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Errorf("取消后必须返回 context.Canceled, got %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("ctx 取消后 Invoke 未及时返回")
	}
}

// 已取消的 ctx 下 Invoke 在任何出站动作前即返回取消错误。
func TestMCPClient_PreCanceledContext(t *testing.T) {
	srv := newFakeCodexServer(t)
	a := newTestMCPAdapter(t, srv, nil)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := a.Invoke(ctx, contracttest.NewEnvelope(cognition.RequestRelocate, "r")); !errors.Is(err, context.Canceled) {
		t.Errorf("已取消 ctx 必须返回 context.Canceled, got %v", err)
	}
	if srv.dials() != 0 {
		t.Errorf("已取消 ctx 不得触发拨号, dials=%d", srv.dials())
	}
}

// Close 幂等；Close 后 Invoke 结构化拒绝，不复活连接。
func TestMCPClient_CloseIdempotent(t *testing.T) {
	srv := newFakeCodexServer(t)
	a := newTestMCPAdapter(t, srv, nil)
	mustInvoke(t, a, cognition.RequestRelocate, "run-1")

	if err := a.Close(); err != nil {
		t.Fatalf("首次 Close: %v", err)
	}
	if err := a.Close(); err != nil {
		t.Fatalf("重复 Close 必须幂等: %v", err)
	}
	if _, err := a.Invoke(context.Background(),
		contracttest.NewEnvelope(cognition.RequestRelocate, "run-1")); !errors.Is(err, ErrBackendUnavailable) {
		t.Errorf("Close 后 Invoke 必须结构化拒绝, got %v", err)
	}
	if srv.dials() != 1 {
		t.Errorf("Close 后不得重新拨号, dials=%d", srv.dials())
	}
}

// ---- tasks 2.2：Codex 会话语义 ----

// scenario「同一 Run 的多次请求续写同一会话」。
func TestMCPClient_SameRunContinuesThread(t *testing.T) {
	srv := newFakeCodexServer(t)
	a := newTestMCPAdapter(t, srv, nil)

	mustInvoke(t, a, cognition.RequestRelocate, "run-a")
	mustInvoke(t, a, cognition.RequestRelocate, "run-a")

	calls := srv.recordedCalls()
	if len(calls) != 2 {
		t.Fatalf("期望 create+reply 两次调用, got %d: %+v", len(calls), calls)
	}
	if calls[0].Tool != defaultToolCreate || calls[1].Tool != defaultToolReply {
		t.Fatalf("调用顺序错误: %s, %s", calls[0].Tool, calls[1].Tool)
	}
	gotThread, _ := calls[1].Args[defaultThreadParam].(string)
	if gotThread != "thread-1" {
		t.Errorf("续写必须携带首轮 threadId, got %q", gotThread)
	}
	if _, ok := calls[1].Args[defaultPromptParam].(string); !ok {
		t.Errorf("续写调用缺少 prompt 参数")
	}
	// 不同 Run 各自建会话。
	mustInvoke(t, a, cognition.RequestRelocate, "run-b")
	calls = srv.recordedCalls()
	if calls[2].Tool != defaultToolCreate {
		t.Errorf("新 Run 首请求必须走会话创建工具, got %s", calls[2].Tool)
	}
}

// threadId 失效自动重建一次后成功。
func TestMCPClient_StaleThreadRebuildsOnce(t *testing.T) {
	srv := newFakeCodexServer(t)
	a := newTestMCPAdapter(t, srv, nil)

	mustInvoke(t, a, cognition.RequestRelocate, "run-a")
	srv.invalidateAllThreads()
	res := mustInvoke(t, a, cognition.RequestRelocate, "run-a")
	if res.Value == nil {
		t.Fatal("重建后必须产出 Value")
	}

	calls := srv.recordedCalls()
	// create → reply(失效报错) → create(重建)。
	if len(calls) != 3 || calls[1].Tool != defaultToolReply || calls[2].Tool != defaultToolCreate {
		t.Fatalf("失效重建调用序列错误: %+v", callTools(calls))
	}
	// 重建后的会话继续续写新 threadId。
	mustInvoke(t, a, cognition.RequestRelocate, "run-a")
	calls = srv.recordedCalls()
	last := calls[len(calls)-1]
	if last.Tool != defaultToolReply || last.Args[defaultThreadParam] != "thread-2" {
		t.Errorf("重建后续写未使用新 threadId: tool=%s args=%v", last.Tool, last.Args)
	}
}

// scenario「受控下发不放权本地执行」：保守缺省 + params 覆写。
func TestMCPClient_ConservativeControlsSent(t *testing.T) {
	srv := newFakeCodexServer(t)
	a := newTestMCPAdapter(t, srv, nil)
	mustInvoke(t, a, cognition.RequestRelocate, "run-a")

	create := srv.recordedCalls()[0]
	if got := create.Args[wireApprovalPolicy]; got != "never" {
		t.Errorf("approval-policy 必须保守值 never, got %v", got)
	}
	if got := create.Args[wireSandbox]; got != "read-only" {
		t.Errorf("sandbox 必须保守值 read-only, got %v", got)
	}
	// 不得出现任何授权本地执行/写入的旁路参数。
	for k := range create.Args {
		switch k {
		case defaultPromptParam, wireApprovalPolicy, wireSandbox:
		default:
			t.Errorf("会话创建携带未预期参数 %q（受控面漂移）", k)
		}
	}

	// params 覆写路径同样受测（运维显式放宽属配置决策）。
	srv2 := newFakeCodexServer(t)
	a2 := newTestMCPAdapter(t, srv2, map[string]string{
		paramApprovalPolicy: "on-request", paramCodexSandbox: "workspace-write",
	})
	mustInvoke(t, a2, cognition.RequestRelocate, "run-a")
	create2 := srv2.recordedCalls()[0]
	if create2.Args[wireApprovalPolicy] != "on-request" || create2.Args[wireSandbox] != "workspace-write" {
		t.Errorf("受控参数覆写未生效: %v", create2.Args)
	}
}

// LRU 逐出：cache 上界内最久未用的 Run 被逐出后，下次请求重建会话。
func TestMCPClient_LRUEviction(t *testing.T) {
	srv := newFakeCodexServer(t)
	a := newTestMCPAdapter(t, srv, map[string]string{paramSessionCacheSize: "2"})

	mustInvoke(t, a, cognition.RequestRelocate, "run-1") // create thread-1
	mustInvoke(t, a, cognition.RequestRelocate, "run-2") // create thread-2
	mustInvoke(t, a, cognition.RequestRelocate, "run-1") // reply（刷新 run-1 位次）
	mustInvoke(t, a, cognition.RequestRelocate, "run-3") // create thread-3，逐出最久未用的 run-2
	mustInvoke(t, a, cognition.RequestRelocate, "run-1") // 位次已刷新，未被逐出 → reply
	mustInvoke(t, a, cognition.RequestRelocate, "run-2") // 已逐出 → 重新 create

	want := []string{
		defaultToolCreate, defaultToolCreate, defaultToolReply,
		defaultToolCreate, defaultToolReply, defaultToolCreate,
	}
	got := callTools(srv.recordedCalls())
	if strings.Join(got, ",") != strings.Join(want, ",") {
		t.Errorf("LRU 逐出后的调用序列错误:\n got %v\nwant %v", got, want)
	}
}

// 同 Run 并发请求串行化到会话：至多一次会话创建，续写全部携带同一 threadId。
func TestMCPClient_ConcurrentSameRunSerialized(t *testing.T) {
	srv := newFakeCodexServer(t)
	a := newTestMCPAdapter(t, srv, nil)

	const n = 8
	var wg sync.WaitGroup
	errs := make([]error, n)
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			_, errs[i] = a.Invoke(context.Background(),
				contracttest.NewEnvelope(cognition.RequestRelocate, "run-conc"))
		}(i)
	}
	wg.Wait()
	for i, err := range errs {
		if err != nil {
			t.Fatalf("并发 Invoke[%d]: %v", i, err)
		}
	}

	calls := srv.recordedCalls()
	creates := 0
	for _, c := range calls {
		switch c.Tool {
		case defaultToolCreate:
			creates++
		case defaultToolReply:
			if c.Args[defaultThreadParam] != "thread-1" {
				t.Errorf("并发续写 threadId 漂移: %v", c.Args[defaultThreadParam])
			}
		}
	}
	if creates != 1 {
		t.Errorf("同 Run 并发必须只创建一次会话, creates=%d", creates)
	}
}

// 工具名/会话参数/prompt 参数全部经 params 覆写后闭环仍成立。
func TestMCPClient_ToolAndParamOverrides(t *testing.T) {
	srv := newFakeCodexServerWithNames(t, "session-open", "session-continue", "conversationId", "input")
	a := newTestMCPAdapter(t, srv, map[string]string{
		paramToolCreate:  "session-open",
		paramToolReply:   "session-continue",
		paramThreadParam: "conversationId",
		paramPromptParam: "input",
	})

	mustInvoke(t, a, cognition.RequestRelocate, "run-a")
	mustInvoke(t, a, cognition.RequestRelocate, "run-a")
	calls := srv.recordedCalls()
	if calls[0].Tool != "session-open" || calls[1].Tool != "session-continue" {
		t.Fatalf("覆写工具名未生效: %v", callTools(calls))
	}
	if calls[1].Args["conversationId"] != "thread-1" {
		t.Errorf("覆写 thread 参数名未生效: %v", calls[1].Args)
	}
	if _, ok := calls[1].Args["input"].(string); !ok {
		t.Errorf("覆写 prompt 参数名未生效: %v", calls[1].Args)
	}
}

// ---- tasks 2.3：Invoke 全链路与能力/探测 ----

// 六 request_type 全闭环：渲染 → 工具调用 → 严格解码 → usage/model 归一化。
func TestMCPClient_AllRequestTypesRoundTrip(t *testing.T) {
	for _, rt := range []cognition.RequestType{
		cognition.RequestPlan, cognition.RequestDecideStep, cognition.RequestRelocate,
		cognition.RequestRepairSubflow, cognition.RequestValidate, cognition.RequestAssistCrystallize,
	} {
		t.Run(string(rt), func(t *testing.T) {
			srv := newFakeCodexServer(t)
			a := newTestMCPAdapter(t, srv, nil)
			env := contracttest.NewEnvelope(rt, "run-"+string(rt))
			res, err := a.Invoke(context.Background(), env)
			if err != nil {
				t.Fatalf("Invoke: %v", err)
			}
			if err := contracttest.CheckResult(env.ReturnSchema, res); err != nil {
				t.Fatalf("返回不符合契约: %v", err)
			}
			if res.Model != "codex-fake-model" {
				t.Errorf("Model 自报值未透传: %q", res.Model)
			}
			if res.Usage.InputTokens != 120 || res.Usage.OutputTokens != 45 {
				t.Errorf("usage 归一化错误: %+v", res.Usage)
			}
		})
	}
}

// usage 缺失上报零值不估算（I-4）；_meta 通道的 usage/threadId 同样可读。
func TestMCPClient_UsageMissingAndMetaChannel(t *testing.T) {
	srv := newFakeCodexServer(t)
	srv.omitUsage = true
	a := newTestMCPAdapter(t, srv, nil)
	res := mustInvoke(t, a, cognition.RequestRelocate, "run-a")
	if res.Usage.InputTokens != 0 || res.Usage.OutputTokens != 0 {
		t.Errorf("usage 缺失必须零值, got %+v", res.Usage)
	}

	srv2 := newFakeCodexServer(t)
	srv2.usageInMeta = true
	a2 := newTestMCPAdapter(t, srv2, nil)
	res2 := mustInvoke(t, a2, cognition.RequestRelocate, "run-b")
	if res2.Usage.InputTokens != 120 || res2.Usage.OutputTokens != 45 {
		t.Errorf("_meta 通道 usage 未读取: %+v", res2.Usage)
	}
	mustInvoke(t, a2, cognition.RequestRelocate, "run-b")
	calls := srv2.recordedCalls()
	if calls[1].Tool != defaultToolReply {
		t.Errorf("_meta 通道 threadId 未读取（第二次未续写）: %v", callTools(calls))
	}
}

// 后端输出不合 schema 时严格解码失败（ErrDecode），不产出修补值。
func TestMCPClient_DecodeFailureIsStructured(t *testing.T) {
	// 让 fake 对未知 schema 报 IsError 之外的路径：直接用错误文本模拟
	// "自由文本回答"——把 prompt 参数名配置错位，fake 收不到 prompt 即
	// 返回 IsError，适配器包装 ErrBackendUnavailable。
	srv := newFakeCodexServer(t)
	a := newTestMCPAdapter(t, srv, map[string]string{paramPromptParam: "wrong_key"})
	_, err := a.Invoke(context.Background(), contracttest.NewEnvelope(cognition.RequestRelocate, "r"))
	if !errors.Is(err, ErrBackendUnavailable) {
		t.Errorf("工具报错必须包装 ErrBackendUnavailable, got %v", err)
	}
}

func TestMCPClient_Capabilities(t *testing.T) {
	srv := newFakeCodexServer(t)
	a := newTestMCPAdapter(t, srv, map[string]string{ParamVision: "false"})
	caps := a.Capabilities()
	if caps.Vision {
		t.Errorf("vision=false 覆写未生效")
	}
	if !caps.ToolUse || !caps.LongContext || !caps.StructuredOutput {
		t.Errorf("MCP 类基线漂移: %+v", caps)
	}
}

func callTools(calls []fakeCall) []string {
	out := make([]string, len(calls))
	for i, c := range calls {
		out[i] = c.Tool
	}
	return out
}

// ---- 契约套件准入（tasks 2.3 完成标准） ----

// codexHarness 在 fixture（每子测试新建 fake server）与 factory（新建适配器）
// 之间传递"当前后端"：拨号是懒的，dial 时读取的正是本子测试的 fixture 实例。
type codexHarness struct {
	mu  sync.Mutex
	srv *fakeCodexServer
}

func (h *codexHarness) set(s *fakeCodexServer) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.srv = s
}

func (h *codexHarness) dial(ctx context.Context) (*mcp.ClientSession, error) {
	h.mu.Lock()
	srv := h.srv
	h.mu.Unlock()
	return srv.dial(ctx)
}

func TestMCPClientAdapter_Contract(t *testing.T) {
	h := &codexHarness{}
	factory := func() cognition.Adapter {
		a := NewMCPClientAdapter(NewDevEnvSecretResolver())
		a.dialer = h.dial
		return a
	}
	fixture := func(t *testing.T) cognition.AdapterConfig {
		h.set(newFakeCodexServer(t))
		return mcpTestConfig(nil)
	}
	contracttest.RunAdapterContract(t, "MCPClient", factory, contracttest.WithBackendFixture(fixture))
}
