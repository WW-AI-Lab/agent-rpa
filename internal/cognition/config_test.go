package cognition

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"
)

// validRaw 返回一份合法完整配置的宽松形状（模拟 Config.Cognition 占位段）。
// 每个用例基于它做局部变异，避免样例漂移。
func validRaw() map[string]any {
	return map[string]any{
		"attached_prefer_caller": true,
		"default_healer": map[string]any{
			"adapter":                "codex-mcp",
			"model":                  "fable-5",
			"budget_tokens_per_step": 4000,
		},
		"default_explorer": map[string]any{
			"adapter":               "claude-api",
			"model":                 "fable-5",
			"budget_tokens_per_run": 200000,
		},
		"adapters": map[string]any{
			"codex-mcp": map[string]any{
				"type":    "mcp-client",
				"command": "codex",
				"args":    "mcp-server",
			},
			"claude-api": map[string]any{
				"type":     "openai-compatible",
				"base_url": "https://api.example.com/v1",
				"api_key":  "%vault:llm.claude%",
			},
			"openclaw": map[string]any{
				"type":     "cli",
				"endpoint": "http://127.0.0.1:9800",
				"sandbox":  "isolated",
			},
		},
		"fallback": "human",
	}
}

func TestConfigParseEmptyIsValidNoDriverMode(t *testing.T) {
	for _, tc := range []struct {
		name string
		raw  map[string]any
	}{
		{"nil 段（整段省略）", nil},
		{"空 map", map[string]any{}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s, err := ParseConfig(tc.raw)
			if err != nil {
				t.Fatalf("无驱动模式必须合法（I-6），却报错: %v", err)
			}
			if !s.AttachedPreferCaller {
				t.Errorf("AttachedPreferCaller 缺省应为 true")
			}
			if s.DefaultHealer.Adapter != "" || s.DefaultExplorer.Adapter != "" {
				t.Errorf("无驱动模式下默认驱动 Adapter 应为空: healer=%q explorer=%q",
					s.DefaultHealer.Adapter, s.DefaultExplorer.Adapter)
			}
			if s.DefaultHealer.Model != DefaultModel || s.DefaultExplorer.Model != DefaultModel {
				t.Errorf("model 缺省应为 %q: healer=%q explorer=%q",
					DefaultModel, s.DefaultHealer.Model, s.DefaultExplorer.Model)
			}
			if len(s.Adapters) != 0 {
				t.Errorf("Adapters 应为空，实际 %v", s.Adapters)
			}
			if s.Fallback != HumanAdapterName {
				t.Errorf("Fallback 缺省应为 %q，实际 %q", HumanAdapterName, s.Fallback)
			}
			if err := s.Validate(); err != nil {
				t.Errorf("无驱动缺省设置必须通过校验: %v", err)
			}
		})
	}
}

func TestConfigParseDefaultsAndOverrides(t *testing.T) {
	t.Run("model 缺省 fable-5", func(t *testing.T) {
		s, err := ParseConfig(map[string]any{
			"default_healer": map[string]any{"adapter": "a1"},
		})
		if err != nil {
			t.Fatalf("解析失败: %v", err)
		}
		if s.DefaultHealer.Model != DefaultModel {
			t.Errorf("未显式配置 model 时应为 %q，实际 %q", DefaultModel, s.DefaultHealer.Model)
		}
	})

	t.Run("显式 model 覆盖缺省", func(t *testing.T) {
		s, err := ParseConfig(map[string]any{
			"default_explorer": map[string]any{"adapter": "a1", "model": "other-model"},
		})
		if err != nil {
			t.Fatalf("解析失败: %v", err)
		}
		if s.DefaultExplorer.Model != "other-model" {
			t.Errorf("显式 model 应生效，实际 %q", s.DefaultExplorer.Model)
		}
	})

	t.Run("budget 两个 key 分别映射到 BudgetTokens", func(t *testing.T) {
		s, err := ParseConfig(map[string]any{
			"default_healer":   map[string]any{"budget_tokens_per_step": 4000},
			"default_explorer": map[string]any{"budget_tokens_per_run": 200000},
		})
		if err != nil {
			t.Fatalf("解析失败: %v", err)
		}
		if s.DefaultHealer.BudgetTokens != 4000 {
			t.Errorf("budget_tokens_per_step 应映射到 healer.BudgetTokens=4000，实际 %d",
				s.DefaultHealer.BudgetTokens)
		}
		if s.DefaultExplorer.BudgetTokens != 200000 {
			t.Errorf("budget_tokens_per_run 应映射到 explorer.BudgetTokens=200000，实际 %d",
				s.DefaultExplorer.BudgetTokens)
		}
	})

	t.Run("budget key 不可互换", func(t *testing.T) {
		_, err := ParseConfig(map[string]any{
			"default_healer": map[string]any{"budget_tokens_per_run": 4000},
		})
		if err == nil {
			t.Fatal("healer 段使用 explorer 的 budget key 应按未知 key 报错")
		}
	})
}

