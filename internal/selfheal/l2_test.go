// l2_test.go 覆盖 L2 单步重定位 scenario（tasks 4.1）：修复成功（信封断言
// 含显式预算/return_schema/映射后 failed_locators）、归一化验证强制、
// 请求失败降级人工、无驱动直升人工（I-6）、依赖缺席降级、打包器缺席不
// 阻塞、I-5 打包产物原样透传。路由器用真实 NewRouter + contracttest
// FakeAdapter 装配（参考 cognition/router_test.go 手法），上游能力全 fake。
// 全部辅助类型带 l2 前缀，避免与并发切片的测试辅助冲突。
package selfheal

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"

	browsernode "github.com/WW-AI-Lab/Agent-RPA/api/proto"
	"github.com/WW-AI-Lab/Agent-RPA/internal/cognition"
	"github.com/WW-AI-Lab/Agent-RPA/internal/cognition/contracttest"
	"github.com/WW-AI-Lab/Agent-RPA/pkg/skillpkg"
)

// ---- 测试 fake（参考 state_test.go 风格）----

// l2AdapterRegistry 是最小内存注册表。router_test.go 的 stub 属 cognition
// 包内部测试，此处不可复用，独立实现。
type l2AdapterRegistry struct{ m map[string]cognition.Adapter }

func newL2AdapterRegistry() *l2AdapterRegistry {
	return &l2AdapterRegistry{m: map[string]cognition.Adapter{}}
}

func (r *l2AdapterRegistry) Register(name string, a cognition.Adapter) error {
	r.m[name] = a
	return nil
}

func (r *l2AdapterRegistry) Resolve(name string) (cognition.Adapter, bool) {
	a, ok := r.m[name]
	return a, ok
}

func (r *l2AdapterRegistry) Names() []string {
	names := make([]string, 0, len(r.m))
	for n := range r.m {
		names = append(names, n)
	}
	return names
}

// fakeL2Mapper 模拟 locator-repository 唯一翻译层：正向映射打 "mapped-"
// 标记（信封断言据此确认映射产物未被绕过），归一化模拟 aria→ax 别名
// 归一与未知 strategy 剔除。
type fakeL2Mapper struct {
	mapErr   error
	normFunc func(*cognition.LocatorBundle) ([]skillpkg.Locator, error)
}

func (m *fakeL2Mapper) MapFailedLocators(locs []skillpkg.Locator) ([]cognition.Locator, error) {
	if m.mapErr != nil {
		return nil, m.mapErr
	}
	out := make([]cognition.Locator, 0, len(locs))
	for _, l := range locs {
		out = append(out, cognition.Locator{Strategy: "mapped-" + string(l.Kind), Value: l.Value})
	}
	return out, nil
}

var l2StrategyKinds = map[string]skillpkg.LocatorKind{
	"aria": skillpkg.LocatorAX, "ax": skillpkg.LocatorAX,
	"css": skillpkg.LocatorCSS, "xpath": skillpkg.LocatorXPath,
	"attr": skillpkg.LocatorAttr, "visual": skillpkg.LocatorVisual,
	"text": skillpkg.LocatorText,
}

func (m *fakeL2Mapper) NormalizeBundle(bundle *cognition.LocatorBundle) ([]skillpkg.Locator, error) {
	if m.normFunc != nil {
		return m.normFunc(bundle)
	}
	var out []skillpkg.Locator
	for _, l := range bundle.Locators {
		kind, ok := l2StrategyKinds[l.Strategy]
		if !ok {
			continue // 未知 strategy 剔除（模拟归一化的非法剔除）
		}
		out = append(out, skillpkg.Locator{Kind: kind, Value: l.Value, Rank: 1})
	}
	return out, nil
}

type fakeL2Packer struct {
	out   *cognition.MultimodalContext
	err   error
	calls int
}

func (p *fakeL2Packer) PackContext(_ context.Context, _ *StepFailure, _ *browsernode.MultimodalSnapshot) (*cognition.MultimodalContext, error) {
	p.calls++
	return p.out, p.err
}

type fakeL2Verifier struct {
	hits map[string]bool // key = kind|value
	err  error
	seen []skillpkg.Locator
}

func l2LocKey(l skillpkg.Locator) string { return string(l.Kind) + "|" + l.Value }

