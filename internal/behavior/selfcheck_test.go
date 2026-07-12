package behavior

import (
	"context"
	"testing"
	"time"

	"github.com/WW-AI-Lab/Agent-RPA/internal/interpreter"
	"github.com/WW-AI-Lab/Agent-RPA/pkg/skillpkg"
)

// 任务 2.3 / 7.3：同身份风格稳定判据可断言。
func TestSelfCheckStyleStable(t *testing.T) {
	if !StyleStable(nil, Identity{Profile: "p", Seed: "identity-A"}) {
		t.Fatal("同身份派生应稳定")
	}
	s := New(Identity{Profile: "p", Seed: "identity-A"},
		WithSleep(func(context.Context, time.Duration) error { return nil }))
	// 跑几次交互后自检风格仍稳定。
	for i := 0; i < 4; i++ {
		_ = s.Perform(context.Background(), newFakeClient(), target(), interpreter.Action{Type: skillpkg.NodeClick})
	}
	rep := s.SelfCheck()
	if !rep.StyleStable {
		t.Fatalf("风格稳定判据失败: %+v", rep)
	}
}

// 任务 2.3：异身份风格有别判据可断言。
func TestSelfCheckStyleDistinguishable(t *testing.T) {
	a := Identity{Profile: "p", Seed: "identity-A"}
	b := Identity{Profile: "p", Seed: "identity-B"}
	if !StyleDistinguishable(nil, a, b) {
		t.Fatal("异身份应可区分")
	}
}

// 任务 2.3：合成动作非瞬移/人类量级判据通过（有重采样方差、无零时延）。
func TestSelfCheckHumanScaledAndResampled(t *testing.T) {
	var slept []time.Duration
	s := New(Identity{Profile: "p", Seed: "identity-A"}, WithSleep(recordSleep(&slept)))
	for i := 0; i < 16; i++ {
		if err := s.Perform(context.Background(), newFakeClient(), target(),
			interpreter.Action{Type: skillpkg.NodeClick}); err != nil {
			t.Fatalf("Perform 失败: %v", err)
		}
	}
	rep := s.SelfCheck()
	if !rep.OK() {
		t.Fatalf("行为一致性自检应通过: %+v", rep)
	}
	if !rep.HumanScaled {
		t.Errorf("人类量级判据失败: %v", rep.Notes)
	}
	if !rep.Resampled {
		t.Errorf("重采样方差判据失败: %v", rep.Notes)
	}
}

// 任务 2.3：样本不足 2 时重采样判据默认通过并记录说明。
func TestSelfCheckInsufficientSamples(t *testing.T) {
	s := New(Identity{Profile: "p", Seed: "x"},
		WithSleep(func(context.Context, time.Duration) error { return nil }))
	rep := s.SelfCheck()
	if !rep.Resampled {
		t.Fatal("零样本时重采样判据应默认通过")
	}
}
