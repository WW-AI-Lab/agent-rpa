package transport

import (
	browsernode "github.com/WW-AI-Lab/Agent-RPA/api/proto"
	"github.com/WW-AI-Lab/Agent-RPA/internal/fingerprint"
	"github.com/WW-AI-Lab/Agent-RPA/internal/transport/core"
)

// BuildLaunchRequest 是启动适配边界的 proto 翻译点（design「谁在何时派生」/「Boundaries
// and Ownership」）：把领域 Identity + Tier + 可选 ProxySpec 翻译为
// browsernode.LaunchSessionRequest，并在派生引擎非 nil 时调用 fingerprint.Derive 填充
// fingerprint 字段。这是"控制面单一派生"的落点——驱动只做注入不做派生（design D2/D3）。
//
// 复用与零改动（design D4）：profile/lifecycle/pool 三切片继续操作领域类型、零改动；
// 派生只在本适配层发生。冷启动（Launch）与崩溃恢复重建（Recover）都以同一 Identity 经
// 此点，故两条路径派生结果字节级一致（恢复不产生不同指纹，声誉连续）。
//
// 回滚路径（Migration Plan）：engine 为 nil 时不填充 fingerprint——请求退回既有语义，
// 驱动回退占位画像。派生失败（输入身份非法）返回错误，由调用方按启动失败处理。
func BuildLaunchRequest(engine *fingerprint.Engine, id core.Identity, tier core.Tier, proxy *core.ProxySpec) (*browsernode.LaunchSessionRequest, error) {
	req := &browsernode.LaunchSessionRequest{
		Identity: &browsernode.IdentitySpec{Profile: id.Spec.Profile, Seed: id.Spec.Seed},
		Tier:     toProtoTier(tier),
		Proxy:    toProtoProxy(proxy),
	}
	if engine == nil {
		return req, nil
	}

	var proxyGeo *core.Geo
	if proxy != nil && !geoEmpty(proxy.Geo) {
		g := proxy.Geo
		proxyGeo = &g
	}
	fp, err := engine.Derive(id, proxyGeo)
	if err != nil {
		return nil, err
	}
	req.Fingerprint = ToProtoFingerprint(fp)
	return req, nil
}

// geoEmpty 报告出口地理是否未声明任何面（无地理约束）。
func geoEmpty(g core.Geo) bool {
	return g.Timezone == "" && g.Language == "" && g.Country == ""
}

// toProtoTier 把领域 Tier 映射到 proto 枚举（领域↔proto 适配集中在适配层，守 I-1）。
func toProtoTier(t core.Tier) browsernode.Tier {
	switch t {
	case core.TierT0:
		return browsernode.Tier_TIER_T0
	case core.TierT1:
		return browsernode.Tier_TIER_T1
	case core.TierT2:
		return browsernode.Tier_TIER_T2
	case core.TierT3:
		return browsernode.Tier_TIER_T3
	default:
		return browsernode.Tier_TIER_UNSPECIFIED
	}
}

// toProtoProxy 把领域 ProxySpec 映射到 proto。Geo 是领域侧自检约束、不进契约
// （proto ProxySpec 无 geo 字段）；凭据只经 %vault:...% 引用，不入 URL 明文（I-5）。
func toProtoProxy(p *core.ProxySpec) *browsernode.ProxySpec {
	if p == nil {
		return nil
	}
	return &browsernode.ProxySpec{
		Url:                 p.URL,
		CredentialSecretRef: p.CredentialSecretRef,
	}
}
