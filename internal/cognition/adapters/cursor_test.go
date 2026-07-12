// cursor_test.go 验证 Cursor 回调适配器（tasks 5.1）：fake 会话上的回调
// 闭环、无会话/无能力结构化失败、取消响应、六 request_type 闭环与契约套件。
package adapters

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/WW-AI-Lab/Agent-RPA/internal/cognition"
	"github.com/WW-AI-Lab/Agent-RPA/internal/cognition/contracttest"
)

func cursorConfig() cognition.AdapterConfig {
	return cognition.AdapterConfig{
		Name:   "cursor",
		Type:   cognition.AdapterMCPServerInbound,
		Params: map[string]string{},
	}
}

func newConfiguredCursor(t *testing.T, sessions CallbackSessionSource) *CursorCallbackAdapter {
	t.Helper()
	a := NewCursorCallbackAdapter(sessions)
	if err := a.Configure(cursorConfig()); err != nil {
		t.Fatalf("Configure: %v", err)
	}
	t.Cleanup(func() { _ = a.Close() })
	return a
}

func TestCursorCallback_InvokeBeforeConfigure(t *testing.T) {
	a := NewCursorCallbackAdapter(&fakeSessionSource{wildcard: newAutoAnswerSession()})
	_, err := a.Invoke(context.Background(), contracttest.NewEnvelope(cognition.RequestRelocate, "run-1"))
	if !errors.Is(err, ErrNotConfigured) {
		t.Fatalf("未 Configure 的 Invoke 必须返回 ErrNotConfigured, got %v", err)
	}
}

// 回调闭环（spec scenario「在场会话收到回调」）：Relocate 信封 → 在场会话
// 收到含 run_id/step intent/形状声明/预算的 prompt → 合法 LocatorBundle
// wire JSON → Result 过生产同款校验器且 usage/model 透传实报值。
func TestCursorCallback_RelocateRoundTrip(t *testing.T) {
	sess := newAutoAnswerSession()
	a := newConfiguredCursor(t, &fakeSessionSource{byRun: map[string]CallbackSession{"run-1": sess}})

	env := contracttest.NewEnvelope(cognition.RequestRelocate, "run-1")
	res, err := a.Invoke(context.Background(), env)
	if err != nil {
		t.Fatalf("Invoke: %v", err)
	}

	reqs := sess.Requests()
	if len(reqs) != 1 {
		t.Fatalf("在场会话应恰好收到一次回调请求，实际 %d", len(reqs))
	}
	for _, want := range []string{
		"run_id: run-1",                   // 信封 run_id 进入提问
		"click submit",                    // step intent 进入提问
		"## Return schema: LocatorBundle", // return_schema 声明
		`"locators": array of objects`,    // LocatorBundle 形状声明
		"budget_tokens: 12345",            // 预算约束进入提问
	} {
		if !strings.Contains(reqs[0].Prompt, want) {
			t.Errorf("prompt 缺少 %q:\n%s", want, reqs[0].Prompt)
		}
	}
	if reqs[0].BudgetTokens != 12345 {
		t.Errorf("CallbackRequest.BudgetTokens 应透传信封预算 12345，实际 %d", reqs[0].BudgetTokens)
	}

	if err := cognition.NewReturnValidator().Validate(cognition.SchemaLocatorBundle, res.Value); err != nil {
		t.Errorf("Result.Value 未通过生产同款校验器: %v", err)
	}
	if res.Model != fakeSessionModel {
		t.Errorf("Result.Model 应透传会话实报值 %q，实际 %q", fakeSessionModel, res.Model)
	}
	if res.Usage != fakeSessionUsage {
		t.Errorf("Result.Usage 应为归一化实报值 %+v，实际 %+v", fakeSessionUsage, res.Usage)
	}
}

// 无在场会话（spec scenario「无在场会话时结构化失败」）：nil 会话源与
// run_id 未命中都必须立即返回包装 ErrNoCallbackSession 的结构化错误。
func TestCursorCallback_NoSessionStructuredError(t *testing.T) {
	for _, tc := range []struct {
		name string
		src  CallbackSessionSource
	}{
		{"会话源未接入（nil）", nil},
		{"run_id 未命中（会话已关闭）", &fakeSessionSource{}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a := newConfiguredCursor(t, tc.src)
			start := time.Now()
			_, err := a.Invoke(context.Background(), contracttest.NewEnvelope(cognition.RequestRelocate, "run-gone"))
			if !errors.Is(err, ErrNoCallbackSession) {
				t.Fatalf("必须返回包装 ErrNoCallbackSession 的错误, got %v", err)
			}
			if !strings.Contains(err.Error(), "run-gone") {
				t.Errorf("错误信息应含 run_id 便于审计定位，实际: %v", err)
			}
			// 不阻塞不等待：等待会话在场是无界阻塞，降级归 Router。
			if elapsed := time.Since(start); elapsed > time.Second {
				t.Errorf("无会话失败应即时返回，实际耗时 %v", elapsed)
			}
		})
	}
}

// 会话在场但未声明反向能力：等价无在场会话，且不得向其发出请求。
func TestCursorCallback_SessionWithoutCallbackCapability(t *testing.T) {
	sess := newAutoAnswerSession()
	sess.supports = false
	a := newConfiguredCursor(t, &fakeSessionSource{byRun: map[string]CallbackSession{"run-1": sess}})

	_, err := a.Invoke(context.Background(), contracttest.NewEnvelope(cognition.RequestRelocate, "run-1"))
	if !errors.Is(err, ErrNoCallbackSession) {
		t.Fatalf("未声明反向能力必须按 ErrNoCallbackSession 降级, got %v", err)
	}
	if got := len(sess.Requests()); got != 0 {
		t.Errorf("未声明能力的会话不应收到任何回调请求，实际收到 %d 次", got)
	}
}

