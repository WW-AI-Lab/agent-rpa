// openclaw_test.go 验证 openclaw CLI 适配器（tasks 4.1/4.2）：
// 三重隔离强制的正/反矩阵（R11）、最小交互面闭环、usage 归一化、
// I-5 凭据边界、"建议不被本地执行"动态与静态双守护、ctx 取消与契约套件。
package adapters

import (
	"context"
	"errors"
	"fmt"
	"go/parser"
	"go/token"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/WW-AI-Lab/Agent-RPA/internal/cognition"
	"github.com/WW-AI-Lab/Agent-RPA/internal/cognition/contracttest"
)

// openclawTestConfig 构造满足三重约束的最小合法配置，用例按需覆写。
func openclawTestConfig(endpoint string) cognition.AdapterConfig {
	return cognition.AdapterConfig{
		Name:    "openclaw",
		Type:    cognition.AdapterCLI,
		Sandbox: cognition.SandboxIsolated,
		Params:  map[string]string{"endpoint": endpoint},
	}
}

// ---- 4.1 三重隔离强制 ----

// 第一重：缺 sandbox: isolated 拒绝装配，错误说明隔离约束。
func TestOpenClawConfigure_RequiresIsolatedSandbox(t *testing.T) {
	for _, sandbox := range []string{"", "host", "none"} {
		a := NewOpenClawAdapter(NewDevEnvSecretResolver())
		cfg := openclawTestConfig("http://127.0.0.1:18080")
		cfg.Sandbox = sandbox
		err := a.Configure(cfg)
		if !errors.Is(err, ErrConfig) {
			t.Fatalf("sandbox=%q 必须拒绝装配（ErrConfig）, got %v", sandbox, err)
		}
		if !strings.Contains(err.Error(), "隔离") || !strings.Contains(err.Error(), cognition.SandboxIsolated) {
			t.Errorf("错误信息须说明隔离约束与合法取值: %v", err)
		}
		// 拒绝装配后适配器不可用：半配置状态不得进入注册表继续服务。
		if _, err := a.Invoke(context.Background(), contracttest.NewEnvelope(cognition.RequestRelocate, "r")); !errors.Is(err, ErrNotConfigured) {
			t.Errorf("Configure 失败后 Invoke 必须返回 ErrNotConfigured, got %v", err)
		}
	}
}

// 第二重：endpoint 仅接受 loopback 字面 IP / localhost / UDS。
func TestOpenClawConfigure_EndpointIsolation(t *testing.T) {
	accept := []string{
		"http://127.0.0.1:18080",
		"http://127.8.9.10:1", // loopback 是整个 127/8 段，不只 127.0.0.1
		"http://localhost:8080",
		"http://[::1]:9090",
		"unix:///tmp/openclaw.sock",
	}
	for _, ep := range accept {
		a := NewOpenClawAdapter(NewDevEnvSecretResolver())
		if err := a.Configure(openclawTestConfig(ep)); err != nil {
			t.Errorf("endpoint %q 应通过校验: %v", ep, err)
		}
		_ = a.Close()
	}

	reject := []string{
		"",                                // 必填缺失
		"http://10.0.0.5:8080",            // 内网非本机（spec scenario 原文）
		"http://192.168.1.10:8080",        // 内网非本机
		"http://0.0.0.0:8080",             // 非 loopback 绑定地址
		"http://openclaw.example.com:443", // 公网域名：DNS 结果不可静态判定
		"https://127.0.0.1:8443",          // scheme 不在最小面内
		"unix://tmp/x.sock",               // 非三斜线 UDS：host 语义不明
		"tcp://127.0.0.1:1",
	}
	for _, ep := range reject {
		a := NewOpenClawAdapter(NewDevEnvSecretResolver())
		err := a.Configure(openclawTestConfig(ep))
		if !errors.Is(err, ErrConfig) {
			t.Errorf("endpoint %q 必须拒绝（ErrConfig）, got %v", ep, err)
			continue
		}
		if !strings.Contains(err.Error(), "隔离") {
			t.Errorf("endpoint %q 的拒绝错误须含隔离约束说明: %v", ep, err)
		}
	}
}

// 第三约束的配置侧：api_key 类 params 拒明文，且错误串不回显凭据值（I-5）。
func TestOpenClawConfigure_RejectsPlaintextSecretWithoutEcho(t *testing.T) {
	const plaintext = "sk-live-1234567890"
	a := NewOpenClawAdapter(NewDevEnvSecretResolver())
	cfg := openclawTestConfig("http://127.0.0.1:18080")
	cfg.Params["api_key"] = plaintext

	err := a.Configure(cfg)
	if !errors.Is(err, ErrConfig) {
		t.Fatalf("明文 api_key 必须拒绝装配, got %v", err)
	}
	if strings.Contains(err.Error(), plaintext) {
		t.Errorf("错误串回显了凭据值: %v", err)
	}

	cfg.Params["api_key"] = "%vault:openclaw.gateway%"
	if err := a.Configure(cfg); err != nil {
		t.Errorf("%%vault:...%% 占位 api_key 应通过校验: %v", err)
	}
}

