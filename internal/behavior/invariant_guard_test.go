// invariant_guard_test.go 集中 behavior 包的不变量守护（控制面半边）：
//   - I-2（任务 7.2）：同 (身份, 档位, 目标) 两次执行的采样非逐帧相同（含跨实例、
//     模拟自愈重试）；发往契约的 BehaviorParams 只含采样约束、无轨迹/时序字段。
//   - I-4（任务 7.4）：无任何 Cognition/Vault/LLM 装配时合成照常（I-6 行为半边）；
//     合成本身不触碰 token（token_cost 归解释器 RunContext，0 Token 断言在集成层）。
//   - I-5（任务 7.5）：secret_ref 键入——控制面只传 %vault:...% 占位，明文不进
//     采样观测/最近采样序列/跨边界消息。
package behavior

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/WW-AI-Lab/Agent-RPA/internal/interpreter"
	"github.com/WW-AI-Lab/Agent-RPA/pkg/skillpkg"
)

func nopSleep(context.Context, time.Duration) error { return nil }

// I-2：同身份两个实例（模拟两次回放/首次+自愈重试）对同一动作的采样非逐帧相同。
func TestI2ResampledAcrossExecutions(t *testing.T) {
	id := Identity{Profile: "p", Seed: "identity-A"}
	run := func() []SampledBehavior {
		s := New(id, WithSleep(nopSleep))
		for i := 0; i < 8; i++ {
			_ = s.Perform(context.Background(), newFakeClient(), target(),
				interpreter.Action{Type: skillpkg.NodeClick})
		}
		return s.SampledBehaviors()
	}
	a, b := run(), run()
	identical := true
	for i := range a {
		if a[i].Tremor != b[i].Tremor || a[i].WPM != b[i].WPM {
			identical = false
			break
		}
	}
	if identical {
		t.Fatal("两次执行采样逐帧相同，违反 I-2（重采样非复刻）")
	}
	// 身份特征（hand/scroll_style）两次一致（同身份稳定，I-3 正向价值）。
	if a[0].Hand != b[0].Hand || a[0].ScrollStyle != b[0].ScrollStyle {
		t.Fatal("同身份 hand/scroll_style 不稳定")
	}
}

// I-2：自愈重试路径经本合成器重采样（contractRetrier 消费同一 BehaviorSynthesizer，
// 此处以"同一 synth 连续两次 Perform"模拟首次尝试 + 修复后重试，断言非复刻）。
func TestI2SelfHealRetryResamples(t *testing.T) {
	s := New(Identity{Profile: "p", Seed: "identity-A"}, WithSleep(nopSleep))
	fc := newFakeClient()
	act := interpreter.Action{Type: skillpkg.NodeClick}
	_ = s.Perform(context.Background(), fc, target(), act) // 首次
	_ = s.Perform(context.Background(), fc, target(), act) // 修复后重试
	sb := s.SampledBehaviors()
	if len(sb) != 2 {
		t.Fatalf("采样数 = %d, want 2", len(sb))
	}
	if sb[0].Tremor == sb[1].Tremor && sb[0].WPM == sb[1].WPM {
		t.Fatal("重试与首次采样逐帧相同，违反 I-2")
	}
}

// I-4/I-6：不装配任何 Cognition/Vault/LLM，合成照常完成（行为半边）。
func TestI4SynthesisNeedsNoAgent(t *testing.T) {
	s := New(Identity{Profile: "p", Seed: "x"}, WithSleep(nopSleep))
	fc := newFakeClient()
	for _, act := range []interpreter.Action{
		{Type: skillpkg.NodeClick},
		{Type: skillpkg.NodeTypeText, Text: "hello"},
		{Type: skillpkg.NodeScroll},
	} {
		if err := s.Perform(context.Background(), fc, target(), act); err != nil {
			t.Fatalf("无 Agent 装配时合成失败: %v", err)
		}
	}
	if names := fc.callNames(); len(names) != 3 {
		t.Fatalf("调用序列 = %v, want 3 次拟人原语", names)
	}
}

// I-5：secret_ref 键入——控制面只传占位，明文不进任何采样观测或跨边界消息。
func TestI5SecretPlaintextNeverLeaks(t *testing.T) {
	const plaintext = "sup3r-s3cr3t-value"
	const ref = "%vault:login/password%"
	s := New(Identity{Profile: "p", Seed: "identity-A"}, WithSleep(nopSleep))
	fc := newFakeClient()
	if err := s.Perform(context.Background(), fc, target(),
		interpreter.Action{Type: skillpkg.NodeTypeText, SecretRef: ref}); err != nil {
		t.Fatalf("Perform 失败: %v", err)
	}

	// 跨边界消息只见占位、无明文。
	req := fc.typeReqs[0]
	if req.GetSecretRef() != ref {
		t.Fatalf("secret_ref = %q, want %q", req.GetSecretRef(), ref)
	}
	if req.GetText() != "" {
		t.Fatal("secret 分支不应携带明文 Text")
	}

	// 采样观测序列不含明文（其字段本就无文本；防御性断言其字符串化无明文）。
	for _, sb := range s.SampledBehaviors() {
		blob := fmt.Sprintf("%+v", sb)
		if strings.Contains(blob, plaintext) {
			t.Fatalf("采样观测泄漏明文: %s", blob)
		}
	}
}

// I-2 契约红线：发往契约的 BehaviorParams 只设四个采样约束，绝无其它字段被赋值
// （类型层面即无轨迹/时序字段；此处运行时确认只有采样约束被 set）。
func TestBehaviorParamsCarryOnlySamplingConstraints(t *testing.T) {
	s := New(Identity{Profile: "p", Seed: "identity-A"}, WithSleep(nopSleep))
	fc := newFakeClient()
	_ = s.Perform(context.Background(), fc, target(), interpreter.Action{Type: skillpkg.NodeScroll})
	b := fc.scrollReqs[0].GetBehavior()
	if b.Hand == nil || b.Tremor == nil || b.Wpm == nil || b.ScrollStyle == nil {
		t.Fatalf("采样约束不完整: %+v", b)
	}
	// proto BehaviorParams 只有 hand/tremor/wpm/scroll_style 四字段——反射式确认
	// 字符串化仅含这些键，无 trajectory/frame/timing 类字段。
	blob := fmt.Sprintf("%+v", b)
	for _, forbidden := range []string{"trajector", "frame", "timing", "path", "dt_ms"} {
		if strings.Contains(strings.ToLower(blob), forbidden) {
			t.Fatalf("BehaviorParams 疑似含轨迹/时序字段 %q: %s", forbidden, blob)
		}
	}
}