// 取消响应：fake 会话阻塞期间取消 ctx，Invoke 必须在 2s 内返回取消错误。
func TestCursorCallback_CancelUnblocks(t *testing.T) {
	sess := &fakeCallbackSession{supports: true, block: true}
	a := newConfiguredCursor(t, &fakeSessionSource{byRun: map[string]CallbackSession{"run-1": sess}})

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() {
		_, err := a.Invoke(ctx, contracttest.NewEnvelope(cognition.RequestRelocate, "run-1"))
		done <- err
	}()
	// 等 fake 真正进入 Callback 再取消，确保覆盖"进行中取消"而非入口检查。
	for i := 0; i < 400 && len(sess.Requests()) == 0; i++ {
		time.Sleep(5 * time.Millisecond)
	}
	if len(sess.Requests()) == 0 {
		t.Fatal("fake 会话未收到回调请求，用例前置失败")
	}
	cancel()

	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Errorf("取消后必须返回 context.Canceled 链上的错误, got %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("ctx 取消后 2s 内 Invoke 未返回，取消未被及时响应")
	}
}

// Callback 错误原样包装返回且不重试（重试策略归 Router 单点）。
func TestCursorCallback_CallbackErrorNoRetry(t *testing.T) {
	boom := errors.New("session transport broke")
	sess := &fakeCallbackSession{supports: true, err: boom}
	a := newConfiguredCursor(t, &fakeSessionSource{byRun: map[string]CallbackSession{"run-1": sess}})

	_, err := a.Invoke(context.Background(), contracttest.NewEnvelope(cognition.RequestRelocate, "run-1"))
	if !errors.Is(err, boom) {
		t.Fatalf("Callback 错误必须保留在错误链上, got %v", err)
	}
	if got := len(sess.Requests()); got != 1 {
		t.Errorf("适配器不得自行重试，Callback 应恰好一次，实际 %d", got)
	}
}

// 自由文本严格拒绝：解码失败返回 ErrDecode，不做启发式修补（design D6）。
func TestCursorCallback_FreeTextRejectedStrictly(t *testing.T) {
	sess := &fakeCallbackSession{
		supports: true,
		answer: func(CallbackRequest) *CallbackResponse {
			return &CallbackResponse{Text: "I think the selector is #submit", Model: fakeSessionModel}
		},
	}
	a := newConfiguredCursor(t, &fakeSessionSource{byRun: map[string]CallbackSession{"run-1": sess}})

	_, err := a.Invoke(context.Background(), contracttest.NewEnvelope(cognition.RequestRelocate, "run-1"))
	if !errors.Is(err, ErrDecode) {
		t.Fatalf("自由文本输出必须经严格解码拒绝（ErrDecode）, got %v", err)
	}
}

// 会话实报负值 usage 按缺失归零（I-4：宁可少计不可虚计/冲账）。
func TestCursorCallback_NegativeUsageNormalizedToZero(t *testing.T) {
	sess := &fakeCallbackSession{
		supports: true,
		answer: func(CallbackRequest) *CallbackResponse {
			return &CallbackResponse{
				Text:        wireAnswers[cognition.SchemaLocatorBundle],
				InputTokens: -5, OutputTokens: -1,
			}
		},
	}
	a := newConfiguredCursor(t, &fakeSessionSource{byRun: map[string]CallbackSession{"run-1": sess}})

	res, err := a.Invoke(context.Background(), contracttest.NewEnvelope(cognition.RequestRelocate, "run-1"))
	if err != nil {
		t.Fatalf("Invoke: %v", err)
	}
	if res.Usage != (cognition.TokenUsage{}) {
		t.Errorf("负值 usage 应归零，实际 %+v", res.Usage)
	}
}

// 六 request_type 闭环：每种请求经回调通道得到对应 schema 的合法返回。
func TestCursorCallback_AllRequestTypesRoundTrip(t *testing.T) {
	for _, rt := range []cognition.RequestType{
		cognition.RequestPlan,
		cognition.RequestDecideStep,
		cognition.RequestRelocate,
		cognition.RequestRepairSubflow,
		cognition.RequestValidate,
		cognition.RequestAssistCrystallize,
	} {
		t.Run(string(rt), func(t *testing.T) {
			sess := newAutoAnswerSession()
			a := newConfiguredCursor(t, &fakeSessionSource{wildcard: sess})

			env := contracttest.NewEnvelope(rt, "run-6x")
			res, err := a.Invoke(context.Background(), env)
			if err != nil {
				t.Fatalf("Invoke(%s): %v", rt, err)
			}
			if err := contracttest.CheckResult(env.ReturnSchema, res); err != nil {
				t.Errorf("返回不符合契约: %v", err)
			}
		})
	}
}

// 契约套件准入（spec「适配器准入契约测试」）：wildcard fake 会话源覆盖
// 套件的固定 runID（run-contract/run-cancel），fixture 注入本适配器的
// 合法配置。零真实网络、零 LLM。
func TestCursorCallbackAdapter_Contract(t *testing.T) {
	source := &fakeSessionSource{wildcard: newAutoAnswerSession()}
	contracttest.RunAdapterContract(t, "CursorCallback",
		func() cognition.Adapter { return NewCursorCallbackAdapter(source) },
		contracttest.WithBackendFixture(func(t *testing.T) cognition.AdapterConfig {
			return cursorConfig()
		}),
	)
}
