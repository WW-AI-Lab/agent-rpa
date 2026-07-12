// Package contracttest 提供以 cognition.Adapter 契约为唯一真理源的实现无关
// 契约测试套件（任务 4.1），组织方式对齐 api/proto/contracttest 的既定模式：
// 套件只对 factory 返回的接口值编程，绝不 import 任何厂商 SDK。
//
// 该套件是 M5 各厂商适配器的准入门槛（spec agent-adapter-contract
// 「适配器契约测试保证可替换性」）：任何实现——FakeAdapter、内置
// Human Escalation、未来的 Cursor/Codex/openclaw 适配器——都必须原样通过。
//
// 核心断言拆成可独立调用的 Check* 函数并导出：套件内部经它们判违规，
// 反例测试也经它们证明"违规适配器会被判失败"——否则套件恒绿时无法
// 区分"实现合规"与"套件失效"。
package contracttest

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/WW-AI-Lab/Agent-RPA/internal/cognition"
)

// cancelReturnBudget 是取消响应的时限：契约适配器面向本地 fake 或已建立的
// 连接，取消后超过该时长仍未返回即判"未及时响应"而非慢。
const cancelReturnBudget = 2 * time.Second

// EnvelopeRecorder 是可自省适配器的可选扩展面：能报告最近收到的信封。
// 套件对实现它的适配器（如 FakeAdapter）额外校验信封字段不丢失（含
// constraints.budget_tokens 透传）；黑盒适配器无法自省，该断言自动跳过，
// 套件退回"Result 非 nil 且 NeedsHuman 与 Value 二者其一"的最低判据。
type EnvelopeRecorder interface {
	LastEnvelope() *cognition.Envelope
}

// allRequestTypes 覆盖全部六种请求型操作：契约测试必须证明七操作签名
// 无缺口（第七操作 Capabilities 单独覆盖）。
var allRequestTypes = []cognition.RequestType{
	cognition.RequestPlan,
	cognition.RequestDecideStep,
	cognition.RequestRelocate,
	cognition.RequestRepairSubflow,
	cognition.RequestValidate,
	cognition.RequestAssistCrystallize,
}

// ValidAdapterConfig 返回一份合法的适配器装配配置：机密参数用 %vault:...%
// 占位（I-5），契约测试自身不得成为明文机密的示范。
func ValidAdapterConfig(name string) cognition.AdapterConfig {
	return cognition.AdapterConfig{
		Name: name,
		Type: cognition.AdapterMCPClient,
		Params: map[string]string{
			"endpoint": "uds:///tmp/contract-test.sock",
			"api_key":  "%vault:contract-test/api-key%",
		},
	}
}

// NewEnvelope 构造指定请求类型的完整信封：payload 与 RequestType 一致、
// return_schema 取唯一合法值、约束带非零 budget_tokens——非零才能区分
// "透传了预算"与"实现恰好返回零值"。
func NewEnvelope(rt cognition.RequestType, runID string) *cognition.Envelope {
	env := &cognition.Envelope{
		RequestType: rt,
		RunID:       runID,
		SkillRef:    "skill://contract-test/demo@1.0.0",
		Step:        &cognition.StepRef{Idx: 3, Intent: "click submit"},
		MultimodalCtx: &cognition.MultimodalContext{
			AXTree:     "root > button:Submit",
			Candidates: []cognition.Candidate{{Ref: 7, Role: "button", Name: "Submit"}},
		},
		Constraints:  cognition.Constraints{BudgetTokens: 12345},
		ReturnSchema: rt.ExpectedSchema(),
	}
	switch rt {
	case cognition.RequestPlan:
		env.Plan = &cognition.PlanInput{Goal: "buy a book"}
	case cognition.RequestDecideStep:
		env.DecideStep = &cognition.DecideStepInput{Subtask: "fill checkout form"}
	case cognition.RequestRelocate:
		env.Relocate = &cognition.RelocateInput{
			StepIntent:     "click submit",
			FailedLocators: []cognition.Locator{{Strategy: "css", Value: "#old-submit", Confidence: 0.4}},
		}
	case cognition.RequestRepairSubflow:
		env.RepairSubflow = &cognition.RepairSubflowInput{SubflowRef: "sf-1", Error: "element not found"}
	case cognition.RequestValidate:
		env.Validate = &cognition.ValidateInput{GoalOrStep: "order placed"}
	case cognition.RequestAssistCrystallize:
		env.AssistCrystallize = &cognition.AssistCrystallizeInput{RawTraceArtifact: "artifact://run-x/trace.json"}
	}
	return env
}

