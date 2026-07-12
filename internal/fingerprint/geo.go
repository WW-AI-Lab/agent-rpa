package fingerprint

import "github.com/WW-AI-Lab/Agent-RPA/internal/transport/core"

// deriveGeo 派生时区/语言/navigator 地理（design D5，地理校正在派生期完成）：
//   - 无出口地理：用画像确定性基线（Identity.Geo），Source=baseline。
//   - 有出口且与基线可调和：向出口地理同步校正（复用 profile.pickGeoConsistent 已选出
//     的地理一致画像语义——此时基线本就与出口一致），Source=proxy-corrected。
//   - 有出口但不可调和（画像固定地理与出口无法在一致前提下对齐）：标注 Mismatch，交
//     Warming 自检门以 GeoMismatch 拒启（复用既有 RejectReason，不新增拒启原因）。
//     引擎 MUST NOT 产出与出口 IP 矛盾的地理指纹——保留画像真实地理并置 Mismatch，
//     由门拒启后交池换身份/换出口，绝不带矛盾上场。
//
// 校正只填出口显式声明的地理面（空字段回落基线），与 core.Geo.Consistent 的
// "空字段视为未约束" 语义对齐。
func deriveGeo(baseline core.Geo, proxyGeo *core.Geo) GeoProfile {
	if proxyGeo == nil || geoEmpty(*proxyGeo) {
		return GeoProfile{
			Timezone: baseline.Timezone,
			Language: baseline.Language,
			Country:  baseline.Country,
			Source:   GeoSourceBaseline,
			Mismatch: false,
		}
	}

	if !baseline.Consistent(*proxyGeo) {
		// 不可调和：保留画像真实地理并标注 Mismatch（不制造与出口一致的假象），
		// 交自检门以 GeoMismatch 拒启。
		return GeoProfile{
			Timezone: baseline.Timezone,
			Language: baseline.Language,
			Country:  baseline.Country,
			Source:   GeoSourceProxyCorrected,
			Mismatch: true,
		}
	}

	// 可调和：向出口地理同步校正（出口显式面覆盖基线，未声明面回落基线）。
	return GeoProfile{
		Timezone: coalesce(proxyGeo.Timezone, baseline.Timezone),
		Language: coalesce(proxyGeo.Language, baseline.Language),
		Country:  coalesce(proxyGeo.Country, baseline.Country),
		Source:   GeoSourceProxyCorrected,
		Mismatch: false,
	}
}

// geoEmpty 报告一个 Geo 是否未声明任何面（无出口约束）。
func geoEmpty(g core.Geo) bool {
	return g.Timezone == "" && g.Language == "" && g.Country == ""
}

// coalesce 返回首个非空串。
func coalesce(primary, fallback string) string {
	if primary != "" {
		return primary
	}
	return fallback
}