func TestConfigParseErrors(t *testing.T) {
	for _, tc := range []struct {
		name    string
		raw     map[string]any
		wantSub string // 错误信息应包含的字段路径
	}{
		{
			"顶层未知 key",
			map[string]any{"defualt_healer": map[string]any{}},
			"cognition.defualt_healer: 未知 key",
		},
		{
			"driver 段未知 key",
			map[string]any{"default_healer": map[string]any{"budget": 100}},
			"cognition.default_healer.budget: 未知 key",
		},
		{
			"budget 类型不符（字符串）",
			map[string]any{"default_healer": map[string]any{"budget_tokens_per_step": "4000"}},
			"cognition.default_healer.budget_tokens_per_step",
		},
		{
			"budget 类型不符（浮点）",
			map[string]any{"default_explorer": map[string]any{"budget_tokens_per_run": 1.5}},
			"cognition.default_explorer.budget_tokens_per_run",
		},
		{
			"attached_prefer_caller 类型不符",
			map[string]any{"attached_prefer_caller": "yes"},
			"cognition.attached_prefer_caller",
		},
		{
			"adapters 条目非映射",
			map[string]any{"adapters": map[string]any{"a1": "cli"}},
			"cognition.adapters.a1",
		},
		{
			"adapter 参数非标量",
			map[string]any{"adapters": map[string]any{
				"a1": map[string]any{"type": "cli", "args": []any{"x", "y"}},
			}},
			"cognition.adapters.a1.args",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := ParseConfig(tc.raw)
			if err == nil {
				t.Fatal("应报错，实际通过")
			}
			if !strings.Contains(err.Error(), tc.wantSub) {
				t.Errorf("错误信息应含 %q，实际: %v", tc.wantSub, err)
			}
		})
	}
}

func TestConfigParseErrorsAggregated(t *testing.T) {
	// 多处错误应一次全部报出（errors.Join 风格），不遇错即停。
	_, err := ParseConfig(map[string]any{
		"unknown_top":    true,
		"fallback":       123,
		"default_healer": map[string]any{"budget_tokens_per_step": "x"},
	})
	if err == nil {
		t.Fatal("应报错，实际通过")
	}
	for _, sub := range []string{
		"cognition.unknown_top",
		"cognition.fallback",
		"cognition.default_healer.budget_tokens_per_step",
	} {
		if !strings.Contains(err.Error(), sub) {
			t.Errorf("聚合错误应含 %q，实际: %v", sub, err)
		}
	}
}

func TestConfigValidateFullValidConfig(t *testing.T) {
	s, err := ParseConfig(validRaw())
	if err != nil {
		t.Fatalf("合法完整配置解析失败: %v", err)
	}
	if err := s.Validate(); err != nil {
		t.Fatalf("合法完整配置校验失败: %v", err)
	}
	if got := s.Adapters["codex-mcp"].Params["command"]; got != "codex" {
		t.Errorf("标量参数应收进 Params: command=%q", got)
	}
	if got := s.Adapters["openclaw"].Sandbox; got != SandboxIsolated {
		t.Errorf("sandbox 应解析进 AdapterConfig.Sandbox，实际 %q", got)
	}
	if got := s.Adapters["claude-api"].Type; got != AdapterOpenAICompatible {
		t.Errorf("type 应解析为 AdapterType，实际 %q", got)
	}
}