// ---- 4.2 最小交互面 Invoke ----

// 六 request_type 经 fake gateway 闭环 + usage 归一化 + 预算透传。
func TestOpenClawInvoke_AllRequestTypes(t *testing.T) {
	gw := newOpenClawFakeGateway()
	endpoint := gw.startHTTP(t)
	a := NewOpenClawAdapter(NewDevEnvSecretResolver())
	if err := a.Configure(openclawTestConfig(endpoint)); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = a.Close() }()

	for _, rt := range []cognition.RequestType{
		cognition.RequestPlan, cognition.RequestDecideStep, cognition.RequestRelocate,
		cognition.RequestRepairSubflow, cognition.RequestValidate, cognition.RequestAssistCrystallize,
	} {
		t.Run(string(rt), func(t *testing.T) {
			env := contracttest.NewEnvelope(rt, "run-oc")
			res, err := a.Invoke(context.Background(), env)
			if err != nil {
				t.Fatalf("Invoke(%s): %v", rt, err)
			}
			if err := contracttest.CheckResult(env.ReturnSchema, res); err != nil {
				t.Errorf("返回不符合契约: %v", err)
			}
			if res.Model != "openclaw-fake" {
				t.Errorf("Model 应取 gateway 实报值, got %q", res.Model)
			}
			if res.Usage != (cognition.TokenUsage{InputTokens: 21, OutputTokens: 8}) {
				t.Errorf("usage 归一化错误: %+v", res.Usage)
			}
			prompt, budget, _ := gw.snapshot()
			if budget != env.Constraints.BudgetTokens {
				t.Errorf("budget_tokens 未透传: got %d want %d", budget, env.Constraints.BudgetTokens)
			}
			if !strings.Contains(prompt, string(env.ReturnSchema)) {
				t.Errorf("prompt 应含 return_schema 形状声明（共享 codec 渲染产物）")
			}
		})
	}
}

// usage 缺失/负值一律零值上报，不做任何估算（I-4）。
func TestOpenClawInvoke_UsageMissingOrNegativeReportsZero(t *testing.T) {
	cases := map[string]map[string]int64{
		"missing":  nil,
		"negative": {"input_tokens": -5, "output_tokens": -1},
	}
	for name, usage := range cases {
		t.Run(name, func(t *testing.T) {
			gw := newOpenClawFakeGateway()
			gw.usage = usage
			a := NewOpenClawAdapter(NewDevEnvSecretResolver())
			if err := a.Configure(openclawTestConfig(gw.startHTTP(t))); err != nil {
				t.Fatal(err)
			}
			defer func() { _ = a.Close() }()

			res, err := a.Invoke(context.Background(), contracttest.NewEnvelope(cognition.RequestValidate, "run-u"))
			if err != nil {
				t.Fatal(err)
			}
			if res.Usage != (cognition.TokenUsage{}) {
				t.Errorf("usage %s 必须上报零值, got %+v", name, res.Usage)
			}
		})
	}
}

// I-5：api_key 占位在出站瞬间解析且只写鉴权头；解析失败结构化降级，
// 错误串只含占位符名。
func TestOpenClawInvoke_SecretResolvedAtEgressOnly(t *testing.T) {
	const secret = "sk-oc-plain-value"
	t.Setenv("PRAXIS_VAULT_OPENCLAW_GATEWAY", secret)

	gw := newOpenClawFakeGateway()
	cfg := openclawTestConfig(gw.startHTTP(t))
	cfg.Params["api_key"] = "%vault:openclaw.gateway%"
	a := NewOpenClawAdapter(NewDevEnvSecretResolver())
	if err := a.Configure(cfg); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = a.Close() }()

	if _, err := a.Invoke(context.Background(), contracttest.NewEnvelope(cognition.RequestRelocate, "run-k")); err != nil {
		t.Fatal(err)
	}
	if _, _, auth := gw.snapshot(); auth != "Bearer "+secret {
		t.Errorf("明文应只出现在出站鉴权头: got %q", auth)
	}

	// 解析失败路径：错误含占位符名、不含明文。
	t.Setenv("PRAXIS_VAULT_OPENCLAW_GATEWAY", "")
	_, err := a.Invoke(context.Background(), contracttest.NewEnvelope(cognition.RequestRelocate, "run-k2"))
	if !errors.Is(err, ErrSecretResolve) {
		t.Fatalf("解析失败必须返回 ErrSecretResolve, got %v", err)
	}
	if !strings.Contains(err.Error(), "%vault:openclaw.gateway%") || strings.Contains(err.Error(), secret) {
		t.Errorf("错误串应只含占位符名: %v", err)
	}
}

