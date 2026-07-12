// fake.go 提供 FakeAdapter：纯标准库、零网络、零 LLM 的 Adapter 合规参考实现。
// 行为经导出字段配置（token 用量、延迟、错误、返回值覆写），并记录收到的
// 信封供套件自省断言——这是"信封字段不丢失"条款对可自省适配器的判据来源。
package contracttest

import (
	"context"
	"sync"
	"time"

	"github.com/WW-AI-Lab/Agent-RPA/internal/cognition"
)

// FakeAdapter 实现完整 cognition.Adapter 接口。零值可用；NewFakeAdapter
// 预填全能力与非零 token 用量，避免用例被 structured_output 拒选或
// "用量恒为零"掩盖计量断言。
type FakeAdapter struct {
	// Caps 是能力声明；缺省（NewFakeAdapter）全 true。
	Caps cognition.AgentCaps
	// Usage 是每次 Invoke 上报的 token 用量（I-4 计量的数据源）。
	Usage cognition.TokenUsage
	// Model 是 Result.Model 自报值；留空时由路由器按 DriverRef 补全。
	Model string
	// Delay 为 Invoke 注入延迟：用于验证进行中的 ctx 取消能被及时响应，
	// 而非只在入口检查一次。
	Delay time.Duration
	// Err 非 nil 时 Invoke 返回该错误，模拟适配器失败路径。
	Err error
	// ValueOverride 非 nil 时替代按 ReturnSchema 构造的合法返回值；
	// 用途是制造 schema 违规反例，让套件的反例守护可单测。
	ValueOverride any

	mu          sync.Mutex
	configs     []cognition.AdapterConfig
	probeCount  int
	closeCount  int
	invocations []*cognition.Envelope
}

var _ cognition.Adapter = (*FakeAdapter)(nil)
var _ EnvelopeRecorder = (*FakeAdapter)(nil)

// NewFakeAdapter 返回预填缺省行为的合规 fake：全能力 + 非零 token 用量。
func NewFakeAdapter() *FakeAdapter {
	return &FakeAdapter{
		Caps: cognition.AgentCaps{
			Vision: true, ToolUse: true, LongContext: true, StructuredOutput: true,
		},
		Usage: cognition.TokenUsage{InputTokens: 10, OutputTokens: 5},
	}
}

// Configure 记录配置供断言；不做连接（fake 无外部资源可连）。
func (a *FakeAdapter) Configure(cfg cognition.AdapterConfig) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.configs = append(a.configs, cfg)
	return nil
}

// Probe 恒成功：fake 没有"不可达"状态，只记录调用次数。
func (a *FakeAdapter) Probe(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	a.probeCount++
	return nil
}

// Invoke 尊重 ctx.Done()：入口先查一次，注入延迟期间持续 select——
// 两者缺一都会让"取消及时响应"条款失去覆盖。
func (a *FakeAdapter) Invoke(ctx context.Context, env *cognition.Envelope) (*cognition.Result, error) {
	a.mu.Lock()
	a.invocations = append(a.invocations, env)
	delay, errOverride, valueOverride := a.Delay, a.Err, a.ValueOverride
	usage, model := a.Usage, a.Model
	a.mu.Unlock()

	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if delay > 0 {
		timer := time.NewTimer(delay)
		defer timer.Stop()
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-timer.C:
		}
	}
	if errOverride != nil {
		return nil, errOverride
	}
	value := valueOverride
	if value == nil {
		value = ValidReturnFor(env.ReturnSchema)
	}
	return &cognition.Result{Value: value, Model: model, Usage: usage}, nil
}

func (a *FakeAdapter) Capabilities() cognition.AgentCaps { return a.Caps }

// Close 幂等：无资源可释放，只记录次数供泄漏断言。
func (a *FakeAdapter) Close() error {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.closeCount++
	return nil
}

// LastEnvelope 返回最近一次 Invoke 收到的信封；从未被调用时为 nil。
func (a *FakeAdapter) LastEnvelope() *cognition.Envelope {
	a.mu.Lock()
	defer a.mu.Unlock()
	if len(a.invocations) == 0 {
		return nil
	}
	return a.invocations[len(a.invocations)-1]
}

// Invocations 返回全部收到信封的快照副本。
func (a *FakeAdapter) Invocations() []*cognition.Envelope {
	a.mu.Lock()
	defer a.mu.Unlock()
	return append([]*cognition.Envelope(nil), a.invocations...)
}

// Configs 返回 Configure 收到的配置快照副本。
func (a *FakeAdapter) Configs() []cognition.AdapterConfig {
	a.mu.Lock()
	defer a.mu.Unlock()
	return append([]cognition.AdapterConfig(nil), a.configs...)
}

// CloseCount 报告 Close 被调用的次数（幂等性断言用）。
func (a *FakeAdapter) CloseCount() int {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.closeCount
}

// ValidReturnFor 按 return_schema 构造一个能通过 cognition.NewReturnValidator
// 校验的最小合法返回值；未知 schema 返回 nil。集中在此处的原因：合法样例
// 是"返回归一化符合 return_schema"条款的单一真理源，fake 与上层桩路径
// 测试共用，避免各处手搓样例漂移。
func ValidReturnFor(schema cognition.ReturnSchema) any {
	switch schema {
	case cognition.SchemaSubTasks:
		return &cognition.SubTasks{Items: []cognition.SubTask{{ID: "t1", Goal: "open target page"}}}
	case cognition.SchemaActionDecision:
		return &cognition.ActionDecision{
			Action:    cognition.Action{Kind: "click", TargetRef: "#submit"},
			Rationale: "submit is the only actionable candidate",
		}
	case cognition.SchemaLocatorBundle:
		return &cognition.LocatorBundle{Locators: []cognition.Locator{
			{Strategy: "css", Value: "#submit", Confidence: 0.9},
		}}
	case cognition.SchemaActionGraphPatch:
		return &cognition.ActionGraphPatch{Ops: []cognition.PatchOp{
			{Op: "replace", StepIdx: 1, Action: cognition.Action{Kind: "click", TargetRef: "#next"}},
		}}
	case cognition.SchemaVerdictWithReason:
		return &cognition.VerdictWithReason{Pass: true, Reason: "goal state reached"}
	case cognition.SchemaNamingAndAssertions:
		return &cognition.NamingAndAssertions{
			SkillName:      "demo-checkout",
			ParameterNames: []string{"quantity"},
			Assertions:     []cognition.Assertion{{Kind: "url", Target: "location", Expect: "/done"}},
		}
	default:
		return nil
	}
}