func TestConfigValidateRules(t *testing.T) {
	for _, tc := range []struct {
		name    string
		mutate  func(raw map[string]any)
		wantSub string
	}{
		{
			"悬空 healer 引用",
			func(raw map[string]any) {
				raw["default_healer"].(map[string]any)["adapter"] = "ghost"
			},
			"cognition.default_healer.adapter",
		},
		{
			"悬空 explorer 引用",
			func(raw map[string]any) {
				raw["default_explorer"].(map[string]any)["adapter"] = "ghost"
			},
			"cognition.default_explorer.adapter",
		},
		{
			"非法 type",
			func(raw map[string]any) {
				raw["adapters"].(map[string]any)["codex-mcp"].(map[string]any)["type"] = "grpc"
			},
			"cognition.adapters.codex-mcp.type",
		},
		{
			"cli 未隔离做默认驱动",
			func(raw map[string]any) {
				delete(raw["adapters"].(map[string]any)["openclaw"].(map[string]any), "sandbox")
				raw["default_healer"].(map[string]any)["adapter"] = "openclaw"
			},
			"不得担任 detached 默认驱动",
		},
		{
			"非法 sandbox",
			func(raw map[string]any) {
				raw["adapters"].(map[string]any)["openclaw"].(map[string]any)["sandbox"] = "chroot"
			},
			"cognition.adapters.openclaw.sandbox",
		},
		{
			"非法 fallback",
			func(raw map[string]any) { raw["fallback"] = "retry" },
			"cognition.fallback",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			raw := validRaw()
			tc.mutate(raw)
			s, err := ParseConfig(raw)
			if err != nil {
				t.Fatalf("解析不应失败（错误应在 Validate 期报出）: %v", err)
			}
			err = s.Validate()
			if err == nil {
				t.Fatal("应校验失败，实际通过")
			}
			if !strings.Contains(err.Error(), tc.wantSub) {
				t.Errorf("错误信息应含 %q，实际: %v", tc.wantSub, err)
			}
		})
	}
}

func TestConfigValidateRejectsPlaintextSecret(t *testing.T) {
	const plaintext = "sk-plaintext-1234567890"
	for _, key := range []string{"api_key", "auth_token", "client_secret", "PASSWORD", "MyToken"} {
		t.Run(key, func(t *testing.T) {
			raw := validRaw()
			raw["adapters"].(map[string]any)["claude-api"].(map[string]any)[key] = plaintext
			s, err := ParseConfig(raw)
			if err != nil {
				t.Fatalf("解析失败: %v", err)
			}
			err = s.Validate()
			if err == nil {
				t.Fatal("明文机密应被拒载，实际通过")
			}
			if strings.Contains(err.Error(), plaintext) {
				t.Errorf("错误信息不得回显机密值（防泄漏），实际: %v", err)
			}
			if !strings.Contains(err.Error(), "cognition.adapters.claude-api."+key) {
				t.Errorf("错误信息应含字段路径，实际: %v", err)
			}
		})
	}

	t.Run("vault 占位符通过", func(t *testing.T) {
		raw := validRaw()
		raw["adapters"].(map[string]any)["claude-api"].(map[string]any)["api_key"] = "%vault:llm.claude%"
		s, err := ParseConfig(raw)
		if err != nil {
			t.Fatalf("解析失败: %v", err)
		}
		if err := s.Validate(); err != nil {
			t.Errorf("%%vault:...%% 占位应通过校验: %v", err)
		}
	})

	t.Run("明文混嵌占位符仍拒载", func(t *testing.T) {
		raw := validRaw()
		raw["adapters"].(map[string]any)["claude-api"].(map[string]any)["api_key"] = "sk-real %vault:llm.claude%"
		s, err := ParseConfig(raw)
		if err != nil {
			t.Fatalf("解析失败: %v", err)
		}
		if s.Validate() == nil {
			t.Error("非整值 vault 占位应按明文拒载")
		}
	})
}