func (v *fakeL2Verifier) VerifyLocator(_ context.Context, _ *StepFailure, loc skillpkg.Locator) (bool, error) {
	v.seen = append(v.seen, loc)
	if v.err != nil {
		return false, v.err
	}
	return v.hits[l2LocKey(loc)], nil
}

type fakeL2Plan struct{ desc string }

func (p *fakeL2Plan) Apply(src *skillpkg.SkillPackage) (*skillpkg.SkillPackage, error) {
	return src, nil
}
func (p *fakeL2Plan) Description() string { return p.desc }

type fakeL2Plans struct {
	err          error
	replacements [][]skillpkg.Locator
}

func (p *fakeL2Plans) BuildPromotion(_ context.Context, _ *StepFailure, _ skillpkg.Locator) (WritePlan, error) {
	return nil, errors.New("L2 不应构造 PromotionPlan")
}

func (p *fakeL2Plans) BuildReplacement(_ context.Context, _ *StepFailure, add []skillpkg.Locator) (WritePlan, error) {
	p.replacements = append(p.replacements, add)
	if p.err != nil {
		return nil, p.err
	}
	return &fakeL2Plan{desc: "replacement"}, nil
}

// l2NeverRouter 断言依赖检查前置于任何 Dispatch。
type l2NeverRouter struct{ t *testing.T }

func (r l2NeverRouter) Dispatch(context.Context, *cognition.Envelope) (*cognition.Result, error) {
	r.t.Fatal("依赖检查应在 Router.Dispatch 之前拦截")
	return nil, nil
}

// ---- 装配辅助 ----

type l2Fixture struct {
	adapter  *contracttest.FakeAdapter
	mapper   *fakeL2Mapper
	packer   *fakeL2Packer
	verifier *fakeL2Verifier
	plans    *fakeL2Plans
	events   []cognition.EscalationEvent
	c        *Coordinator
}

// newL2Fixture 用真实 NewRouter 装配：human 注册真实升级适配器（I-6 降级
// 终点），defaultHealer 按 healer 参数指向 FakeAdapter 或留空（无驱动场景）。
// DriverRef.BudgetTokens 故意设 999：信封预算由协调器显式携带（非零），
// Router 不得再注入驱动预算——成功用例据此断言 design D5。
func newL2Fixture(t *testing.T, healer cognition.DriverRef, opts ...Option) *l2Fixture {
	t.Helper()
	fx := &l2Fixture{
		adapter:  contracttest.NewFakeAdapter(),
		mapper:   &fakeL2Mapper{},
		packer:   &fakeL2Packer{},
		verifier: &fakeL2Verifier{hits: map[string]bool{}},
		plans:    &fakeL2Plans{},
	}
	registry := newL2AdapterRegistry()
	_ = registry.Register(cognition.HumanAdapterName, cognition.NewHumanEscalationAdapter())
	_ = registry.Register("fake-healer", fx.adapter)
	router := cognition.NewRouter(registry, nil, nil, cognition.NewReturnValidator(), nil, false,
		healer, cognition.DriverRef{})
	fx.c = New("run-l2", Deps{
		Router:   router,
		Mapper:   fx.mapper,
		Packer:   fx.packer,
		Verifier: fx.verifier,
		Plans:    fx.plans,
		OnEscalation: func(ev cognition.EscalationEvent) {
			fx.events = append(fx.events, ev)
		},
	}, opts...)
	return fx
}

func l2HealerRef() cognition.DriverRef {
	return cognition.DriverRef{Adapter: "fake-healer", BudgetTokens: 999}
}

func l2Failure() *StepFailure {
	return &StepFailure{
		RunID:    "run-l2",
		SkillRef: "skill/demo",
		Version:  "1.0.0",
		NodeID:   "n1",
		NodeType: skillpkg.NodeClick,
		Intent:   "点击提交",
		Locators: []skillpkg.Locator{{Kind: skillpkg.LocatorCSS, Value: "#old", Rank: 1}},
		Snapshot: &browsernode.MultimodalSnapshot{},
	}
}

// ---- 修复成功 ----

