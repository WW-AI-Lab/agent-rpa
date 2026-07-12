package fingerprint

import (
	"fmt"
	"strings"

	"github.com/WW-AI-Lab/Agent-RPA/internal/transport/core"
)

// Criteria 是指纹自洽判据（coherence criteria，design D7）：对"探针观测到的指纹面"做
// 跨面自洽判定的确定性纯谓词，供 stealth-selfcheck 探针与 CoherenceReport.coherent 消费。
// 本 change 是该判据的唯一定义方，兑现 stealth-selfcheck「具体派生规则由 fingerprint-coherence
// 提供」的既有委托。
//
// 判据是派生规则的对偶——"什么组合算自洽"：
//   - 同一 OS 家族内 UA/UA-CH ↔ WebGL/ANGLE ↔ navigator.platform 一致（不出现
//     "Mac UA 配 Linux WebGL"这类跨面矛盾）。
//   - 若观测携带出口地理（Observed.ExitGeo），则时区/语言/国家须与出口地理一致
//     （core.Geo.Consistent 语义，空字段视为未约束）。
//
// 消费契约（映射到 core.CoherenceReport，供驱动 SelfCheck 探针填充）：
//   - 返回的 coherent → CoherenceReport.coherent；coherent=false 交自检门以 CoherenceFail 拒启。
//   - 地理不一致单独反映到 CoherenceReport.geo_consistent（交门以 GeoMismatch 拒启）——
//     故本判据的 coherent 只判"跨面 OS 家族自洽"，地理一致性以 notes 标注并由探针写入
//     geo_consistent 字段；两类冲突各走既有拒启原因，互不吞并（design D5/D7）。
//   - 返回的 notes 为非机密诊断，追加到 CoherenceReport.notes。
//
// 判据 MUST 确定性、无随机、无外部依赖。噪声面（canvas/audio）不参与判定
// （噪声是逐身份差异而非自洽项）。
func (e *Engine) Criteria(obs Observed) (coherent bool, notes []string) {
	uaFamily := familyFromUA(obs.UserAgent)
	platformFamily := familyFromNavigatorPlatform(obs.NavigatorPlatform)
	uaCHFamily := familyFromUAPlatform(obs.UAPlatform)
	webglFamily := familyFromWebGL(obs.WebGLRenderer)

	coherent = true

	// 跨面 OS 家族自洽：UA / UA-CH / navigator.platform / WebGL 必须同家族。
	// 任一面无法归类（Unknown）也视为不自洽——探针观测到不可识别的面即无法确认自洽。
	families := []struct {
		name   string
		family OSFamily
	}{
		{"ua", uaFamily},
		{"ua_platform", uaCHFamily},
		{"navigator.platform", platformFamily},
		{"webgl", webglFamily},
	}
	var reference OSFamily
	haveReference := false
	for _, f := range families {
		if f.family == "" {
			coherent = false
			notes = append(notes, fmt.Sprintf("指纹面 %s 无法归类 OS 家族（observed 不可识别）", f.name))
			continue
		}
		if !haveReference {
			reference, haveReference = f.family, true
			continue
		}
		if f.family != reference {
			coherent = false
			notes = append(notes, fmt.Sprintf("跨面 OS 家族矛盾：%s=%s 与参照 %s 不一致", f.name, f.family, reference))
		}
	}
	if coherent {
		notes = append(notes, fmt.Sprintf("跨面自洽：OS 家族=%s", reference))
	}

	// 地理一致性：仅在观测携带出口地理时核对（映射到 geo_consistent，不并入 coherent）。
	if obs.ExitGeo != nil {
		observedGeo := core.Geo{Timezone: obs.Timezone, Language: obs.Language, Country: obs.Country}
		if observedGeo.Consistent(*obs.ExitGeo) {
			notes = append(notes, "地理一致：观测时区/语言/国家与出口一致")
		} else {
			notes = append(notes, "地理不一致：观测时区/语言/国家与出口矛盾（GeoMismatch）")
		}
	}
	return coherent, notes
}

// GeoConsistent 是地理一致性核对（供探针填充 CoherenceReport.geo_consistent）。
// 观测未携带出口地理时视为无约束（一致）；携带时按 core.Geo.Consistent 判定。
// 与 Criteria 分离：跨面自洽（CoherenceFail）与地理一致（GeoMismatch）是两类拒启，
// 各走既有 RejectReason，互不吞并（design D5）。
func (e *Engine) GeoConsistent(obs Observed) bool {
	if obs.ExitGeo == nil {
		return true
	}
	observedGeo := core.Geo{Timezone: obs.Timezone, Language: obs.Language, Country: obs.Country}
	return observedGeo.Consistent(*obs.ExitGeo)
}

// familyFromUA 从 navigator.userAgent 归类 OS 家族（与 driver-cdp selfcheck 一致）。
func familyFromUA(ua string) OSFamily {
	u := strings.ToLower(ua)
	switch {
	case strings.Contains(u, "windows"):
		return FamilyWindows
	case strings.Contains(u, "mac os") || strings.Contains(u, "macintosh"):
		return FamilyMacOS
	case strings.Contains(u, "linux") || strings.Contains(u, "x11"):
		return FamilyLinux
	default:
		return ""
	}
}

// familyFromUAPlatform 从 navigator.userAgentData.platform（Sec-CH-UA-Platform）归类。
func familyFromUAPlatform(p string) OSFamily {
	switch strings.ToLower(strings.TrimSpace(p)) {
	case "macos":
		return FamilyMacOS
	case "windows":
		return FamilyWindows
	case "linux":
		return FamilyLinux
	default:
		return ""
	}
}

// familyFromNavigatorPlatform 从 navigator.platform 归类。
func familyFromNavigatorPlatform(p string) OSFamily {
	s := strings.ToLower(strings.TrimSpace(p))
	switch {
	case strings.HasPrefix(s, "mac"):
		return FamilyMacOS
	case strings.HasPrefix(s, "win"):
		return FamilyWindows
	case strings.Contains(s, "linux"):
		return FamilyLinux
	default:
		return ""
	}
}

// familyFromWebGL 从 WebGL renderer 字符串归类（与 driver-cdp selfcheck 一致）。
func familyFromWebGL(renderer string) OSFamily {
	r := strings.ToLower(renderer)
	switch {
	case strings.Contains(r, "apple") || strings.Contains(r, "metal"):
		return FamilyMacOS
	case strings.Contains(r, "direct3d") || strings.Contains(r, "d3d"):
		return FamilyWindows
	case strings.Contains(r, "mesa") || strings.Contains(r, "llvmpipe") || strings.Contains(r, "opengl"):
		return FamilyLinux
	default:
		return ""
	}
}

// ObservedFrom 从一份派生的 FingerprintSpec 构造"理想观测"（各面无失真地被探针读取）。
// 供控制面守护测试构造 Criteria 输入、与派生结果对偶校验（派生产物必自洽）。
// 驱动侧真实探针从页面读取，不经此函数。
func ObservedFrom(spec FingerprintSpec, exitGeo *core.Geo) Observed {
	return Observed{
		UserAgent:         spec.UserAgent,
		UAPlatform:        spec.ClientHints.Platform,
		NavigatorPlatform: spec.ClientHints.NavigatorPlatform,
		WebGLVendor:       spec.WebGL.UnmaskedVendor,
		WebGLRenderer:     spec.WebGL.UnmaskedRenderer,
		Timezone:          spec.Geo.Timezone,
		Language:          spec.Geo.Language,
		Country:           spec.Geo.Country,
		ExitGeo:           exitGeo,
	}
}