func TestConfigRedacted(t *testing.T) {
	const plaintext = "sk-should-never-appear"
	raw := validRaw()
	// 构造一个含明文机密的设置：Validate 会拒载它，但 Redacted 必须
	// 独立兜底（任何实现路径都不可能把明文机密写出）。
	raw["adapters"].(map[string]any)["claude-api"].(map[string]any)["extra_token"] = plaintext
	s, err := ParseConfig(raw)
	if err != nil {
		t.Fatalf("解析失败: %v", err)
	}

	out := s.Redacted()
	dumped, err := yaml.Marshal(out)
	if err != nil {
		t.Fatalf("序列化 Redacted 输出失败: %v", err)
	}
	text := string(dumped)

	if strings.Contains(text, plaintext) {
		t.Errorf("Redacted 输出含明文机密:\n%s", text)
	}
	if !strings.Contains(text, "%vault:llm.claude%") {
		t.Errorf("Redacted 输出应原样透传 %%vault:...%% 占位符:\n%s", text)
	}
	if !strings.Contains(text, "***") {
		t.Errorf("非 vault 形式的机密值应替换为 ***:\n%s", text)
	}
	if !strings.Contains(text, "base_url") || !strings.Contains(text, "https://api.example.com/v1") {
		t.Errorf("非机密参数应正常输出:\n%s", text)
	}
}

// TestConfigExampleFileParses 守护仓库根的 praxis.config.example 与本 schema
// 不漂移：样例改了 schema 没跟上（或反之）在 CI 就暴露。
func TestConfigExampleFileParses(t *testing.T) {
	data, err := os.ReadFile(filepath.Join("..", "..", "praxis.config.example"))
	if err != nil {
		t.Fatalf("读取 praxis.config.example 失败: %v", err)
	}
	var top map[string]any
	if err := yaml.Unmarshal(data, &top); err != nil {
		t.Fatalf("样例文件不是合法 YAML: %v", err)
	}
	raw, ok := top["cognition"].(map[string]any)
	if !ok {
		t.Fatalf("样例文件应含 cognition 段，实际 %T", top["cognition"])
	}
	s, err := ParseConfig(raw)
	if err != nil {
		t.Fatalf("样例 cognition 段解析失败: %v", err)
	}
	if err := s.Validate(); err != nil {
		t.Fatalf("样例 cognition 段校验失败: %v", err)
	}
	if s.DefaultHealer.Adapter != "codex-mcp" || s.DefaultExplorer.Adapter != "claude-api" {
		t.Errorf("样例默认驱动解析异常: healer=%q explorer=%q",
			s.DefaultHealer.Adapter, s.DefaultExplorer.Adapter)
	}
	if got := s.Adapters["claude-api"].Params["api_key"]; got != "%vault:llm.claude%" {
		t.Errorf("样例 vault 占位应原样保留，实际 %q", got)
	}
}

