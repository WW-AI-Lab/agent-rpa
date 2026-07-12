// registry_test.go 验证注册表/工厂/dev SecretResolver/能力覆写（tasks 1.1/1.4）。
package adapters

import (
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"

	"github.com/WW-AI-Lab/Agent-RPA/internal/cognition"
	"github.com/WW-AI-Lab/Agent-RPA/internal/cognition/contracttest"
)

func TestRegistry_RegisterResolveNames(t *testing.T) {
	r := NewRegistry()
	a := contracttest.NewFakeAdapter()
	if err := r.Register("codex-mcp", a); err != nil {
		t.Fatalf("Register: %v", err)
	}
	if err := r.Register(cognition.HumanAdapterName, cognition.NewHumanEscalationAdapter()); err != nil {
		t.Fatalf("Register human: %v", err)
	}

	got, ok := r.Resolve("codex-mcp")
	if !ok || got != cognition.Adapter(a) {
		t.Errorf("Resolve 未返回注册实例")
	}
	if _, ok := r.Resolve("missing"); ok {
		t.Errorf("未注册名不得解析成功")
	}
	names := r.Names()
	if len(names) != 2 || names[0] != "codex-mcp" || names[1] != cognition.HumanAdapterName {
		t.Errorf("Names 应返回排序快照, got %v", names)
	}
}

func TestRegistry_RejectsDuplicateAndInvalid(t *testing.T) {
	r := NewRegistry()
	if err := r.Register("dup", contracttest.NewFakeAdapter()); err != nil {
		t.Fatal(err)
	}
	if err := r.Register("dup", contracttest.NewFakeAdapter()); !errors.Is(err, ErrConfig) {
		t.Errorf("重名必须拒注（ErrConfig）, got %v", err)
	}
	if err := r.Register("", contracttest.NewFakeAdapter()); !errors.Is(err, ErrConfig) {
		t.Errorf("空名必须拒注, got %v", err)
	}
	if err := r.Register("nil-adapter", nil); !errors.Is(err, ErrConfig) {
		t.Errorf("nil 适配器必须拒注, got %v", err)
	}
}

func TestRegistry_ConcurrentSafety(t *testing.T) {
	r := NewRegistry()
	var wg sync.WaitGroup
	for i := 0; i < 32; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			_ = r.Register(fmt.Sprintf("a-%d", i), contracttest.NewFakeAdapter())
			r.Resolve("a-0")
			r.Names()
		}(i)
	}
	wg.Wait()
	if got := len(r.Names()); got != 32 {
		t.Errorf("并发注册后应有 32 项, got %d", got)
	}
}

// 工厂：四类型各返回可 Configure 的实例；未知 type 结构化报错。
func TestFactory_AllFrozenTypes(t *testing.T) {
	deps := Deps{Secrets: NewDevEnvSecretResolver()}
	for _, at := range cognition.AdapterTypes {
		t.Run(string(at), func(t *testing.T) {
			a, err := New(at, deps)
			if err != nil {
				t.Fatalf("New(%s): %v", at, err)
			}
			cfg := cognition.AdapterConfig{Name: "f-" + string(at), Type: at,
				Params: map[string]string{}}
			switch at {
			case cognition.AdapterCLI:
				// openclaw 沙箱强制：工厂测试给出满足隔离约束的最小配置。
				cfg.Sandbox = cognition.SandboxIsolated
				cfg.Params["endpoint"] = "http://127.0.0.1:18080"
			case cognition.AdapterOpenAICompatible:
				cfg.Params["base_url"] = "http://127.0.0.1:18081"
				cfg.Params["model"] = "test-model"
			case cognition.AdapterMCPClient:
				// 连接懒建立：Configure 只记录 command，不拉起子进程。
				cfg.Params["command"] = "true"
			}
			if err := a.Configure(cfg); err != nil {
				t.Errorf("工厂产物必须可 Configure: %v", err)
			}
			_ = a.Close()
		})
	}
	if _, err := New("unknown-type", deps); !errors.Is(err, ErrUnknownAdapterType) {
		t.Errorf("未知 type 必须返回 ErrUnknownAdapterType, got %v", err)
	}
}

// dev SecretResolver：占位 → 环境变量映射；错误串只含占位符名（I-5）。
func TestEnvSecretResolver(t *testing.T) {
	t.Setenv("PRAXIS_VAULT_LLM_CLAUDE", "sk-test-secret-value")
	r := NewDevEnvSecretResolver()

	got, err := r.Resolve("%vault:llm.claude%")
	if err != nil {
		t.Fatalf("Resolve: %v", err)
	}
	if got != "sk-test-secret-value" {
		t.Errorf("解析值不匹配: %q", got)
	}

	// 未映射：结构化失败且错误串不含任何明文。
	_, err = r.Resolve("%vault:llm.missing%")
	if !errors.Is(err, ErrSecretResolve) {
		t.Fatalf("未映射占位必须返回 ErrSecretResolve, got %v", err)
	}
	if strings.Contains(err.Error(), "sk-test-secret-value") {
		t.Errorf("错误串泄漏明文: %v", err)
	}

	// 非完整占位形态一律拒绝（含明文混嵌占位）。
	for _, bad := range []string{"plain-secret", "%vault:%", "sk-x %vault:a%", "%vault:a% suffix"} {
		if _, err := r.Resolve(bad); !errors.Is(err, ErrSecretResolve) {
			t.Errorf("非法占位 %q 必须拒绝, got %v", bad, err)
		}
	}
}

func TestEnvNameForKey(t *testing.T) {
	cases := map[string]string{
		"llm.claude":  "PRAXIS_VAULT_LLM_CLAUDE",
		"llm/gpt-4o":  "PRAXIS_VAULT_LLM_GPT_4O",
		"UPPER.case1": "PRAXIS_VAULT_UPPER_CASE1",
	}
	for key, want := range cases {
		if got := envNameForKey(key); got != want {
			t.Errorf("envNameForKey(%q) = %q, want %q", key, got, want)
		}
	}
}

// 能力覆写约定（design D10）：基线 + params 覆写、structured_output 恒 true。
func TestCapsOverrides(t *testing.T) {
	base := CapsForType(cognition.AdapterOpenAICompatible)
	if base.Vision || !base.StructuredOutput {
		t.Fatalf("HTTP 类基线应 vision=false structured_output=true, got %+v", base)
	}
	mcpBase := CapsForType(cognition.AdapterMCPClient)
	if !mcpBase.Vision || !mcpBase.ToolUse || !mcpBase.LongContext {
		t.Fatalf("MCP 类基线应全能力, got %+v", mcpBase)
	}

	caps, err := ApplyCapsOverrides(base, map[string]string{
		ParamVision: "true", ParamToolUse: "true",
	})
	if err != nil {
		t.Fatal(err)
	}
	if !caps.Vision || !caps.ToolUse || caps.LongContext {
		t.Errorf("覆写结果错误: %+v", caps)
	}

	caps2, err := ApplyCapsOverrides(mcpBase, map[string]string{ParamVision: "false"})
	if err != nil {
		t.Fatal(err)
	}
	if caps2.Vision {
		t.Errorf("vision=false 覆写未生效")
	}
	if !caps2.StructuredOutput {
		t.Errorf("structured_output 必须恒 true")
	}

	if _, err := ApplyCapsOverrides(base, map[string]string{ParamVision: "not-bool"}); !errors.Is(err, ErrConfig) {
		t.Errorf("非法布尔字面量必须报 ErrConfig, got %v", err)
	}
}
