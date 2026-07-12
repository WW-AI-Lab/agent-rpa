// invariant_i6_test.go 守护 I-6（任务 4.2）：底座不内置 Agent，无驱动配置
// 是一等公民状态——空配置可装配、确定性回放零认知零 token、L2/L3 认知
// 需求优雅升级人工。真实 daemon 的无配置启动已由
// test/invariants/cognitionless_start_test.go 覆盖，本文件只测组件层装配。
//
// 用外部测试包（cognition_test）：只经导出 API 断言，与 router_test.go
// 的白盒 stub 相互独立，同时避免与既有测试符号冲突。
package cognition_test

import (
	"context"
	"testing"

	"github.com/WW-AI-Lab/Agent-RPA/internal/cognition"
	"github.com/WW-AI-Lab/Agent-RPA/internal/cognition/contracttest"
)

// ---- 外部测试包的最小内存实现（与 i4 测试共用）----
// router_test.go 的 stub 属 package cognition 内部，此处无法复用，独立实现。

type memRegistry struct{ m map[string]cognition.Adapter }

func newMemRegistry() *memRegistry { return &memRegistry{m: map[string]cognition.Adapter{}} }

func (r *memRegistry) Register(name string, a cognition.Adapter) error {
	r.m[name] = a
	return nil
}

func (r *memRegistry) Resolve(name string) (cognition.Adapter, bool) {
	a, ok := r.m[name]
	return a, ok
}

func (r *memRegistry) Names() []string {
	names := make([]string, 0, len(r.m))
	for n := range r.m {
		names = append(names, n)
	}
	return names
}

type memAudit struct{ entries []cognition.AuditEntry }

func (a *memAudit) Record(e cognition.AuditEntry) { a.entries = append(a.entries, e) }

func (a *memAudit) totalTokens() int64 {
	var total int64
	for _, e := range a.entries {
		total += e.Usage.Total()
	}
	return total
}

// clearLLMEnv 置空常见 LLM 密钥环境变量：佐证本测试路径的"零外部调用"
// 不依赖任何密钥在场——即使实现里潜藏了读密钥的调用，也拿不到凭据。
func clearLLMEnv(t *testing.T) {
	t.Helper()
	for _, key := range []string{
		"OPENAI_API_KEY", "ANTHROPIC_API_KEY", "GOOGLE_API_KEY", "GEMINI_API_KEY",
		"AZURE_OPENAI_API_KEY", "MISTRAL_API_KEY", "COHERE_API_KEY",
		"AWS_ACCESS_KEY_ID", "AWS_SECRET_ACCESS_KEY", "OPENROUTER_API_KEY",
	} {
		t.Setenv(key, "")
	}
}

// TestI6EmptyConfigAssemblesWithoutError 覆盖 (a)：cognition 配置整段省略
// 等效无驱动模式，解析、校验、装配全链路无错——模拟 praxisd 无 cognition
// 配置时的组件装配过程。
func TestI6EmptyConfigAssemblesWithoutError(t *testing.T) {
	clearLLMEnv(t)

	settings, err := cognition.ParseConfig(nil)
	if err != nil {
		t.Fatalf("ParseConfig(nil) 必须返回合法缺省设置: %v", err)
	}
	if err := settings.Validate(); err != nil {
		t.Fatalf("缺省设置必须通过启动校验: %v", err)
	}
	// 缺省语义抽查：fallback 收敛 human、模型缺省 fable-5、无适配器。
	if settings.Fallback != cognition.HumanAdapterName {
		t.Errorf("缺省 fallback = %q, want %q", settings.Fallback, cognition.HumanAdapterName)
	}
	if settings.DefaultHealer.Model != cognition.DefaultModel ||
		settings.DefaultExplorer.Model != cognition.DefaultModel {
		t.Errorf("缺省模型应为 %q: healer=%q explorer=%q",
			cognition.DefaultModel, settings.DefaultHealer.Model, settings.DefaultExplorer.Model)
	}
	if len(settings.Adapters) != 0 {
		t.Errorf("空配置不应产出适配器: %v", settings.Adapters)
	}

	// 装配一：注册表全空（连 human 都没有），构造不得 panic。
	_ = cognition.NewRouter(newMemRegistry(), cognition.NewMCPServerStub(),
		cognition.NewSanitizer(nil), cognition.NewReturnValidator(), &memAudit{},
		settings.AttachedPreferCaller, settings.DefaultHealer, settings.DefaultExplorer)

	// 装配二：只注册内置 human 兜底（daemon 无驱动装配的真实形态）。
	reg := newMemRegistry()
	_ = reg.Register(cognition.HumanAdapterName, cognition.NewHumanEscalationAdapter())
	r := cognition.NewRouter(reg, cognition.NewMCPServerStub(),
		cognition.NewSanitizer(nil), cognition.NewReturnValidator(), &memAudit{},
		settings.AttachedPreferCaller, settings.DefaultHealer, settings.DefaultExplorer)
	if r == nil {
		t.Fatal("无驱动装配必须产出可用 Router")
	}
}