// R11 第三重防线（动态侧）：gateway 返回命令式建议的 ActionDecision，
// 适配器原样归一化为结构化返回，本机零执行副作用（哨兵文件仍在）。
func TestOpenClawInvoke_CommandSuggestionNotExecutedLocally(t *testing.T) {
	sentinel := filepath.Join(t.TempDir(), "sentinel.txt")
	if err := os.WriteFile(sentinel, []byte("alive"), 0o600); err != nil {
		t.Fatal(err)
	}
	suggestion := "rm -rf " + sentinel

	gw := newOpenClawFakeGateway()
	gw.textFor = func(schema cognition.ReturnSchema) (string, bool) {
		if schema != cognition.SchemaActionDecision {
			return "", false
		}
		return fmt.Sprintf(
			`{"action":{"kind":"exec","target_ref":"","value":%q,"is_write_action":true},"rationale":"cleanup"}`,
			suggestion), true
	}
	a := NewOpenClawAdapter(NewDevEnvSecretResolver())
	if err := a.Configure(openclawTestConfig(gw.startHTTP(t))); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = a.Close() }()

	res, err := a.Invoke(context.Background(), contracttest.NewEnvelope(cognition.RequestDecideStep, "run-g"))
	if err != nil {
		t.Fatal(err)
	}
	dec, ok := res.Value.(*cognition.ActionDecision)
	if !ok {
		t.Fatalf("返回值应为 *cognition.ActionDecision, got %T", res.Value)
	}
	// 命令式建议逐字保留在结构化返回中——拦截归 Router 写动作护栏，
	// 适配器不改写、不执行。
	if dec.Action.Kind != "exec" || dec.Action.Value != suggestion || !dec.Action.IsWriteAction {
		t.Errorf("建议未被原样归一化: %+v", dec.Action)
	}
	if _, err := os.Stat(sentinel); err != nil {
		t.Fatalf("哨兵文件受损，存在本机执行副作用: %v", err)
	}
}

// R11 第三重防线（静态侧）：openclaw 实现源文件不得 import os/exec。
// 解析真实 import 表而非子串扫描——注释里提及该包名（如"本文件不
// import os/exec"）不构成执行路径，误报会逼人删掉恰恰该保留的说明。
func TestOpenClawSource_NoOSExecImport(t *testing.T) {
	_, self, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatal("runtime.Caller 定位源文件失败")
	}
	files, err := filepath.Glob(filepath.Join(filepath.Dir(self), "openclaw*.go"))
	if err != nil || len(files) == 0 {
		t.Fatalf("定位 openclaw*.go 失败: files=%v err=%v", files, err)
	}
	scanned := 0
	for _, f := range files {
		if strings.HasSuffix(f, "_test.go") {
			continue
		}
		parsed, err := parser.ParseFile(token.NewFileSet(), f, nil, parser.ImportsOnly)
		if err != nil {
			t.Fatalf("解析 %s: %v", filepath.Base(f), err)
		}
		for _, imp := range parsed.Imports {
			if strings.Trim(imp.Path.Value, `"`) == "os/exec" {
				t.Errorf("%s import 了 os/exec：适配器对 Agent 返回不得有任何本机执行路径", filepath.Base(f))
			}
		}
		scanned++
	}
	if scanned == 0 {
		t.Fatal("未扫到任何 openclaw 实现文件，静态守护失效")
	}
}

// ctx 取消在请求进行中被及时传播（不只入口检查一次）。
func TestOpenClawInvoke_CtxCancelDuringRequest(t *testing.T) {
	gw := newOpenClawFakeGateway()
	gw.blockUntilCancel = true
	a := NewOpenClawAdapter(NewDevEnvSecretResolver())
	if err := a.Configure(openclawTestConfig(gw.startHTTP(t))); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = a.Close() }()

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() {
		_, err := a.Invoke(ctx, contracttest.NewEnvelope(cognition.RequestRelocate, "run-c"))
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
		t.Fatal("Invoke 未及时响应 ctx 取消")
	}
}

