// stealth_launch.go 是 stealth-ladder-tiers 的启动接线（tasks 5.2）：把 stealth
// 选定档位的组合规则（指纹/行为强度）接到既有启动适配边界 BuildLaunchRequest，
// 使 fingerprint-coherence（已落地）派生的真实 FingerprintSpec 按档位携带——本 change
// 只"按档位选强度"，指纹/行为本体归兄弟 change（design D11）。
package transport

import (
	browsernode "github.com/WW-AI-Lab/Agent-RPA/api/proto"
	"github.com/WW-AI-Lab/Agent-RPA/internal/fingerprint"
	"github.com/WW-AI-Lab/Agent-RPA/internal/stealth"
	"github.com/WW-AI-Lab/Agent-RPA/internal/transport/core"
)

// BuildLaunchRequestForTier 据档位组合规则（stealth.ComposeFor）决定启动请求是否携带
// 真实派生指纹（tasks 5.2，gate 5.1a 已满足）：
//
//   - 指纹强度 FPNone（T0，无浏览器故无指纹面）→ 不携带 FingerprintSpec（engine 置空）；
//   - 指纹强度 FPJSSurface/FPFullCoherent（T1/T2/T3）→ 经 fingerprint.Engine 派生真实
//     FingerprintSpec 并携带（T2/T3 完整跨面自洽、T1 JS 指纹面）。
//
// 行为注入强度/路径（BehaviorPath）按 Caps 协商由 behavior-synthesis 在动作执行时经
// BehaviorParams 携带（不在 LaunchSession，见 internal/behavior），本函数只按档位定路径。
// 三切片（profile/lifecycle/pool）零改动：派生只在本适配层发生（design D2/D4）。
func BuildLaunchRequestForTier(engine *fingerprint.Engine, id core.Identity, tier core.Tier, proxy *core.ProxySpec) (*browsernode.LaunchSessionRequest, error) {
	comp := stealth.ComposeFor(tier)
	eng := engine
	if comp.Fingerprint == stealth.FPNone {
		// T0 无浏览器进程，无指纹注入面：不携带 FingerprintSpec（回退占位语义）。
		eng = nil
	}
	return BuildLaunchRequest(eng, id, tier, proxy)
}