// Option 是 RunAdapterContract 的可选注入点（agent-driver-adapters 任务 1.5）。
// 缺省（不传任何 Option）行为与扩展前逐字节一致：既有 fake/human 调用点
// 不修改仍通过。
type Option func(*suiteOptions)

type suiteOptions struct {
	config  *cognition.AdapterConfig
	fixture func(t *testing.T) cognition.AdapterConfig
}

// WithAdapterConfig 注入适配器自有的合法 AdapterConfig（替代套件缺省的
// ValidAdapterConfig）：厂商适配器对配置形状有自身约束（endpoint、dialect、
// sandbox 等），缺省配置未必可 Configure。
func WithAdapterConfig(cfg cognition.AdapterConfig) Option {
	return func(o *suiteOptions) { o.config = &cfg }
}

// WithBackendFixture 注入后端 fixture 生命周期：每个子测试开始时调用 setup
// 搭建本地 fake 后端（进程内 MCP server、httptest 端点、fake gateway 等，
// 清理经 t.Cleanup 注册），并返回指向该后端的 AdapterConfig。
// 与 WithAdapterConfig 同时给出时以 fixture 返回值为准（端点是动态的）。
func WithBackendFixture(setup func(t *testing.T) cognition.AdapterConfig) Option {
	return func(o *suiteOptions) { o.fixture = setup }
}

// resolveConfig 决定子测试使用的装配配置：fixture > 静态注入 > 套件缺省。
func (o *suiteOptions) resolveConfig(t *testing.T) cognition.AdapterConfig {
	t.Helper()
	if o.fixture != nil {
		return o.fixture(t)
	}
	if o.config != nil {
		return *o.config
	}
	return ValidAdapterConfig("contract-test")
}

// RunAdapterContract 对 factory 提供的适配器实现运行全部契约子测试。
// 每个子测试独立创建实例：契约不承诺实例可跨用例复用，且失败隔离更清晰。
func RunAdapterContract(t *testing.T, name string, factory func() cognition.Adapter, opts ...Option) {
	so := &suiteOptions{}
	for _, opt := range opts {
		opt(so)
	}

	t.Run(name+"/ConfigureAcceptsValidConfig", func(t *testing.T) {
		a := factory()
		defer func() { _ = a.Close() }()
		if err := a.Configure(so.resolveConfig(t)); err != nil {
			t.Fatalf("Configure 必须接受合法 AdapterConfig: %v", err)
		}
	})

	t.Run(name+"/ProbeSucceeds", func(t *testing.T) {
		a := newConfigured(t, factory, so)
		ctx, cancel := context.WithTimeout(context.Background(), cancelReturnBudget)
		defer cancel()
		if err := a.Probe(ctx); err != nil {
			t.Fatalf("Probe 必须成功: %v", err)
		}
	})

	t.Run(name+"/CapabilitiesReadable", func(t *testing.T) {
		a := newConfigured(t, factory, so)
		// 能力声明本身无必真字段（human 全 false 即合法），契约只要求
		// 可读且调用不 panic——路由器依赖它做拒选/裁剪决策。
		_ = a.Capabilities()
	})

	t.Run(name+"/InvokeAllRequestTypes", func(t *testing.T) {
		for _, rt := range allRequestTypes {
			t.Run(string(rt), func(t *testing.T) {
				a := newConfigured(t, factory, so)
				env := NewEnvelope(rt, "run-contract")
				res, err := a.Invoke(context.Background(), env)
				if err != nil {
					t.Fatalf("Invoke(%s): %v", rt, err)
				}
				if err := CheckResult(env.ReturnSchema, res); err != nil {
					t.Errorf("返回不符合契约: %v", err)
				}
				if rec, ok := a.(EnvelopeRecorder); ok {
					if err := CheckEnvelopePreserved(env, rec.LastEnvelope()); err != nil {
						t.Errorf("信封字段丢失: %v", err)
					}
				}
			})
		}
	})

	t.Run(name+"/InvokeHonorsContextCancel", func(t *testing.T) {
		a := newConfigured(t, factory, so)
		ctx, cancel := context.WithCancel(context.Background())
		cancel()

		done := make(chan error, 1)
		go func() {
			_, err := a.Invoke(ctx, NewEnvelope(cognition.RequestRelocate, "run-cancel"))
			done <- err
		}()
		select {
		case err := <-done:
			if !errors.Is(err, context.Canceled) {
				t.Errorf("已取消 ctx 下 Invoke 必须返回取消错误, got %v", err)
			}
		case <-time.After(cancelReturnBudget):
			t.Fatalf("Invoke 在 ctx 取消后 %v 内未返回，取消未被及时响应", cancelReturnBudget)
		}
	})

	t.Run(name+"/CloseIsIdempotent", func(t *testing.T) {
		a := factory()
		if err := a.Configure(so.resolveConfig(t)); err != nil {
			t.Fatalf("Configure: %v", err)
		}
		if err := a.Close(); err != nil {
			t.Fatalf("首次 Close 必须成功: %v", err)
		}
		if err := a.Close(); err != nil {
			t.Fatalf("重复 Close 必须幂等成功（无泄漏、无二次释放错误）: %v", err)
		}
	})
}

