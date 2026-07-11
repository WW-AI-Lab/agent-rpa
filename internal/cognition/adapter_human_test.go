package cognition

import (
	"context"
	"testing"
	"time"
)

func humanTestEnvelope() *Envelope {
	return &Envelope{
		RequestType:  RequestRelocate,
		RunID:        "run-42",
		SkillRef:     "skill://demo@v1",
		Step:         &StepRef{Idx: 3, Intent: "点击提交按钮"},
		ReturnSchema: SchemaLocatorBundle,
		Relocate:     &RelocateInput{StepIntent: "点击提交按钮"},
	}
}

// TestHumanEscalationInvoke：升级事件字段齐备且返回标记 needs-human、零 token。
func TestHumanEscalationInvoke(t *testing.T) {
	var recorded []EscalationEvent
	a := NewHumanEscalationAdapter(func(ev EscalationEvent) { recorded = append(recorded, ev) })

	before := time.Now()
	res, err := a.Invoke(context.Background(), humanTestEnvelope())
	if err != nil {
		t.Fatalf("Invoke 失败: %v", err)
	}
	if !res.NeedsHuman {
		t.Error("结果未标记 NeedsHuman")
	}
	if res.Usage.Total() != 0 {
		t.Errorf("兜底适配器必须零 token，got %d", res.Usage.Total())
	}
	if res.Model != "" {
		t.Errorf("人工升级不应报告模型，got %q", res.Model)
	}
	ev := res.Escalation
	if ev == nil {
		t.Fatal("缺少升级事件")
	}
	if ev.RunID != "run-42" {
		t.Errorf("RunID 不匹配: %q", ev.RunID)
	}
	if ev.RequestType != RequestRelocate {
		t.Errorf("RequestType 不匹配: %q", ev.RequestType)
	}
	if ev.Reason == "" {
		t.Error("Reason 为空")
	}
	if ev.ContextRef != "skill://demo@v1#step-3" {
		t.Errorf("ContextRef 未引用失败上下文: %q", ev.ContextRef)
	}
	if ev.At.Before(before) || ev.At.After(time.Now()) {
		t.Errorf("At 时间戳异常: %v", ev.At)
	}
	if len(recorded) != 1 || recorded[0].RunID != "run-42" {
		t.Errorf("记录钩子未收到升级事件: %+v", recorded)
	}
}

// TestHumanEscalationNilHook：无记录钩子时 Invoke 必须 nil 安全。
func TestHumanEscalationNilHook(t *testing.T) {
	a := NewHumanEscalationAdapter()
	res, err := a.Invoke(context.Background(), humanTestEnvelope())
	if err != nil || res == nil || !res.NeedsHuman {
		t.Fatalf("nil 钩子下 Invoke 异常: res=%+v err=%v", res, err)
	}
}

// TestHumanEscalationContextCanceled：已取消的 ctx 被尊重，不阻塞。
func TestHumanEscalationContextCanceled(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	a := NewHumanEscalationAdapter()
	done := make(chan struct{})
	var res *Result
	var err error
	go func() {
		res, err = a.Invoke(ctx, humanTestEnvelope())
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("Invoke 在已取消的 ctx 下阻塞")
	}
	if err == nil && (res == nil || !res.NeedsHuman) {
		t.Errorf("取消后应返回取消错误或有效 needs-human 结果: res=%+v err=%v", res, err)
	}
}

// TestHumanEscalationLifecycle：Configure 接受任意配置、Probe 恒成功、
// Capabilities 全 false、Close 幂等。
func TestHumanEscalationLifecycle(t *testing.T) {
	a := NewHumanEscalationAdapter()
	if err := a.Configure(AdapterConfig{Name: "human", Type: AdapterCLI, Params: map[string]string{"whatever": "x"}}); err != nil {
		t.Errorf("Configure 不应报错: %v", err)
	}
	if err := a.Probe(context.Background()); err != nil {
		t.Errorf("Probe 应恒成功: %v", err)
	}
	if caps := a.Capabilities(); caps != (AgentCaps{}) {
		t.Errorf("Capabilities 应全 false: %+v", caps)
	}
	if err := a.Close(); err != nil {
		t.Errorf("Close 首次调用报错: %v", err)
	}
	if err := a.Close(); err != nil {
		t.Errorf("Close 重复调用报错（非幂等）: %v", err)
	}
}
