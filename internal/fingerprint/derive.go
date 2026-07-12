package fingerprint

import "github.com/WW-AI-Lab/Agent-RPA/internal/transport/core"

// Derive 是引擎的公开派生入口：把身份 (profile, seed)（+ 可选出口地理）关系型派生为
// 一份完整、跨面自洽、字节级稳定的 FingerprintSpec（I-3，蓝图 03 §4）。
//
// 派生 DAG（design D2，以 OS 家族为单一派生源向各面传播）：
//
//	profile ─familyForProfile→ OSFamily ─familyTemplate→ ┬─ UA / UA-CH（家族恒定真实值）
//	                                                     ├─ WebGL/ANGLE（家族 renderer 候选，逐 seed 选型号）
//	                                                     ├─ screen/DPR、字体（家族内可信，逐 seed 变化）
//	seed ─subSeed("fingerprint")→ sub-seed ──stream(label)→ ┴─ canvas/audio 噪声（逐身份差异）
//	Identity.Geo (+ proxyGeo) ─deriveGeo→ 时区/语言/地理（基线派生 / 向出口校正）
//
// 确定性保证（I-3）：所有面从 (profile, seed)[+proxyGeo] 与内置家族基线派生，无随机源、
// 无时间源、无 I/O；同输入跨进程/跨引擎实例字节级一致；同 profile 不同 seed 得不同
// （canvas/audio/screen/字体/webgl 型号）但各自跨面自洽（OS 家族恒一致）的指纹。
//
// 输入身份非法（空 profile / 无法归属家族）返回 *DeriveError，由适配层按启动失败处理。
func (e *Engine) Derive(id core.Identity, proxyGeo *core.Geo) (FingerprintSpec, error) {
	if id.Spec.Profile == "" {
		return FingerprintSpec{}, &DeriveError{Reason: "profile 为空"}
	}
	tpl, err := e.resolveTemplate(id.Spec.Profile)
	if err != nil {
		return FingerprintSpec{}, err
	}

	// 指纹面 sub-seed 命名空间根（design D9）：所有逐 seed 派生的面从此派生，
	// 与行为面命名空间隔离——引入行为面派生不移动本包任何字节。
	root := subSeed(namespaceFingerprint, id.Spec.Seed)

	// 各面用独立 label 取流：调整/新增某一面不移动其它面的字节（字节级稳定）。
	webglStream := newStream(root, "webgl")
	screenStream := newStream(root, "screen")
	fontStream := newStream(root, "fonts")

	spec := FingerprintSpec{
		OSFamily:      tpl.family,
		UserAgent:     tpl.deriveUA(),
		ClientHints:   tpl.deriveClientHints(),
		WebGL:         tpl.deriveWebGL(webglStream),
		Canvas:        deriveCanvasNoise(root),
		Audio:         deriveAudioNoise(root),
		Screen:        tpl.deriveScreen(screenStream),
		Fonts:         tpl.deriveFonts(fontStream),
		Geo:           deriveGeo(id.Geo, proxyGeo),
		ChromeVersion: tpl.chromeVersion,
	}
	return spec, nil
}
