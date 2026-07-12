// suite_test.go 验证套件自身的两个方向（任务 4.1 完成标准）：
// 正向——FakeAdapter 与内置 Human Escalation 全绿；
// 反向——违规适配器（丢 budget_tokens / 坏返回 / 负 token）被判失败。
// 反向断言经导出的 Check* 函数完成：套件恒绿时必须能证明判据本身有效。
package contracttest

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/WW-AI-Lab/Agent-RPA/internal/cognition"
)

// ---- 正向：两个内置实现全绿 ----

func TestFakeAdapterPassesContract(t *testing.T) {
	RunAdapterContract(t, "FakeAdapter", func() cognition.Adapter {
		return NewFakeAdapter()
	})
}

func TestHumanEscalationAdapterPassesContract(t *testing.T) {
	RunAdapterContract(t, "HumanEscalation", func() cognition.Adapter {
		return cognition.NewHumanEscalationAdapter()
	})
}

// TestHumanEscalationSpecifics 补充通用套件无法覆盖的 human 专属语义
// （spec「人工升级适配器为内置兜底」）：恒 needs-human、零 token、
// 升级事件字段齐备。
func TestHumanEscalationSpecifics(t *testing.T) {
	a := cognition.NewHumanEscalationAdapter()
	env := NewEnvelope(cognition.RequestRelocate, "run-human")
	res, err := a.Invoke(context.Background(), env)
	if err != nil {
		t.Fatalf("Invoke: %v", err)
	}
	if !res.NeedsHuman {
		t.Error("human 适配器结果必须 NeedsHuman=true")
	}
	if res.Usage.Total() != 0 {
		t.Errorf("human 适配器 token 必须恒为 0（零 LLM、零网络），got %d", res.Usage.Total())
	}
	if res.Value != nil {
		t.Errorf("human 适配器不产出自动结果，Value 应为 nil，got %v", res.Value)
	}
	if res.Escalation == nil {
		t.Fatal("human 适配器必须产出升级事件")
	}
	if res.Escalation.RunID != "run-human" || res.Escalation.RequestType != cognition.RequestRelocate {
		t.Errorf("升级事件字段与信封不一致: %+v", res.Escalation)
	}
	if res.Escalation.ContextRef == "" {
		t.Error("升级事件必须携带失败上下文引用")
	}
}

// TestFakeAdapterCancelDuringDelay 验证进行中的取消（相对套件的"入口即
// 已取消"用例）：延迟远大于取消时点，Invoke 必须在取消后立即返回，
// 而不是睡满延迟——这证明 FakeAdapter 的 Delay 机制真实尊重 ctx.Done()。
func TestFakeAdapterCancelDuringDelay(t *testing.T) {
	a := NewFakeAdapter()
	a.Delay = 5 * time.Second
	ctx, cancel := context.WithCancel(context.Background())

	start := time.Now()
	done := make(chan error, 1)
	go func() {
		_, err := a.Invoke(ctx, NewEnvelope(cognition.RequestPlan, "run-cancel-midflight"))
		done <- err
	}()
	time.Sleep(20 * time.Millisecond)
	cancel()

	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Errorf("expected context.Canceled, got %v", err)
		}
		if elapsed := time.Since(start); elapsed > time.Second {
			t.Errorf("取消后 %v 才返回，未及时响应", elapsed)
		}
	case <-time.After(cancelReturnBudget):
		t.Fatal("Invoke 未在时限内响应进行中的取消")
	}
}

// ---- 反向：违规适配器必须被判失败 ----

// budgetDropperAdapter 复制信封但丢弃 budget_tokens：模拟"信封翻译丢字段"
// 违规。复用 FakeAdapter 的记录机制，让 LastEnvelope 报告被改写后的信封。
type budgetDropperAdapter struct{ *FakeAdapter }

func (b *budgetDropperAdapter) Invoke(ctx context.Context, env *cognition.Envelope) (*cognition.Result, error) {
	cp := *env
	cp.Constraints.BudgetTokens = 0
	return b.FakeAdapter.Invoke(ctx, &cp)
}

func TestSuiteChecksRejectViolatingAdapters(t *testing.T) {
	ctx := context.Background()

	t.Run("DropsBudgetTokens", func(t *testing.T) {
		bad := &budgetDropperAdapter{FakeAdapter: NewFakeAdapter()}
		env := NewEnvelope(cognition.RequestRelocate, "run-bad-budget")
		if _, err := bad.Invoke(ctx, env); err != nil {
			t.Fatalf("Invoke: %v", err)
		}
		if err := CheckEnvelopePreserved(env, bad.LastEnvelope()); err == nil {
			t.Fatal("丢弃 budget_tokens 的适配器必须被 CheckEnvelopePreserved 判失败")
		}
	})

	t.Run("WrongReturnSchema", func(t *testing.T) {
		bad := NewFakeAdapter()
		// relocate 期望 LocatorBundle，这里强制返回 SubTasks。
		bad.ValueOverride = &cognition.SubTasks{Items: []cognition.SubTask{{ID: "t1", Goal: "g"}}}
		env := NewEnvelope(cognition.RequestRelocate, "run-bad-return")
		res, err := bad.Invoke(ctx, env)
		if err != nil {
			t.Fatalf("Invoke: %v", err)
		}
		cerr := CheckResult(env.ReturnSchema, res)
		if cerr == nil {
			t.Fatal("返回不符 return_schema 的适配器必须被 CheckResult 判失败")
		}
		if !errors.Is(cerr, cognition.ErrSchemaViolation) {
			t.Errorf("失败原因应指向 schema 违规条款, got %v", cerr)
		}
	})

	t.Run("FreeTextReturn", func(t *testing.T) {
		bad := NewFakeAdapter()
		bad.ValueOverride = "free text answer: try clicking the blue button"
		env := NewEnvelope(cognition.RequestValidate, "run-free-text")
		res, err := bad.Invoke(ctx, env)
		if err != nil {
			t.Fatalf("Invoke: %v", err)
		}
		if CheckResult(env.ReturnSchema, res) == nil {
			t.Fatal("自由文本返回必须被判失败（design 决策 2：不做兜底解析）")
		}
	})

	t.Run("NegativeTokenUsage", func(t *testing.T) {
		bad := NewFakeAdapter()
		bad.Usage = cognition.TokenUsage{InputTokens: -1, OutputTokens: 5}
		env := NewEnvelope(cognition.RequestPlan, "run-bad-tokens")
		res, err := bad.Invoke(ctx, env)
		if err != nil {
			t.Fatalf("Invoke: %v", err)
		}
		if CheckResult(env.ReturnSchema, res) == nil {
			t.Fatal("上报负 token 的适配器必须被 CheckResult 判失败")
		}
	})

	t.Run("NilResult", func(t *testing.T) {
		if CheckResult(cognition.SchemaSubTasks, nil) == nil {
			t.Fatal("nil Result 必须被判失败")
		}
	})

	t.Run("NeitherValueNorNeedsHuman", func(t *testing.T) {
		if CheckResult(cognition.SchemaSubTasks, &cognition.Result{}) == nil {
			t.Fatal("既无 Value 也非 NeedsHuman 的结果必须被判失败")
		}
	})
}