// TestConfigYAMLCompatibility 验证与真实 praxis.config 数据形状兼容：
// yaml.v3 解析嵌套 map 产出 map[string]any，整数字面量产出 int。
func TestConfigYAMLCompatibility(t *testing.T) {
	const doc = `
cognition:
  attached_prefer_caller: false
  default_healer:
    adapter: codex-mcp
    budget_tokens_per_step: 4000
  default_explorer:
    adapter: claude-api
    model: custom-model
    budget_tokens_per_run: 200000
  adapters:
    codex-mcp:
      type: mcp-client
      command: codex
    claude-api:
      type: openai-compatible
      base_url: https://api.example.com/v1
      api_key: "%vault:llm.claude%"
      timeout_seconds: 30
      verbose: true
  fallback: human
`
	var top map[string]any
	if err := yaml.Unmarshal([]byte(doc), &top); err != nil {
		t.Fatalf("yaml 解析失败: %v", err)
	}
	raw, ok := top["cognition"].(map[string]any)
	if !ok {
		t.Fatalf("yaml.v3 嵌套映射应为 map[string]any，实际 %T", top["cognition"])
	}

	s, err := ParseConfig(raw)
	if err != nil {
		t.Fatalf("ParseConfig 处理 yaml.v3 形状失败: %v", err)
	}
	if err := s.Validate(); err != nil {
		t.Fatalf("校验失败: %v", err)
	}

	if s.AttachedPreferCaller {
		t.Error("attached_prefer_caller: false 应生效")
	}
	if s.DefaultHealer.Model != DefaultModel {
		t.Errorf("healer model 缺省应为 %q，实际 %q", DefaultModel, s.DefaultHealer.Model)
	}
	if s.DefaultExplorer.Model != "custom-model" {
		t.Errorf("explorer model 显式值应生效，实际 %q", s.DefaultExplorer.Model)
	}
	if s.DefaultHealer.BudgetTokens != 4000 || s.DefaultExplorer.BudgetTokens != 200000 {
		t.Errorf("budget 映射错误: healer=%d explorer=%d",
			s.DefaultHealer.BudgetTokens, s.DefaultExplorer.BudgetTokens)
	}
	// yaml.v3 的 int 与 bool 标量应被转成 string 收进 Params。
	claude := s.Adapters["claude-api"]
	if claude.Params["timeout_seconds"] != "30" {
		t.Errorf("int 参数应转 string，实际 %q", claude.Params["timeout_seconds"])
	}
	if claude.Params["verbose"] != "true" {
		t.Errorf("bool 参数应转 string，实际 %q", claude.Params["verbose"])
	}
	if claude.Params["api_key"] != "%vault:llm.claude%" {
		t.Errorf("vault 占位应原样保留，实际 %q", claude.Params["api_key"])
	}
	if claude.Name != "claude-api" {
		t.Errorf("AdapterConfig.Name 应回填注册名，实际 %q", claude.Name)
	}
}

// TestConfigValidateAttachedOnlyDefaultDriver 守护 agent-driver-adapters
// task 5.2（design D4）：type: mcp-server-inbound 适配器 attached 专属，
// 可入 adapters 表但不得担任 default_healer/default_explorer。
func TestConfigValidateAttachedOnlyDefaultDriver(t *testing.T) {
	withCursor := func() map[string]any {
		raw := validRaw()
		raw["adapters"].(map[string]any)["cursor-inbound"] = map[string]any{
			"type": "mcp-server-inbound",
		}
		return raw
	}

	t.Run("正例：只入 adapters 表不任默认驱动", func(t *testing.T) {
		s, err := ParseConfig(withCursor())
		if err != nil {
			t.Fatalf("解析失败: %v", err)
		}
		if err := s.Validate(); err != nil {
			t.Errorf("mcp-server-inbound 只注册不任默认驱动应通过校验: %v", err)
		}
	})

	for _, tc := range []struct {
		name      string
		driverKey string
		wantPath  string
	}{
		{"反例：default_healer 引用", "default_healer", "cognition.default_healer.adapter"},
		{"反例：default_explorer 引用", "default_explorer", "cognition.default_explorer.adapter"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			raw := withCursor()
			raw[tc.driverKey].(map[string]any)["adapter"] = "cursor-inbound"
			s, err := ParseConfig(raw)
			if err != nil {
				t.Fatalf("解析不应失败（错误应在 Validate 期报出）: %v", err)
			}
			err = s.Validate()
			if err == nil {
				t.Fatal("attached 专属适配器担任 detached 默认驱动应校验失败，实际通过")
			}
			if !strings.Contains(err.Error(), tc.wantPath) {
				t.Errorf("错误信息应含字段路径 %q，实际: %v", tc.wantPath, err)
			}
			if !strings.Contains(err.Error(), "attached 专属") {
				t.Errorf("错误信息应说明 attached 专属语义，实际: %v", err)
			}
			if !strings.Contains(err.Error(), "不得依赖在场会话") {
				t.Errorf("错误信息应说明 detached 默认驱动不得依赖在场会话，实际: %v", err)
			}
		})
	}
}
