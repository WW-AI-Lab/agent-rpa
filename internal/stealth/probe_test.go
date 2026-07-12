package stealth

import (
	"context"
	"testing"
)

// --- 3.1 闸门探针 gate 层分类 ---

// TestClassifyGateLayer：探针信号确定性映射到 gate 层（design D2）。
func TestClassifyGateLayer(t *testing.T) {
	c := DefaultClassifier{}
	cases := []struct {
		name string
		sig  ProbeSignal
		want GateLayer
	}{
		{"static no gate", ProbeSignal{}, GateNone},
		{"requires js", ProbeSignal{RequiresJS: true}, GateJSFingerprint},
		{"challenge page", ProbeSignal{ChallengePage: true}, GateJSFingerprint},
		{"tls network", ProbeSignal{NetworkBlock: true}, GateTLSNetwork},
		{"protocol block", ProbeSignal{ProtocolBlock: true}, GateAutomationProtocol},
		{"hard challenge as protocol", ProbeSignal{HardChallenge: true}, GateAutomationProtocol},
		// 优先级：协议层高于网络层高于 JS 层。
		{"protocol over js", ProbeSignal{RequiresJS: true, ProtocolBlock: true}, GateAutomationProtocol},
		{"network over js", ProbeSignal{RequiresJS: true, NetworkBlock: true}, GateTLSNetwork},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := c.Classify(tc.sig); got != tc.want {
				t.Fatalf("Classify(%+v)=%v，期望 %v", tc.sig, got, tc.want)
			}
		})
	}
}

// TestClassifyDeterministic：同信号连续两次判定一致（探针零 Token 确定性，spec
// 「探针零 Token 确定性」；分类器为纯函数、无外部依赖）。
func TestClassifyDeterministic(t *testing.T) {
	c := DefaultClassifier{}
	sig := ProbeSignal{RequiresJS: true, ChallengePage: true}
	if c.Classify(sig) != c.Classify(sig) {
		t.Fatal("gate 分类非确定性")
	}
}

// TestProbeRespectsBudget：探针受 ctx 时间预算约束——ctx 取消时默认探针实现应回报
// 取消错误而非阻塞（此处用 fakeProbe 注入 ctx.Err 语义，断言选档器透传取消）。
func TestProbeRespectsBudget(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	// fakeProbe 返回 ctx 错误模拟预算耗尽。
	p := &fakeProbe{err: context.Canceled}
	sel := NewSelector(nil, WithProbe(p))
	if _, err := sel.Resolve(ctx, "d.example"); err == nil {
		t.Fatal("探针预算耗尽/取消时 Resolve 应回报错误")
	}
}