func TestL2RepairSuccess(t *testing.T) {
	fx := newL2Fixture(t, l2HealerRef())
	// 返回束含 aria 别名与一个未知 strategy（spec「返回束必须归一化并验证」
	// scenario）：归一化 aria→ax、未知剔除。
	fx.adapter.ValueOverride = &cognition.LocatorBundle{Locators: []cognition.Locator{
		{Strategy: "aria", Value: "#submit-v2", Confidence: 0.9},
		{Strategy: "hologram", Value: "#ghost", Confidence: 0.5},
	}}
	fx.verifier.hits[l2LocKey(skillpkg.Locator{Kind: skillpkg.LocatorAX, Value: "#submit-v2"})] = true
	mc := &cognition.MultimodalContext{AXTree: "packed-ax", ScreenshotArtifact: "artifact://run-l2/n1.png"}
	fx.packer.out = mc

	f := l2Failure()
	out, err := fx.c.runL2(context.Background(), f)
	if err != nil {
		t.Fatalf("runL2 err = %v", err)
	}

	// 命中定位器与修复束：命中排首 + 原束其余。
	if out.HitLocator == nil || out.HitLocator.Kind != skillpkg.LocatorAX || out.HitLocator.Value != "#submit-v2" {
		t.Fatalf("HitLocator = %+v", out.HitLocator)
	}
	if len(out.Locators) != 2 || out.Locators[0] != *out.HitLocator || out.Locators[1].Value != "#old" {
		t.Fatalf("Locators = %+v", out.Locators)
	}
	// 未知 strategy 已被归一化剔除：验证器只见 1 个候选。
	if len(fx.verifier.seen) != 1 {
		t.Fatalf("验证候选数 = %d，want 1（未知 strategy 须剔除）", len(fx.verifier.seen))
	}
	// BuildReplacement 被调且只携带命中定位器。
	if len(fx.plans.replacements) != 1 || len(fx.plans.replacements[0]) != 1 ||
		fx.plans.replacements[0][0] != *out.HitLocator {
		t.Fatalf("BuildReplacement 调用 = %+v", fx.plans.replacements)
	}
	if out.Plan == nil {
		t.Fatal("成功路径 Plan 不得为 nil")
	}
	if !strings.Contains(out.Change, "L2") || !strings.Contains(out.Change, "#submit-v2") {
		t.Fatalf("Change = %q", out.Change)
	}
	// heal token 累计等于 FakeAdapter 实报用量总量（I-4）。
	if got, want := fx.c.HealTokens(), fx.adapter.Usage.Total(); got != want {
		t.Fatalf("HealTokens = %d，want %d", got, want)
	}

	// 信封断言（spec「L2 信封携带每步预算」「在场性路由复用」）。
	env := fx.adapter.LastEnvelope()
	if env == nil {
		t.Fatal("FakeAdapter 未收到信封")
	}
	if env.Constraints.BudgetTokens == 0 || env.Constraints.BudgetTokens != fx.c.perStepBudget() {
		t.Fatalf("信封预算 = %d，want 非零 perStepBudget %d", env.Constraints.BudgetTokens, fx.c.perStepBudget())
	}
	if env.Constraints.BudgetTokens == 999 {
		t.Fatal("信封预算不得来自 DriverRef 注入（协调器必须显式携带，design D5）")
	}
	if env.RequestType != cognition.RequestRelocate || env.ReturnSchema != cognition.SchemaLocatorBundle {
		t.Fatalf("信封类型/schema = %s/%s", env.RequestType, env.ReturnSchema)
	}
	if env.RunID != "run-l2" || env.SkillRef != "skill/demo" || env.Step == nil || env.Step.Intent != f.Intent {
		t.Fatalf("信封标识字段 = %+v", env)
	}
	// failed_locators 必须是唯一翻译层的映射产物（"mapped-" 标记）。
	if env.Relocate == nil || env.Relocate.StepIntent != f.Intent ||
		len(env.Relocate.FailedLocators) != 1 ||
		env.Relocate.FailedLocators[0].Strategy != "mapped-css" ||
		env.Relocate.FailedLocators[0].Value != "#old" {
		t.Fatalf("Relocate payload = %+v", env.Relocate)
	}
	// I-5：打包器产物原样透传（脱敏责任在打包器 + Router Sanitizer，
	// 本包不自建第三套规则）。
	if env.MultimodalCtx != mc {
		t.Fatalf("MultimodalCtx 未原样透传：%+v", env.MultimodalCtx)
	}
}

// ---- 归一化与验证强制 ----