// newConfigured 完成"创建 + fixture 搭建 + 合法配置 + 注册清理"的公共前置：
// 契约规定适配器先 Configure 后使用，套件所有用例遵守同一时序。
func newConfigured(t *testing.T, factory func() cognition.Adapter, so *suiteOptions) cognition.Adapter {
	t.Helper()
	cfg := so.resolveConfig(t)
	a := factory()
	if err := a.Configure(cfg); err != nil {
		t.Fatalf("Configure: %v", err)
	}
	t.Cleanup(func() { _ = a.Close() })
	return a
}

// CheckTokenUsage 判定 token 用量上报合规：字段存在（结构体保证）且非负。
// 负值意味着计量可被适配器实现冲账，直接破坏 I-4 的审计可信度。
func CheckTokenUsage(u cognition.TokenUsage) error {
	if u.InputTokens < 0 || u.OutputTokens < 0 {
		return fmt.Errorf("token 用量必须非负: input=%d output=%d", u.InputTokens, u.OutputTokens)
	}
	return nil
}

// CheckResult 判定一次 Invoke 归一化产出合规：Result 非 nil、token 非负、
// NeedsHuman 与 Value 二者其一；非 needs-human 的 Value 必须通过
// return_schema 校验（用生产同款校验器，判据不双轨）。
func CheckResult(schema cognition.ReturnSchema, res *cognition.Result) error {
	if res == nil {
		return errors.New("Result 不得为 nil")
	}
	if err := CheckTokenUsage(res.Usage); err != nil {
		return err
	}
	if res.NeedsHuman {
		return nil
	}
	if res.Value == nil {
		return errors.New("非 needs-human 的结果必须携带 Value（NeedsHuman 与 Value 至少其一）")
	}
	return cognition.NewReturnValidator().Validate(schema, res.Value)
}

// CheckEnvelopePreserved 判定适配器收到的信封未丢失/改写调用方字段。
// 对比目标是"值"而非指针：适配器允许复制信封，只是不得丢内容。
func CheckEnvelopePreserved(want, got *cognition.Envelope) error {
	if got == nil {
		return errors.New("适配器未记录收到的信封")
	}
	var problems []string
	if got.RequestType != want.RequestType {
		problems = append(problems, fmt.Sprintf("request_type: got %q want %q", got.RequestType, want.RequestType))
	}
	if got.RunID != want.RunID {
		problems = append(problems, fmt.Sprintf("run_id: got %q want %q", got.RunID, want.RunID))
	}
	if got.SkillRef != want.SkillRef {
		problems = append(problems, fmt.Sprintf("skill_ref: got %q want %q", got.SkillRef, want.SkillRef))
	}
	if got.ReturnSchema != want.ReturnSchema {
		problems = append(problems, fmt.Sprintf("return_schema: got %q want %q", got.ReturnSchema, want.ReturnSchema))
	}
	if got.Constraints.BudgetTokens != want.Constraints.BudgetTokens {
		problems = append(problems, fmt.Sprintf("constraints.budget_tokens 被丢弃或改写: got %d want %d",
			got.Constraints.BudgetTokens, want.Constraints.BudgetTokens))
	}
	if got.Constraints.AllowWriteActions != want.Constraints.AllowWriteActions {
		problems = append(problems, fmt.Sprintf("constraints.allow_write_actions: got %v want %v",
			got.Constraints.AllowWriteActions, want.Constraints.AllowWriteActions))
	}
	if want.Step != nil && (got.Step == nil || *got.Step != *want.Step) {
		problems = append(problems, fmt.Sprintf("step: got %+v want %+v", got.Step, want.Step))
	}
	if want.MultimodalCtx != nil && got.MultimodalCtx == nil {
		problems = append(problems, "multimodal_ctx 被整体丢弃")
	}
	if len(problems) > 0 {
		return fmt.Errorf("信封字段违规:\n  %s", strings.Join(problems, "\n  "))
	}
	return nil
}
