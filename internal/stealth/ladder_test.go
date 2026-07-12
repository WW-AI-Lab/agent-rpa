package stealth

import (
	"testing"

	"github.com/WW-AI-Lab/Agent-RPA/internal/transport/core"
)

// --- 2.1 各档 Capabilities 声明 ---

// TestCapabilitiesPerTier：T0 声明无 JS/复杂交互；T1/T2/T3 声明 JS + 复杂交互；
// supported_tiers 覆盖该档实际可承载的档位（含降档兼容覆盖的更低档）。
func TestCapabilitiesPerTier(t *testing.T) {
	if CapabilitiesFor(core.TierT0).JSExecution {
		t.Fatal("T0 必须声明 js_execution=false（无浏览器进程）")
	}
	for _, tr := range []core.Tier{core.TierT1, core.TierT2, core.TierT3} {
		if !CapabilitiesFor(tr).JSExecution {
			t.Fatalf("%s 必须声明 js_execution=true", TierName(tr))
		}
	}
	// supported_tiers 覆盖：T0 只 T0；T3 覆盖四档（高档能力覆盖低档需求）。
	if got := CapabilitiesFor(core.TierT0).SupportedTiers; len(got) != 1 || got[0] != core.TierT0 {
		t.Fatalf("T0 supported_tiers = %v，期望 [T0]", got)
	}
	if got := CapabilitiesFor(core.TierT3).SupportedTiers; len(got) != 4 {
		t.Fatalf("T3 supported_tiers 应覆盖四档，实际 %v", got)
	}
}

// TestCapabilitiesTrimUnsupported：上层据 Caps 裁剪不可行档位——向 T0 派发需 JS 动作
// 被裁剪（不派发），T1+ 可派发。
func TestCapabilitiesTrimUnsupported(t *testing.T) {
	if CanDispatch(core.TierT0, true) {
		t.Fatal("T0 不支持 JS，需 JS 动作 MUST NOT 派发")
	}
	if !CanDispatch(core.TierT0, false) {
		t.Fatal("T0 应可派发不需要 JS 的动作")
	}
	for _, tr := range []core.Tier{core.TierT1, core.TierT2, core.TierT3} {
		if !CanDispatch(tr, true) {
			t.Fatalf("%s 支持 JS，需 JS 动作应可派发", TierName(tr))
		}
	}
}

// --- 2.2 档位与指纹/行为/代理组合规则 ---

// TestCompositionPerTier：T2 完整指纹 + OS 级行为；T1 JS 指纹 + CDP 路径；
// T0 无指纹面/无行为；T3 在 T2 组合上叠加代理轮换。
func TestCompositionPerTier(t *testing.T) {
	t0 := ComposeFor(core.TierT0)
	if t0.Fingerprint != FPNone || t0.Behavior != BehaviorNone || t0.ProxyRotation {
		t.Fatalf("T0 组合应无指纹面/无行为/无代理轮换，实际 %+v", t0)
	}
	t1 := ComposeFor(core.TierT1)
	if t1.Fingerprint != FPJSSurface || t1.Behavior != BehaviorCDPPath {
		t.Fatalf("T1 应为 JS 指纹 + CDP 路径行为，实际 %+v", t1)
	}
	t2 := ComposeFor(core.TierT2)
	if t2.Fingerprint != FPFullCoherent || t2.Behavior != BehaviorOSLevel || t2.ProxyRotation {
		t.Fatalf("T2 应为完整指纹 + OS 级行为、无代理轮换，实际 %+v", t2)
	}
	t3 := ComposeFor(core.TierT3)
	if t3.Fingerprint != FPFullCoherent || t3.Behavior != BehaviorOSLevel || !t3.ProxyRotation {
		t.Fatalf("T3 应在 T2 组合上叠加代理轮换，实际 %+v", t3)
	}
}

// TestCompositionDeterministic：对同一档两次求解组合规则得到一致结果（确定性映射，
// 不因调用次数/时间变化；组合本身不调用任何 LLM/Cognition——纯函数）。
func TestCompositionDeterministic(t *testing.T) {
	for _, tr := range []core.Tier{core.TierT0, core.TierT1, core.TierT2, core.TierT3} {
		if ComposeFor(tr) != ComposeFor(tr) {
			t.Fatalf("%s 组合规则非确定性", TierName(tr))
		}
	}
}

// --- 2.3 诚实的各档已知边界与不盲目对抗 ---

// TestHonestKnownLimits：反调试陷阱/硬挑战/Firefox TLS 怪癖均标为已知限制（如实对待、
// 不谎称绕过）；选档不默认最强档。
func TestHonestKnownLimits(t *testing.T) {
	for _, l := range []KnownLimit{LimitAntiDebugTrap, LimitHardChallenge, LimitFirefoxTLSQuirk} {
		if !HonorsKnownLimit(l) {
			t.Fatalf("已知限制 %s 必须被如实对待、不谎称绕过", l)
		}
	}
	if DefaultsToStrongest() {
		t.Fatal("选档 MUST NOT 默认最强档（按站点选最小够用档）")
	}
}