func TestL2VerifierAllMissReturnsNoCandidates(t *testing.T) {
	fx := newL2Fixture(t, l2HealerRef())
	fx.adapter.ValueOverride = &cognition.LocatorBundle{Locators: []cognition.Locator{
		{Strategy: "aria", Value: "#a", Confidence: 0.9},
		{Strategy: "css", Value: "#b", Confidence: 0.8},
	}}
	// 验证器全 miss：未验证候选不得成为修复结果。

	_, err := fx.c.runL2(context.Background(), l2Failure())
	if !errors.Is(err, ErrNoCandidates) {
		t.Fatalf("err = %v，want ErrNoCandidates", err)
	}
	if len(fx.verifier.seen) != 2 {
		t.Fatalf("验证候选数 = %d，want 2（逐候选验证）", len(fx.verifier.seen))
	}
	if len(fx.plans.replacements) != 0 {
		t.Fatal("失败路径不得构造回写计划")
	}
	// 请求已发生：token 成功失败都计量（I-4）。
	if got := fx.c.HealTokens(); got != fx.adapter.Usage.Total() {
		t.Fatalf("HealTokens = %d，失败路径也须计量", got)
	}
}

func TestL2NormalizeEmptyReturnsNoCandidates(t *testing.T) {
	fx := newL2Fixture(t, l2HealerRef())
	// 全部候选 strategy 未知 → 归一化剔除后为空。
	fx.adapter.ValueOverride = &cognition.LocatorBundle{Locators: []cognition.Locator{
		{Strategy: "hologram", Value: "#x"},
	}}

	_, err := fx.c.runL2(context.Background(), l2Failure())
	if !errors.Is(err, ErrNoCandidates) {
		t.Fatalf("err = %v，want ErrNoCandidates", err)
	}
	if len(fx.verifier.seen) != 0 {
		t.Fatal("归一化为空时不得进入验证")
	}
}

func TestL2NormalizeErrorReturnsNoCandidates(t *testing.T) {
	fx := newL2Fixture(t, l2HealerRef())
	fx.mapper.normFunc = func(*cognition.LocatorBundle) ([]skillpkg.Locator, error) {
		return nil, errors.New("bundle 全部非法")
	}

	_, err := fx.c.runL2(context.Background(), l2Failure())
	if !errors.Is(err, ErrNoCandidates) {
		t.Fatalf("err = %v，want ErrNoCandidates", err)
	}
}

// ---- 请求失败升级 ----

func TestL2AdapterFailureDegradesToNeedsHuman(t *testing.T) {
	fx := newL2Fixture(t, l2HealerRef())
	fx.adapter.Err = errors.New("adapter exploded")

	_, err := fx.c.runL2(context.Background(), l2Failure())
	if !errors.Is(err, ErrNeedsHuman) {
		t.Fatalf("err = %v，want ErrNeedsHuman", err)
	}
	// Router 降级 human 产生的升级事件被转发到 OnEscalation。
	if len(fx.events) != 1 {
		t.Fatalf("升级事件数 = %d，want 1", len(fx.events))
	}
	if fx.events[0].RunID != "run-l2" || fx.events[0].RequestType != cognition.RequestRelocate {
		t.Fatalf("升级事件 = %+v", fx.events[0])
	}
	if len(fx.verifier.seen) != 0 || len(fx.plans.replacements) != 0 {
		t.Fatal("needs-human 路径不得验证候选或构造计划")
	}
}

// ---- 无驱动直升人工（I-6）----

func TestL2NoDriverEscalatesToHumanZeroLLM(t *testing.T) {
	// defaultHealer.Adapter 为空：Dispatch 走 escalate → human fallback。
	fx := newL2Fixture(t, cognition.DriverRef{})

	_, err := fx.c.runL2(context.Background(), l2Failure())
	if !errors.Is(err, ErrNeedsHuman) {
		t.Fatalf("err = %v，want ErrNeedsHuman", err)
	}
	if n := len(fx.adapter.Invocations()); n != 0 {
		t.Fatalf("FakeAdapter 被 Invoke %d 次，want 0（零 LLM 调用）", n)
	}
	if fx.c.HealTokens() != 0 {
		t.Fatalf("HealTokens = %d，want 0", fx.c.HealTokens())
	}
	if len(fx.events) != 1 || fx.events[0].RunID != "run-l2" || fx.events[0].At.IsZero() {
		t.Fatalf("升级事件 = %+v", fx.events)
	}
}

