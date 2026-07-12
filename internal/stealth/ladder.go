// ladder.go 拥有 stealth-ladder 的静态档位语义（capability `stealth-ladder`）：
//   - 各档 Capabilities 声明（2.1）；
//   - 档位与指纹/行为强度、地理/代理的组合规则（2.2，本 change 只选强度、本体归
//     fingerprint-coherence / behavior-synthesis）；
//   - 诚实的各档已知边界与不盲目对抗（2.3）。
package stealth

import "github.com/WW-AI-Lab/Agent-RPA/internal/transport/core"

// ---------------------------------------------------------------------------
// 2.1 各档 Capabilities 声明
// ---------------------------------------------------------------------------

// CapabilitiesFor 返回某档驱动应声明的 Caps（供上层选档/降档判定，蓝图 04 §4）：
//   - T0（curl_cffi/tls-client，无浏览器进程）：js_execution=false、无复杂交互；
//   - T1/T2/T3（真实浏览器）：js_execution=true，支持复杂交互。
//
// SupportedTiers 覆盖该档实际可承载的档位（含其降档兼容可覆盖的更低档：高档能力
// 覆盖低档需求，与 Tier.Compatible 降档兼容一致，供上层裁剪不可行档位）。
// 这是控制面的档位能力真源；真实驱动的 Capabilities() 必须与之一致（契约测试守护）。
func CapabilitiesFor(t core.Tier) core.Caps {
	switch t {
	case core.TierT0:
		// T0 无浏览器进程：不执行 JS、不做复杂交互，只做 Chrome 形状 TLS+H2 抓取。
		return core.Caps{SupportedTiers: []core.Tier{core.TierT0}, JSExecution: false}
	case core.TierT1:
		return core.Caps{SupportedTiers: []core.Tier{core.TierT0, core.TierT1}, JSExecution: true}
	case core.TierT2:
		return core.Caps{SupportedTiers: []core.Tier{core.TierT0, core.TierT1, core.TierT2}, JSExecution: true}
	case core.TierT3:
		return core.Caps{SupportedTiers: []core.Tier{core.TierT0, core.TierT1, core.TierT2, core.TierT3}, JSExecution: true}
	default:
		return core.Caps{}
	}
}

// SupportsJS 报告某档是否支持 JS 执行（据 CapabilitiesFor 派生，供选档"无 JS→T0"
// 与"不向 T0 派发需 JS 动作"判定）。
func SupportsJS(t core.Tier) bool { return CapabilitiesFor(t).JSExecution }

// ---------------------------------------------------------------------------
// 2.2 档位与指纹/行为强度、地理/代理的组合规则
// ---------------------------------------------------------------------------

// FingerprintStrength 是档位决定的指纹面强度（本 change 只"选强度"，指纹本体与派生
// 归 fingerprint-coherence，经 LaunchSessionRequest.FingerprintSpec 携带）。
type FingerprintStrength int

const (
	// FPNone：无浏览器故无指纹面（T0）。
	FPNone FingerprintStrength = iota
	// FPJSSurface：JS 指纹面（T1，Patchright 过①层）。
	FPJSSurface
	// FPFullCoherent：完整跨面自洽指纹（T2/T3，经 fingerprint-coherence 的 FingerprintSpec）。
	FPFullCoherent
)

// BehaviorPath 是档位决定的行为注入路径（本 change 只"选路径/强度"，行为本体与采样
// 归 behavior-synthesis，按 Caps 协商）。
type BehaviorPath int

const (
	// BehaviorNone：无行为注入（T0 无浏览器交互面）。
	BehaviorNone BehaviorPath = iota
	// BehaviorCDPPath：经 CDP/patchright 路径注入（T1，无 OS 级注入能力时诚实降级）。
	BehaviorCDPPath
	// BehaviorOSLevel：OS 级注入（T2/T3）。
	BehaviorOSLevel
)

// Composition 是一档的确定性组合规则解（design D11）：指纹强度 + 行为注入路径 +
// 是否启用代理轮换。它是"档位→强度"的纯映射，MUST NOT 调用任何 LLM/Cognition（零 Token）。
type Composition struct {
	Fingerprint   FingerprintStrength
	Behavior      BehaviorPath
	ProxyRotation bool // T3：住宅身份/代理轮换池
}

// ComposeFor 给出某档的确定性组合（蓝图 03 §2/§4/§5，守 I-6）：
//   - T0：无指纹面、无行为注入、无代理轮换；
//   - T1：JS 指纹面 + CDP 路径行为注入；
//   - T2：完整跨面自洽指纹 + OS 级行为注入；
//   - T3：在 T2 组合上叠加代理轮换。
//
// 组合为纯函数：同一档恒得同一组合（确定性），不因身份/时间变化——身份差异体现在
// fingerprint-coherence/behavior-synthesis 的逐 seed 派生，不在本组合规则。
func ComposeFor(t core.Tier) Composition {
	switch t {
	case core.TierT0:
		return Composition{Fingerprint: FPNone, Behavior: BehaviorNone, ProxyRotation: false}
	case core.TierT1:
		return Composition{Fingerprint: FPJSSurface, Behavior: BehaviorCDPPath, ProxyRotation: false}
	case core.TierT2:
		return Composition{Fingerprint: FPFullCoherent, Behavior: BehaviorOSLevel, ProxyRotation: false}
	case core.TierT3:
		return Composition{Fingerprint: FPFullCoherent, Behavior: BehaviorOSLevel, ProxyRotation: true}
	default:
		return Composition{}
	}
}

// ---------------------------------------------------------------------------
// 2.3 诚实的各档已知边界与不盲目对抗
// ---------------------------------------------------------------------------

// KnownLimit 是阶梯诚实标注的已知无法可靠绕过项（蓝图 03 §8，对应 SC4 责任使用）。
// 本 change MUST NOT 承诺"万能绕过"：命中这些边界时如实标注、不谎称通过。
type KnownLimit string

const (
	// LimitAntiDebugTrap：反调试陷阱（incolumitas / are_you_a_bot 类）——标为已知限制，
	// 必要时 T0 旁路或人工，MUST NOT 声称通过。
	LimitAntiDebugTrap KnownLimit = "anti-debug-trap"
	// LimitHardChallenge：图形/音频验证码、风控人机等硬挑战——MUST NOT 盲目自动对抗，
	// 经 onEscalation 升级人工。
	LimitHardChallenge KnownLimit = "hard-challenge"
	// LimitFirefoxTLSQuirk：Firefox 系（camoufox）在个别 CDN 的 TLS 怪癖——意味着
	// MUST NOT 默认最强档，按站点选档。
	LimitFirefoxTLSQuirk KnownLimit = "firefox-tls-quirk"
)

// HonorsKnownLimit 报告某已知限制是否"如实对待而非谎称绕过"。阶梯对全部已知边界
// 恒返回 true（诚实标注是不可违背的责任约束），作为可断言的诚实边界谓词。
func HonorsKnownLimit(l KnownLimit) bool {
	switch l {
	case LimitAntiDebugTrap, LimitHardChallenge, LimitFirefoxTLSQuirk:
		return true
	default:
		return false
	}
}

// DefaultsToStrongest 报告选档是否默认最强档。阶梯恒返回 false：不默认最强档
// （T2/T3 更贵且个别站点反被拦，"没有免费的最强"），交 tier-selection 选最小够用档
// （stealth-ladder「不默认最强档按站点选档」）。作为可断言的诚实边界谓词。
func DefaultsToStrongest() bool { return false }
