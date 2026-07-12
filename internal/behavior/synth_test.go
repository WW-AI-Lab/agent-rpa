package behavior

import (
	"context"
	"testing"
	"time"

	"github.com/WW-AI-Lab/Agent-RPA/internal/interpreter"
	"github.com/WW-AI-Lab/Agent-RPA/pkg/skillpkg"
)

// recordSleep 是记录停顿时长而不真睡的 sleep 注入。
func recordSleep(out *[]time.Duration) func(context.Context, time.Duration) error {
	return func(_ context.Context, d time.Duration) error {
		*out = append(*out, d)
		return nil
	}
}

func newTestSynth(t *testing.T, seed string) *Synthesizer {
	t.Helper()
	return New(Identity{Profile: "p", Seed: seed},
		WithRandSeed(1),
		WithSleep(func(context.Context, time.Duration) error { return nil }),
	)
}

func target() interpreter.Target {
	return interpreter.Target{Session: testSession(), Page: testPage(), Element: testElement()}
}

// 任务 2.1：三类原语分派正确。
func TestPerformDispatch(t *testing.T) {
	cases := []struct {
		name string
		act  interpreter.Action
		want string
	}{
		{"click", interpreter.Action{Type: skillpkg.NodeClick}, "HumanClick"},
		{"select", interpreter.Action{Type: skillpkg.NodeSelect, Option: "opt"}, "HumanClick"},
		{"type", interpreter.Action{Type: skillpkg.NodeTypeText, Text: "hi"}, "HumanType"},
		{"scroll", interpreter.Action{Type: skillpkg.NodeScroll}, "HumanScroll"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			fc := newFakeClient()
			s := newTestSynth(t, "identity-A")
			if err := s.Perform(context.Background(), fc, target(), tc.act); err != nil {
				t.Fatalf("Perform 失败: %v", err)
			}
			calls := fc.callNames()
			if len(calls) != 1 || calls[0] != tc.want {
				t.Fatalf("调用序列 = %v, want [%s]", calls, tc.want)
			}
		})
	}
}

// 任务 2.1：非交互原语拒绝执行（诚实报错）。
func TestPerformRejectsNonInteractive(t *testing.T) {
	s := newTestSynth(t, "id")
	err := s.Perform(context.Background(), newFakeClient(), target(),
		interpreter.Action{Type: skillpkg.NodeExtract})
	if err == nil {
		t.Fatal("非交互原语应报错")
	}
}

// 任务 2.1 / 7.5：secret_ref 分支走契约 oneof，明文不设 Text。
func TestPerformSecretRefUsesOneof(t *testing.T) {
	fc := newFakeClient()
	s := newTestSynth(t, "id")
	const ref = "%vault:login/password%"
	err := s.Perform(context.Background(), fc, target(),
		interpreter.Action{Type: skillpkg.NodeTypeText, SecretRef: ref})
	if err != nil {
		t.Fatalf("Perform 失败: %v", err)
	}
	if len(fc.typeReqs) != 1 {
		t.Fatalf("HumanType 请求数 = %d, want 1", len(fc.typeReqs))
	}
	req := fc.typeReqs[0]
	if got := req.GetSecretRef(); got != ref {
		t.Fatalf("secret_ref = %q, want %q", got, ref)
	}
	if req.GetText() != "" {
		t.Fatalf("secret 分支不应设置明文 Text，got %q", req.GetText())
	}
}

// 任务 2.1 / 7.1：发往契约的 BehaviorParams 只含采样约束（hand/tremor/wpm/scroll_style），
// 无任何轨迹/时序字段（类型层面即无，此处断言只设了四个采样约束字段且非空）。
func TestPerformBehaviorParamsOnlySamplingConstraints(t *testing.T) {
	fc := newFakeClient()
	s := newTestSynth(t, "identity-A")
	if err := s.Perform(context.Background(), fc, target(),
		interpreter.Action{Type: skillpkg.NodeClick}); err != nil {
		t.Fatalf("Perform 失败: %v", err)
	}
	b := fc.clickReqs[0].GetBehavior()
	if b == nil {
		t.Fatal("BehaviorParams 为 nil")
	}
	if b.Hand == nil || b.Tremor == nil || b.Wpm == nil || b.ScrollStyle == nil {
		t.Fatalf("BehaviorParams 采样约束不完整: %+v", b)
	}
	// 采样约束落人类量级。
	if *b.Tremor <= 0 || *b.Tremor > tremorHumanMax {
		t.Errorf("tremor=%v 越界", *b.Tremor)
	}
}

// 任务 2.2：高重要性档位 dwell 统计上显著长于普通档位。
func TestDwellHighLongerThanNormal(t *testing.T) {
	var normal, high []time.Duration
	sn := New(Identity{Profile: "p", Seed: "identity-A"}, WithRandSeed(7), WithSleep(recordSleep(&normal)))
	sh := New(Identity{Profile: "p", Seed: "identity-A"}, WithRandSeed(7), WithSleep(recordSleep(&high)))
	const n = 200
	for i := 0; i < n; i++ {
		_ = sn.Perform(context.Background(), newFakeClient(), target(), interpreter.Action{Type: skillpkg.NodeClick})
		_ = sh.Perform(context.Background(), newFakeClient(), target(),
			interpreter.Action{Type: skillpkg.NodeClick, Hint: &skillpkg.BehaviorHint{Importance: "high"}})
	}
	var sumN, sumH time.Duration
	for _, d := range normal {
		sumN += d
	}
	for _, d := range high {
		sumH += d
	}
	if sumH <= sumN {
		t.Fatalf("高重要性 dwell 未更长：high 总和 %v ≤ normal 总和 %v", sumH, sumN)
	}
}

// 任务 2.2：两次同动作 dwell 不同（每次重采样）；且 dwell 不进 BehaviorParams。
func TestDwellResampledAndNotInParams(t *testing.T) {
	var slept []time.Duration
	s := New(Identity{Profile: "p", Seed: "identity-A"}, WithSleep(recordSleep(&slept)))
	fc := newFakeClient()
	for i := 0; i < 5; i++ {
		if err := s.Perform(context.Background(), fc, target(),
			interpreter.Action{Type: skillpkg.NodeClick, Hint: &skillpkg.BehaviorHint{Importance: "high"}}); err != nil {
			t.Fatalf("Perform 失败: %v", err)
		}
	}
	dw := s.Dwells()
	if len(dw) != 5 {
		t.Fatalf("dwell 记录数 = %d, want 5", len(dw))
	}
	allSame := true
	for _, d := range dw[1:] {
		if d != dw[0] {
			allSame = false
			break
		}
	}
	if allSame {
		t.Fatal("dwell 每次相同，未重采样")
	}
	// dwell 是控制面停顿，不进契约——BehaviorParams 字段集只有四个采样约束。
	b := fc.clickReqs[0].GetBehavior()
	if b.GetHand() == "" || b.Tremor == nil || b.Wpm == nil || b.GetScrollStyle() == "" {
		t.Fatalf("BehaviorParams 字段异常: %+v", b)
	}
}