func TestL2UnresolvableDriverEscalatesToHuman(t *testing.T) {
	// defaultHealer 指向未注册名：与无驱动同路降级（I-6）。
	fx := newL2Fixture(t, cognition.DriverRef{Adapter: "ghost"})

	_, err := fx.c.runL2(context.Background(), l2Failure())
	if !errors.Is(err, ErrNeedsHuman) {
		t.Fatalf("err = %v，want ErrNeedsHuman", err)
	}
	if n := len(fx.adapter.Invocations()); n != 0 {
		t.Fatalf("FakeAdapter 被 Invoke %d 次，want 0", n)
	}
}

// ---- 依赖缺席降级 ----

func TestL2RouterMissingNeedsHuman(t *testing.T) {
	// 无路由等价无驱动：直升人工而非升 L3 空转（I-6）。
	c := New("run-l2", Deps{Mapper: &fakeL2Mapper{}, Verifier: &fakeL2Verifier{}})
	_, err := c.runL2(context.Background(), l2Failure())
	if !errors.Is(err, ErrNeedsHuman) {
		t.Fatalf("err = %v，want ErrNeedsHuman", err)
	}
}

func TestL2MapperMissingDependency(t *testing.T) {
	c := New("run-l2", Deps{Router: l2NeverRouter{t}, Verifier: &fakeL2Verifier{}})
	_, err := c.runL2(context.Background(), l2Failure())
	if !errors.Is(err, ErrDependencyMissing) {
		t.Fatalf("err = %v，want ErrDependencyMissing", err)
	}
}

func TestL2VerifierMissingDependency(t *testing.T) {
	c := New("run-l2", Deps{Router: l2NeverRouter{t}, Mapper: &fakeL2Mapper{}})
	_, err := c.runL2(context.Background(), l2Failure())
	if !errors.Is(err, ErrDependencyMissing) {
		t.Fatalf("err = %v，want ErrDependencyMissing", err)
	}
}

// ---- 上下文缺失不阻塞 L2 ----

func TestL2PackerAbsentOrFailingStillRepairs(t *testing.T) {
	for name, mutate := range map[string]func(*l2Fixture){
		"packer 缺席": func(fx *l2Fixture) { fx.c.deps.Packer = nil },
		"打包失败":      func(fx *l2Fixture) { fx.packer.out, fx.packer.err = nil, errors.New("pack boom") },
	} {
		t.Run(name, func(t *testing.T) {
			fx := newL2Fixture(t, l2HealerRef())
			mutate(fx)
			fx.adapter.ValueOverride = &cognition.LocatorBundle{Locators: []cognition.Locator{
				{Strategy: "css", Value: "#new", Confidence: 0.9},
			}}
			fx.verifier.hits[l2LocKey(skillpkg.Locator{Kind: skillpkg.LocatorCSS, Value: "#new"})] = true

			out, err := fx.c.runL2(context.Background(), l2Failure())
			if err != nil {
				t.Fatalf("上下文缺失不得阻塞 L2: %v", err)
			}
			if env := fx.adapter.LastEnvelope(); env.MultimodalCtx != nil {
				t.Fatalf("MultimodalCtx = %+v，want nil", env.MultimodalCtx)
			}
			// 打包失败原因不得进入 Change（不留快照内容线索，I-5）。
			if strings.Contains(out.Change, "pack boom") {
				t.Fatalf("Change 泄露打包错误: %q", out.Change)
			}
		})
	}
}

func TestL2MapFailedLocatorsErrorFailsLevel(t *testing.T) {
	fx := newL2Fixture(t, l2HealerRef())
	fx.mapper.mapErr = errors.New("mapping broken")

	_, err := fx.c.runL2(context.Background(), l2Failure())
	if err == nil || errors.Is(err, ErrNeedsHuman) {
		t.Fatalf("err = %v，want 普通 L2 失败（升 L3 而非直升人工）", err)
	}
	if n := len(fx.adapter.Invocations()); n != 0 {
		t.Fatalf("映射失败后不得发起认知请求，Invoke = %d", n)
	}
}

