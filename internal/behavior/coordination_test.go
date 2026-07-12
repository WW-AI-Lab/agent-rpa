package behavior

import (
	"context"
	"testing"
	"time"

	"github.com/WW-AI-Lab/Agent-RPA/internal/interpreter"
	"github.com/WW-AI-Lab/Agent-RPA/pkg/skillpkg"
)

// capturingSource 记录 Derive 收到的身份，用于断言"派生输入只有 (profile, seed)、
// 无第二套种子/无隐藏输入"。它也模拟 fingerprint-coherence 的 DAG 派生结果注入。
type capturingSource struct {
	got   []Identity
	yield BehaviorProfile
}

func (c *capturingSource) Derive(id Identity) BehaviorProfile {
	c.got = append(c.got, id)
	return c.yield
}

// 任务 5.3 / 7.3：种子唯一来自 IdentitySpec.seed——派生输入恰为 (profile, seed)，
// 不存在与指纹面不同源的第二套随机种子（默认派生亦无时间/全局随机输入，故稳定）。
func TestSeedIsSoleDerivationInput(t *testing.T) {
	id := Identity{Profile: "mac-m4-chrome-stable", Seed: "identity-A"}
	src := &capturingSource{yield: BehaviorProfile{Hand: "right", TremorMu: 0.3, TremorSigma: 0.05, WPMMean: 60, ScrollStyle: "smooth"}}
	s := New(id, WithStyleSource(src), WithSleep(func(context.Context, time.Duration) error { return nil }))

	if len(src.got) != 1 {
		t.Fatalf("Derive 调用次数 = %d, want 1", len(src.got))
	}
	if src.got[0] != id {
		t.Fatalf("派生输入 = %+v, want 恰为 %+v（无隐藏第二套种子）", src.got[0], id)
	}
	// 默认派生的确定性（无时间/全局随机源）：同输入恒同输出。
	if (defaultStyleSource{}).Derive(id) != (defaultStyleSource{}).Derive(id) {
		t.Fatal("默认派生不确定，疑似引入了 seed 之外的输入")
	}
	_ = s
}

// 任务 5.3 / spec「可被指纹 DAG 收纳不改上层契约」：以外部 StyleSource（模拟
// fingerprint-coherence DAG 结果）为风格来源时，合成器仍满足 M1 接口签名、行为
// 契约不变——Perform 照常经契约拟人原语执行。
func TestDAGSourceDoesNotChangeContract(t *testing.T) {
	dagProfile := BehaviorProfile{Hand: "left", TremorMu: 0.4, TremorSigma: 0.08, WPMMean: 55, ScrollStyle: "flick", TypoRate: 0.03, Overshoot: 0.12}
	src := &capturingSource{yield: dagProfile}
	s := New(Identity{Profile: "p", Seed: "identity-A"},
		WithStyleSource(src),
		WithSleep(func(context.Context, time.Duration) error { return nil }))

	// 以 DAG 结果为风格来源。
	if s.Profile() != dagProfile {
		t.Fatalf("未采用注入的 DAG 风格来源: %+v", s.Profile())
	}
	// 接口签名不变——仍是 interpreter.BehaviorSynthesizer。
	var _ interpreter.BehaviorSynthesizer = s

	fc := newFakeClient()
	if err := s.Perform(context.Background(), fc, target(),
		interpreter.Action{Type: skillpkg.NodeClick}); err != nil {
		t.Fatalf("Perform 失败: %v", err)
	}
	if names := fc.callNames(); len(names) != 1 || names[0] != "HumanClick" {
		t.Fatalf("调用序列 = %v, want [HumanClick]", names)
	}
	// 采样出的 hand 来自 DAG 风格（left），证明确以 DAG 结果为准。
	if got := fc.clickReqs[0].GetBehavior().GetHand(); got != "left" {
		t.Fatalf("hand = %q, want left（以 DAG 风格为准）", got)
	}
}
