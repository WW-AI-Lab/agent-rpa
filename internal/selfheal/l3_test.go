// l3_test.go 覆盖 L3 子流程重规划 scenario（tasks 4.2，主 agent）：stub
// 适配器下修复成功、非法 patch 拒绝（零写入）、无驱动直升人工、重试验证
// 失败判 L3 失败、次数超限不发请求（真实分级引擎端到端）。
// 路由器用真实 NewRouter + contracttest.FakeAdapter（stub 模式），
// 复用 l2_test.go 的注册表 fake 与 writeback_fakes_test.go 的夹具。
package selfheal

import (
	"context"
	"encoding/json"
	"errors"
	"testing"

	"github.com/WW-AI-Lab/Agent-RPA/internal/cognition"
	"github.com/WW-AI-Lab/Agent-RPA/internal/cognition/contracttest"
	"github.com/WW-AI-Lab/Agent-RPA/pkg/skillpkg"
)

// fakeRetrier 记录重试调用并可注入失败。
type fakeRetrier struct {
	err   error
	calls [][]string
	pkgs  []*skillpkg.SkillPackage
}

func (r *fakeRetrier) RetrySubflow(_ context.Context, next *skillpkg.SkillPackage, nodeIDs []string) error {
	r.calls = append(r.calls, append([]string(nil), nodeIDs...))
	r.pkgs = append(r.pkgs, next)
	return r.err
}

// l3ConfirmNodeJSON 构造合法的插入节点（交互节点：≥2 种定位器 + 断言）。
func l3ConfirmNodeJSON(t *testing.T) string {
	t.Helper()
	node := skillpkg.Node{
		Type:   skillpkg.NodeClick,
		Intent: "点击新增的确认按钮",
		TargetLocators: []skillpkg.Locator{
			{Kind: skillpkg.LocatorAX, Value: "role=button,name~=确认", Rank: 0.9},
			{Kind: skillpkg.LocatorCSS, Value: "#confirm-step", Rank: 0.5},
		},
		Assertions: []skillpkg.Assertion{{Kind: skillpkg.AssertElementAppears, Expr: "role=status,name~=已确认"}},
	}
	b, err := json.Marshal(node)
	if err != nil {
		t.Fatalf("marshal 节点: %v", err)
	}
	return string(b)
}

// l3InsertPatch 是"流程多一步"的合法 patch：主链位置 1（n1 与 n2 之间）
// 插入确认节点。
func l3InsertPatch(t *testing.T) *cognition.ActionGraphPatch {
	t.Helper()
	return &cognition.ActionGraphPatch{Ops: []cognition.PatchOp{{
		Op:      "insert",
		StepIdx: 1,
		Action:  cognition.Action{Kind: "click", TargetRef: "n1b", Value: l3ConfirmNodeJSON(t)},
	}}}
}

type l3Fixture struct {
	adapter *contracttest.FakeAdapter
	store   *fakeStore
	retrier *fakeRetrier
	gate    *fakeGate
	events  []cognition.EscalationEvent
	c       *Coordinator
}

// newL3Fixture 装配 L3 测试协调器：真实 Router（healer 指向 FakeAdapter，
// human 注册真实升级适配器）+ 内存 SkillStore（seed 基线版本）。
// withHealer=false 模拟无驱动配置（I-6 场景）。
func newL3Fixture(t *testing.T, withHealer bool, opts ...Option) *l3Fixture {
	t.Helper()
	fx := &l3Fixture{
		adapter: contracttest.NewFakeAdapter(),
		store:   newFakeStore(),
		retrier: &fakeRetrier{},
		gate:    &fakeGate{published: true},
	}
	reg := newL2AdapterRegistry()
	_ = reg.Register(cognition.HumanAdapterName, cognition.NewHumanEscalationAdapter())
	healer := cognition.DriverRef{}
	if withHealer {
		_ = reg.Register("fake-healer", fx.adapter)
		healer = cognition.DriverRef{Adapter: "fake-healer"}
	}
	router := cognition.NewRouter(reg, nil, nil, cognition.NewReturnValidator(), nil, false,
		healer, cognition.DriverRef{})
	fx.c = New("run-l3", Deps{
		Router:   router,
		Retrier:  fx.retrier,
		Registry: fx.store,
		Gate:     fx.gate,
		OnEscalation: func(ev cognition.EscalationEvent) {
			fx.events = append(fx.events, ev)
		},
	}, opts...)
	return fx
}