func TestL2PlanBuilderFailureKeepsFix(t *testing.T) {
	for name, mutate := range map[string]func(*l2Fixture){
		"构造失败":     func(fx *l2Fixture) { fx.plans.err = errors.New("plan boom") },
		"Plans 缺席": func(fx *l2Fixture) { fx.c.deps.Plans = nil },
	} {
		t.Run(name, func(t *testing.T) {
			fx := newL2Fixture(t, l2HealerRef())
			mutate(fx)
			fx.adapter.ValueOverride = &cognition.LocatorBundle{Locators: []cognition.Locator{
				{Strategy: "css", Value: "#new", Confidence: 0.9},
			}}
			fx.verifier.hits[l2LocKey(skillpkg.Locator{Kind: skillpkg.LocatorCSS, Value: "#new"})] = true

			out, err := fx.c.runL2(context.Background(), l2Failure())
			if err != nil {
				t.Fatalf("回写计划缺席不得推翻修复: %v", err)
			}
			if out.Plan != nil {
				t.Fatal("Plan 应为 nil")
			}
			if !strings.Contains(out.Change, "修复未沉淀") {
				t.Fatalf("Change 未注明计划缺席原因: %q", out.Change)
			}
		})
	}
}

// ---- 类型防御 ----

func TestL2NonBundleValueFailsLevel(t *testing.T) {
	// 装配无 validator 的路由器，让类型不符的返回穿透到 runL2 的断言点。
	fx := &l2Fixture{
		adapter:  contracttest.NewFakeAdapter(),
		mapper:   &fakeL2Mapper{},
		packer:   &fakeL2Packer{},
		verifier: &fakeL2Verifier{hits: map[string]bool{}},
		plans:    &fakeL2Plans{},
	}
	registry := newL2AdapterRegistry()
	_ = registry.Register(cognition.HumanAdapterName, cognition.NewHumanEscalationAdapter())
	_ = registry.Register("fake-healer", fx.adapter)
	router := cognition.NewRouter(registry, nil, nil, nil, nil, false, l2HealerRef(), cognition.DriverRef{})
	fx.c = New("run-l2", Deps{Router: router, Mapper: fx.mapper, Packer: fx.packer, Verifier: fx.verifier, Plans: fx.plans})
	fx.adapter.ValueOverride = &cognition.SubTasks{Items: []cognition.SubTask{{ID: "t", Goal: "g"}}}

	_, err := fx.c.runL2(context.Background(), l2Failure())
	if !errors.Is(err, ErrNoCandidates) {
		t.Fatalf("err = %v，want ErrNoCandidates（类型不符判 L2 失败）", err)
	}
}

// ---- I-5：信封与留痕脱敏 ----

func TestL2ChangeAndErrorCarryNoSnapshotContent(t *testing.T) {
	const sensitive = "AXTREE-SECRET-hunter2"
	fx := newL2Fixture(t, l2HealerRef())
	dom := sensitive
	f := l2Failure()
	f.Snapshot = &browsernode.MultimodalSnapshot{DomSummary: &dom}
	f.Locators = append(f.Locators, skillpkg.Locator{Kind: skillpkg.LocatorAttr, Value: "%vault:site.password%", Rank: 2})
	fx.adapter.ValueOverride = &cognition.LocatorBundle{Locators: []cognition.Locator{
		{Strategy: "css", Value: "#new", Confidence: 0.9},
	}}
	fx.verifier.hits[l2LocKey(skillpkg.Locator{Kind: skillpkg.LocatorCSS, Value: "#new"})] = true

	out, err := fx.c.runL2(context.Background(), f)
	if err != nil {
		t.Fatalf("runL2 err = %v", err)
	}
	if strings.Contains(out.Change, sensitive) {
		t.Fatalf("Change 泄露快照内容: %q", out.Change)
	}
	// %vault:...% 占位允许原样出现在信封（映射产物），但快照原文不得
	// 出现在 Change；信封的 multimodal_ctx 是打包器产物而非快照原文。
	env := fx.adapter.LastEnvelope()
	if env.MultimodalCtx != fx.packer.out {
		t.Fatal("MultimodalCtx 必须是打包器产物原样透传")
	}
	found := false
	for _, l := range env.Relocate.FailedLocators {
		if l.Value == "%vault:site.password%" {
			found = true
		}
	}
	if !found {
		t.Fatal("vault 占位应原样保留在映射产物中（不解析、不剔除）")
	}
	if fmt.Sprintf("%+v", env.Relocate) == "" || strings.Contains(fmt.Sprintf("%+v", env.Relocate), sensitive) {
		t.Fatal("Relocate payload 泄露快照内容")
	}
}