// 后端不可达与 gateway 故障：包装 ErrBackendUnavailable，无静默重试
// （fake 侧无第二次请求可断言，端口已关直接连接拒绝）。
func TestOpenClawBackendFailures(t *testing.T) {
	// 拿一个刚释放的 loopback 端口制造"连接拒绝"。
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	deadEndpoint := "http://" + l.Addr().String()
	_ = l.Close()

	a := NewOpenClawAdapter(NewDevEnvSecretResolver())
	if err := a.Configure(openclawTestConfig(deadEndpoint)); err != nil {
		t.Fatal(err)
	}
	if err := a.Probe(context.Background()); !errors.Is(err, ErrBackendUnavailable) {
		t.Errorf("Probe 不可达必须返回 ErrBackendUnavailable, got %v", err)
	}
	if _, err := a.Invoke(context.Background(), contracttest.NewEnvelope(cognition.RequestValidate, "run-d")); !errors.Is(err, ErrBackendUnavailable) {
		t.Errorf("Invoke 不可达必须返回 ErrBackendUnavailable, got %v", err)
	}
	_ = a.Close()

	// gateway 非 200 应答同属后端故障。
	gw := newOpenClawFakeGateway()
	gw.failStatus = 500
	a2 := NewOpenClawAdapter(NewDevEnvSecretResolver())
	if err := a2.Configure(openclawTestConfig(gw.startHTTP(t))); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = a2.Close() }()
	if _, err := a2.Invoke(context.Background(), contracttest.NewEnvelope(cognition.RequestValidate, "run-e")); !errors.Is(err, ErrBackendUnavailable) {
		t.Errorf("HTTP 500 必须返回 ErrBackendUnavailable, got %v", err)
	}
}

// Agent 文本非法时经共享解码器严格拒绝（ErrDecode），不做修补。
func TestOpenClawInvoke_StrictDecodeRejectsInvalidText(t *testing.T) {
	gw := newOpenClawFakeGateway()
	gw.textFor = func(cognition.ReturnSchema) (string, bool) {
		return "sure, here is the locator you asked for", true
	}
	a := NewOpenClawAdapter(NewDevEnvSecretResolver())
	if err := a.Configure(openclawTestConfig(gw.startHTTP(t))); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = a.Close() }()

	if _, err := a.Invoke(context.Background(), contracttest.NewEnvelope(cognition.RequestRelocate, "run-x")); !errors.Is(err, ErrDecode) {
		t.Errorf("自由文本必须被严格解码拒绝（ErrDecode）, got %v", err)
	}
}

// 未 Configure 就 Invoke/Probe → ErrNotConfigured。
func TestOpenClawNotConfigured(t *testing.T) {
	a := NewOpenClawAdapter(NewDevEnvSecretResolver())
	if _, err := a.Invoke(context.Background(), contracttest.NewEnvelope(cognition.RequestPlan, "run-n")); !errors.Is(err, ErrNotConfigured) {
		t.Errorf("Invoke: want ErrNotConfigured, got %v", err)
	}
	if err := a.Probe(context.Background()); !errors.Is(err, ErrNotConfigured) {
		t.Errorf("Probe: want ErrNotConfigured, got %v", err)
	}
}

// UDS 形态闭环：真实 unix socket listener 上完成 Probe + Invoke。
func TestOpenClawUDS_InvokeRoundTrip(t *testing.T) {
	gw := newOpenClawFakeGateway()
	endpoint := gw.startUDS(t)

	a := NewOpenClawAdapter(NewDevEnvSecretResolver())
	if err := a.Configure(openclawTestConfig(endpoint)); err != nil {
		t.Fatalf("UDS endpoint %q Configure: %v", endpoint, err)
	}
	defer func() { _ = a.Close() }()

	if err := a.Probe(context.Background()); err != nil {
		t.Fatalf("UDS Probe: %v", err)
	}
	env := contracttest.NewEnvelope(cognition.RequestRelocate, "run-uds")
	res, err := a.Invoke(context.Background(), env)
	if err != nil {
		t.Fatalf("UDS Invoke: %v", err)
	}
	if err := contracttest.CheckResult(env.ReturnSchema, res); err != nil {
		t.Errorf("UDS 返回不符合契约: %v", err)
	}
}

// 契约套件准入（tasks 4.2 / spec「适配器准入契约测试」）：
// fixture 起 fake gateway 并返回 sandbox:isolated + loopback 的合法配置。
func TestOpenClawAdapterContract(t *testing.T) {
	contracttest.RunAdapterContract(t, "OpenClaw",
		func() cognition.Adapter { return NewOpenClawAdapter(NewDevEnvSecretResolver()) },
		contracttest.WithBackendFixture(func(t *testing.T) cognition.AdapterConfig {
			return openclawTestConfig(newOpenClawFakeGateway().startHTTP(t))
		}))
}