func TestRunL3RepairSuccess(t *testing.T) {
	fx := newL3Fixture(t, true)
	base := wbBasePackage(t)
	fx.store.seed(t, mustMarshal(t, base), skillpkg.StatusPublished)
	fx.adapter.ValueOverride = l3InsertPatch(t)

	out, err := fx.c.runL3(context.Background(), wbFailure(base))
	if err != nil {
		t.Fatalf("runL3 err = %v", err)
	}
	if out.Patched == nil {
		t.Fatal("outcome.Patched 应为 patch 应用产物")
	}
	if _, ok := out.Patched.ActionGraph.Nodes["n1b"]; !ok {
		t.Fatalf("应用产物应含插入节点 n1b: %v", out.Patched.ActionGraph.Nodes)
	}
	// 修复子流程实际重试验证已执行：影响节点 = 插入节点 + 失败节点。
	if len(fx.retrier.calls) != 1 {
		t.Fatalf("retrier calls = %v，want 1 次", fx.retrier.calls)
	}
	got := fx.retrier.calls[0]
	if len(got) != 2 || got[0] != "n1b" || got[1] != "n2" {
		t.Fatalf("重试节点序 = %v，want [n1b n2]", got)
	}
	// 信封断言：subflow_ref = 失败节点 id、预算显式携带、usage 计量。
	env := fx.adapter.LastEnvelope()
	if env.RepairSubflow == nil || env.RepairSubflow.SubflowRef != "n2" {
		t.Fatalf("RepairSubflow payload = %+v，want SubflowRef n2", env.RepairSubflow)
	}
	if env.Constraints.BudgetTokens != fx.c.perStepBudget() || env.Constraints.BudgetTokens == 0 {
		t.Fatalf("信封预算 = %d，want 非零每步预算 %d", env.Constraints.BudgetTokens, fx.c.perStepBudget())
	}
	if fx.c.HealTokens() != fx.adapter.Usage.Total() {
		t.Fatalf("HealTokens = %d，want %d", fx.c.HealTokens(), fx.adapter.Usage.Total())
	}
}

func TestRunL3RejectsInvalidPatch(t *testing.T) {
	fx := newL3Fixture(t, true)
	base := wbBasePackage(t)
	fx.store.seed(t, mustMarshal(t, base), skillpkg.StatusPublished)
	// I-2 违规：节点 JSON 携带 delay_ms 时序字段（契约外，严格解码拒绝）。
	fx.adapter.ValueOverride = &cognition.ActionGraphPatch{Ops: []cognition.PatchOp{{
		Op: "insert", StepIdx: 1,
		Action: cognition.Action{Kind: "click", TargetRef: "n1b",
			Value: `{"type":"click","intent":"x","delay_ms":120}`},
	}}}

	_, err := fx.c.runL3(context.Background(), wbFailure(base))
	var pre *PatchRejectedError
	if !errors.As(err, &pre) {
		t.Fatalf("err = %v，want *PatchRejectedError", err)
	}
	// 拒绝即零写入：无重试、注册表版本数不变。
	if len(fx.retrier.calls) != 0 {
		t.Fatal("被拒 patch 不得进入重试验证")
	}
	if n := fx.store.versionCount(wbSkillRef); n != 1 {
		t.Fatalf("版本数 = %d，want 1（零写入）", n)
	}
}

func TestRunL3NoDriverEscalatesHuman(t *testing.T) {
	fx := newL3Fixture(t, false)
	base := wbBasePackage(t)
	fx.store.seed(t, mustMarshal(t, base), skillpkg.StatusPublished)

	_, err := fx.c.runL3(context.Background(), wbFailure(base))
	if !errors.Is(err, ErrNeedsHuman) {
		t.Fatalf("err = %v，want ErrNeedsHuman", err)
	}
	// Router 的 human fallback 事件被转发；无任何 LLM 调用。
	if len(fx.events) == 0 {
		t.Fatal("应转发 Router 的升级事件")
	}
	if len(fx.adapter.Invocations()) != 0 {
		t.Fatal("无驱动场景不得触达任何 Agent 适配器")
	}
}

func TestRunL3RetryFailureFailsLevel(t *testing.T) {
	fx := newL3Fixture(t, true)
	base := wbBasePackage(t)
	fx.store.seed(t, mustMarshal(t, base), skillpkg.StatusPublished)
	fx.adapter.ValueOverride = l3InsertPatch(t)
	fx.retrier.err = errors.New("确认按钮点击后断言未通过")

	_, err := fx.c.runL3(context.Background(), wbFailure(base))
	if err == nil || errors.As(err, new(*PatchRejectedError)) {
		t.Fatalf("重试失败应判 L3 失败（非 patch 拒绝）: %v", err)
	}
	if n := fx.store.versionCount(wbSkillRef); n != 1 {
		t.Fatalf("重试失败不得回写: 版本数 = %d，want 1", n)
	}
}

// TestL3LimitBlocksSecondRequestEndToEnd 用真实分级引擎端到端验证
// "次数超限不发请求"（spec「L3 次数上限触发升级人工」）：L1/L2 因依赖
// 缺席失败 → 首次 L3 修复成功；第二步的 L3 在 precheck 被拦，适配器
// 不再收到 RepairSubflow。
func TestL3LimitBlocksSecondRequestEndToEnd(t *testing.T) {
	fx := newL3Fixture(t, true)
	base := wbBasePackage(t)
	fx.store.seed(t, mustMarshal(t, base), skillpkg.StatusPublished)
	fx.adapter.ValueOverride = l3InsertPatch(t)

	fix, err := fx.c.HealStep(context.Background(), wbFailure(base))
	if err != nil {
		t.Fatalf("首次 HealStep err = %v", err)
	}
	if fix.Level != LevelL3 {
		t.Fatalf("fix.Level = %s，want L3", fix.Level)
	}
	invocationsAfterFirst := len(fx.adapter.Invocations())

	second := wbFailure(base)
	second.NodeID = "n1"
	_, err = fx.c.HealStep(context.Background(), second)
	if !errors.Is(err, ErrL3LimitReached) {
		t.Fatalf("err = %v，want ErrL3LimitReached", err)
	}
	if got := len(fx.adapter.Invocations()); got != invocationsAfterFirst {
		t.Fatalf("超限后适配器调用数 = %d，want 不变 %d（不发请求）", got, invocationsAfterFirst)
	}
}