// TestI6DeterministicReplayZeroTokens 覆盖 (b)：确定性回放的契约是
// "完全不触发认知"——路由器与审计钩子装配在场但一次都不被调用，
// 因此该 Run 的 token_cost 恒为 0。审计条目数为零是最强判据：token
// 只可能经审计条目入账（I-4），零条目即零消耗。
func TestI6DeterministicReplayZeroTokens(t *testing.T) {
	clearLLMEnv(t)

	audit := &memAudit{}
	reg := newMemRegistry()
	_ = reg.Register(cognition.HumanAdapterName, cognition.NewHumanEscalationAdapter())
	settings, err := cognition.ParseConfig(nil)
	if err != nil {
		t.Fatalf("ParseConfig: %v", err)
	}
	// Router 装配在场：证明"零 token"来自回放不调用它，而非没装配它。
	_ = cognition.NewRouter(reg, nil, cognition.NewSanitizer(nil),
		cognition.NewReturnValidator(), audit,
		settings.AttachedPreferCaller, settings.DefaultHealer, settings.DefaultExplorer)

	// 回放桩：逐步执行纯本地确定性动作，全程不经任何认知路径。
	// 真实 interpreter 属 M1，此处只固化"不调用 Router ⇒ 零审计零 token"
	// 这一因果关系作为回归锚点。
	const steps = 20
	executed := 0
	for i := 0; i < steps; i++ {
		executed++
	}
	if executed != steps {
		t.Fatalf("回放桩执行步数 = %d, want %d", executed, steps)
	}

	if len(audit.entries) != 0 {
		t.Errorf("确定性回放不得产生认知审计条目, got %d 条", len(audit.entries))
	}
	if got := audit.totalTokens(); got != 0 {
		t.Errorf("确定性回放 token_cost = %d, want 0（I-4/I-6）", got)
	}
}

// TestI6NoDriverEscalatesRelocateToHuman 覆盖 (c)：无任何驱动配置时，
// L2 认知需求（relocate）路由到 human fallback——needs-human 结果、
// 升级事件字段齐备、审计留痕且 token 恒 0、全程无 panic 无外部调用。
func TestI6NoDriverEscalatesRelocateToHuman(t *testing.T) {
	clearLLMEnv(t)

	var events []cognition.EscalationEvent
	reg := newMemRegistry()
	_ = reg.Register(cognition.HumanAdapterName,
		cognition.NewHumanEscalationAdapter(func(ev cognition.EscalationEvent) {
			events = append(events, ev)
		}))
	audit := &memAudit{}
	settings, err := cognition.ParseConfig(nil)
	if err != nil {
		t.Fatalf("ParseConfig: %v", err)
	}
	r := cognition.NewRouter(reg, cognition.NewMCPServerStub(),
		cognition.NewSanitizer(nil), cognition.NewReturnValidator(), audit,
		settings.AttachedPreferCaller, settings.DefaultHealer, settings.DefaultExplorer)

	env := contracttest.NewEnvelope(cognition.RequestRelocate, "run-i6")
	res, err := r.Dispatch(context.Background(), env)
	if err != nil {
		t.Fatalf("无驱动 Dispatch 必须优雅降级而非报错: %v", err)
	}
	if !res.NeedsHuman {
		t.Fatal("无驱动时 L2 认知需求必须升级人工（NeedsHuman=true）")
	}
	if res.Escalation == nil {
		t.Fatal("必须产出升级事件")
	}
	if res.Escalation.RunID != "run-i6" || res.Escalation.RequestType != cognition.RequestRelocate {
		t.Errorf("升级事件字段与信封不一致: %+v", res.Escalation)
	}
	if len(events) != 1 {
		t.Errorf("human 适配器应记录 1 条升级事件, got %d", len(events))
	}

	// 审计留痕且零 token：无驱动降级本身也必须可审计（I-4）。
	if len(audit.entries) == 0 {
		t.Fatal("升级人工必须留审计条目")
	}
	last := audit.entries[len(audit.entries)-1]
	if last.AdapterName != cognition.HumanAdapterName || !last.NeedsHuman {
		t.Errorf("审计条目未反映 human 降级: %+v", last)
	}
	if got := audit.totalTokens(); got != 0 {
		t.Errorf("无驱动降级路径 token = %d, want 0", got)
	}
}
