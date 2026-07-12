// selector.go 实现按站点策略 + 探针选最小够用档（3.2）与整体选档消费（3.5）：
// 命中记忆直接用档跳过探针、记忆过期则重探针复核；选定档位驱动指纹/行为/代理强度
// 经既有契约携带、据 Caps 不向不支持档位派发动作。全程确定性、零 Token（I-6/I-4）。
package stealth

import (
	"context"

	"github.com/WW-AI-Lab/Agent-RPA/internal/transport/core"
)

// SelectTier 据 gate 层 + 站点策略选**最小够用档**（tier-selection「按站点策略与探针
// 选最小够用档」，蓝图 03 §2）：无需 JS→T0、①JS 指纹→T1、②TLS/网络→T2、③协议层→T2；
// 站点有声誉风险（单 IP 长跑高频）→ T3（住宅代理轮换）。MUST NOT 默认最强档。
func SelectTier(gate GateLayer, policy SitePolicy) core.Tier {
	if policy.ReputationRisk {
		// 声誉风险是独立于 gate 层的选档理由（分散单 IP 声誉累积），选 T3。
		return core.TierT3
	}
	switch gate {
	case GateNone:
		return core.TierT0
	case GateJSFingerprint:
		return core.TierT1
	case GateTLSNetwork, GateAutomationProtocol:
		return core.TierT2
	default:
		return core.TierT0
	}
}

// Plan 是一次选档的结果（tier-selection ↔ 落地/升档/记忆的交接形状）：选定档位、
// 该档的确定性组合（指纹/行为/代理强度）、是否命中记忆、命中的身份标签。
type Plan struct {
	Tier        core.Tier
	Composition Composition
	FromMemory  bool      // true=命中记忆直接用档（跳过探针）
	Identity    string    // 命中记忆时的成功身份标签（I-5：只标签、无明文）
	Gate        GateLayer // 经探针判定的 gate 层（命中记忆时为 GateNone 占位）
}

// Resolve 对一个域做整体选档（3.5，纯选档不落地，便于单测与被 Acquire 复用）：
//
//  1. 命中记忆且未过期 → 直接以记忆档位启动、跳过闸门探针（后续直接命中）；
//  2. 命中记忆但过期 → 重新运行闸门探针复核，不盲信过期档位（R1 军备竞赛）；
//  3. 无记忆 → 运行闸门探针判定 gate 层，据站点策略 + gate 选最小够用档。
//
// 选定档位后据 ComposeFor 确定性给出指纹/行为/代理强度（本 change 只选强度，本体经
// fingerprint-coherence / behavior-synthesis 携带）。全程零 LLM/Cognition 调用（I-6）。
func (s *Selector) Resolve(ctx context.Context, domain string) (Plan, error) {
	var policy SitePolicy
	if s.policy != nil {
		policy = s.policy(domain)
	}

	// 记忆命中路径：未过期直接用档跳过探针（tier-selection「命中记忆直接用档」）。
	if s.memory != nil {
		if rec, ok, err := s.memory.Lookup(ctx, domain); err == nil && ok {
			if !s.memory.Expired(ctx, domain) {
				return Plan{
					Tier:        rec.Tier,
					Composition: ComposeFor(rec.Tier),
					FromMemory:  true,
					Identity:    rec.Identity,
					Gate:        GateNone,
				}, nil
			}
			// 记忆过期：落到探针复核路径（不盲信过期档位）。
		}
	}

	// 无记忆或记忆过期：运行闸门探针判定 gate 层，选最小够用档。
	gate := GateNone
	if s.probe != nil {
		sig, err := s.probe.Run(ctx, domain)
		if err != nil {
			return Plan{}, err
		}
		gate = s.gate.Classify(sig)
	}
	tier := SelectTier(gate, policy)
	return Plan{
		Tier:        tier,
		Composition: ComposeFor(tier),
		FromMemory:  false,
		Gate:        gate,
	}, nil
}

// CanDispatch 据目标档位 Caps 报告是否可派发某动作（3.5「据 Caps 不向不支持档位派发
// 动作」）：needsJS 的动作 MUST NOT 派发给不支持 JS 执行的档（如 T0）。
func CanDispatch(t core.Tier, needsJS bool) bool {
	if needsJS && !SupportsJS(t) {
		return false
	}
	return true
}

// GuardDispatch 是 CanDispatch 的错误化封装：不可派发时返回 ErrUnsupportedAction，
// 供调用方据此改走升档或可行路径而非静默派发失败动作。
func GuardDispatch(t core.Tier, needsJS bool) error {
	if !CanDispatch(t, needsJS) {
		return ErrUnsupportedAction
	}
	return nil
}
