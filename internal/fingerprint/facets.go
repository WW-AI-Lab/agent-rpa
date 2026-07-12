package fingerprint

import (
	"fmt"
	"strings"
)

// familyTemplate 是一个 OS 家族的版本化画像基线（真实即最优，design D6）：家族面
// （UA/UA-CH 平台、WebGL/ANGLE、navigator.platform）的固定真实值 + 逐 seed 可在家族内
// 选取的可信候选（screen/DPR/字体、WebGL renderer 型号）。它是各指纹面派生的单一
// 家族源——各面从 template + sub-seed 派生，绝不逐面独立取值（守 I-3 跨面自洽）。
//
// 版本基线锚定 catalog（design 风险项「字节级稳定 vs Chrome 漂移」）：Chrome 升级作为
// 目录版本更新（改 template），旧身份指纹保持稳定直至显式迁移。
type familyTemplate struct {
	family          OSFamily
	chromeMajor     string
	chromeVersion   string // 完整版本（UA 与 fullVersionList 同源）
	platformVersion string // Sec-CH-UA-Platform-Version
	arch            string // Sec-CH-UA-Arch
	bitness         string // Sec-CH-UA-Bitness
	uaPlatform      string // Sec-CH-UA-Platform（如 "macOS"）
	navPlatform     string // navigator.platform（如 "MacIntel"）
	uaOSToken       string // UA 字符串中的 OS 记号（如 "Macintosh; Intel Mac OS X 10_15_7"）

	webgl   []WebGLParams  // 家族内可信 renderer 候选（逐 seed 选取，家族恒定）
	screens []ScreenParams // 家族内可信 screen/DPR 候选
	fontSet []string       // 家族典型字体全集（逐 seed 取子集）
}

// builtinTemplates 是内置家族画像目录（版本化基线）。取值为各家族的真实典型值，
// 供派生锚定"真实即最优"。以家族字符串为键，经 familyForProfile 从 profile 名归属。
func builtinTemplates() map[string]familyTemplate {
	return map[string]familyTemplate{
		string(FamilyMacOS): {
			family:          FamilyMacOS,
			chromeMajor:     "126",
			chromeVersion:   "126.0.6478.127",
			platformVersion: "14.5.0",
			arch:            "arm",
			bitness:         "64",
			uaPlatform:      "macOS",
			navPlatform:     "MacIntel",
			uaOSToken:       "Macintosh; Intel Mac OS X 10_15_7",
			webgl: []WebGLParams{
				{
					Vendor: "Google Inc. (Apple)", Renderer: "ANGLE (Apple, ANGLE Metal Renderer: Apple M1, Unspecified Version)",
					UnmaskedVendor: "Google Inc. (Apple)", UnmaskedRenderer: "ANGLE (Apple, ANGLE Metal Renderer: Apple M1, Unspecified Version)",
				},
				{
					Vendor: "Google Inc. (Apple)", Renderer: "ANGLE (Apple, ANGLE Metal Renderer: Apple M2, Unspecified Version)",
					UnmaskedVendor: "Google Inc. (Apple)", UnmaskedRenderer: "ANGLE (Apple, ANGLE Metal Renderer: Apple M2, Unspecified Version)",
				},
				{
					Vendor: "Google Inc. (Apple)", Renderer: "ANGLE (Apple, ANGLE Metal Renderer: Apple M3, Unspecified Version)",
					UnmaskedVendor: "Google Inc. (Apple)", UnmaskedRenderer: "ANGLE (Apple, ANGLE Metal Renderer: Apple M3, Unspecified Version)",
				},
			},
			screens: []ScreenParams{
				{Width: 2560, Height: 1440, AvailWidth: 2560, AvailHeight: 1415, ColorDepth: 30, DevicePixelRatio: 2},
				{Width: 1920, Height: 1200, AvailWidth: 1920, AvailHeight: 1175, ColorDepth: 30, DevicePixelRatio: 2},
				{Width: 1512, Height: 982, AvailWidth: 1512, AvailHeight: 944, ColorDepth: 30, DevicePixelRatio: 2},
			},
			fontSet: []string{
				"Helvetica Neue", "Helvetica", "Arial", "Times New Roman", "Georgia",
				"Menlo", "Monaco", "Courier New", "Verdana", "Trebuchet MS",
				"Apple Color Emoji", "San Francisco",
			},
		},
		string(FamilyWindows): {
			family:          FamilyWindows,
			chromeMajor:     "126",
			chromeVersion:   "126.0.6478.127",
			platformVersion: "15.0.0",
			arch:            "x86",
			bitness:         "64",
			uaPlatform:      "Windows",
			navPlatform:     "Win32",
			uaOSToken:       "Windows NT 10.0; Win64; x64",
			webgl: []WebGLParams{
				{
					Vendor: "Google Inc. (Intel)", Renderer: "ANGLE (Intel, Intel(R) UHD Graphics 630 Direct3D11 vs_5_0 ps_5_0, D3D11)",
					UnmaskedVendor: "Google Inc. (Intel)", UnmaskedRenderer: "ANGLE (Intel, Intel(R) UHD Graphics 630 Direct3D11 vs_5_0 ps_5_0, D3D11)",
				},
				{
					Vendor: "Google Inc. (NVIDIA)", Renderer: "ANGLE (NVIDIA, NVIDIA GeForce RTX 3060 Direct3D11 vs_5_0 ps_5_0, D3D11)",
					UnmaskedVendor: "Google Inc. (NVIDIA)", UnmaskedRenderer: "ANGLE (NVIDIA, NVIDIA GeForce RTX 3060 Direct3D11 vs_5_0 ps_5_0, D3D11)",
				},
			},
			screens: []ScreenParams{
				{Width: 1920, Height: 1080, AvailWidth: 1920, AvailHeight: 1040, ColorDepth: 24, DevicePixelRatio: 1},
				{Width: 2560, Height: 1440, AvailWidth: 2560, AvailHeight: 1400, ColorDepth: 24, DevicePixelRatio: 1},
			},
			fontSet: []string{
				"Segoe UI", "Arial", "Calibri", "Cambria", "Consolas",
				"Times New Roman", "Courier New", "Verdana", "Tahoma", "Georgia",
				"Segoe UI Emoji", "Microsoft YaHei",
			},
		},
		string(FamilyLinux): {
			family:          FamilyLinux,
			chromeMajor:     "126",
			chromeVersion:   "126.0.6478.127",
			platformVersion: "6.5.0",
			arch:            "x86",
			bitness:         "64",
			uaPlatform:      "Linux",
			navPlatform:     "Linux x86_64",
			uaOSToken:       "X11; Linux x86_64",
			webgl: []WebGLParams{
				{
					Vendor: "Google Inc. (Mesa)", Renderer: "ANGLE (Mesa, llvmpipe (LLVM 15.0.7, 256 bits), OpenGL 4.5)",
					UnmaskedVendor: "Google Inc. (Mesa)", UnmaskedRenderer: "ANGLE (Mesa, llvmpipe (LLVM 15.0.7, 256 bits), OpenGL 4.5)",
				},
				{
					Vendor: "Google Inc. (Intel)", Renderer: "ANGLE (Intel, Mesa Intel(R) UHD Graphics (CML GT2), OpenGL 4.6)",
					UnmaskedVendor: "Google Inc. (Intel)", UnmaskedRenderer: "ANGLE (Intel, Mesa Intel(R) UHD Graphics (CML GT2), OpenGL 4.6)",
				},
			},
			screens: []ScreenParams{
				{Width: 1920, Height: 1080, AvailWidth: 1920, AvailHeight: 1053, ColorDepth: 24, DevicePixelRatio: 1},
			},
			fontSet: []string{
				"DejaVu Sans", "DejaVu Serif", "Liberation Sans", "Liberation Serif", "Ubuntu",
				"Noto Sans", "Noto Serif", "FreeSans", "FreeMono", "Cantarell",
				"Noto Color Emoji",
			},
		},
	}
}

// familyForProfile 从 profile 名归属单一 OS 家族源（宿主 OS 匹配优先，design D6）。
// 与 driver-cdp fingerprint.py 的家族识别一致：mac-* → macOS，win* → Windows，
// linux* → Linux。归属是各面派生的单一源头，结构上排除跨家族组合。
func familyForProfile(name string) (OSFamily, bool) {
	n := strings.ToLower(name)
	switch {
	case strings.HasPrefix(n, "mac") || strings.Contains(n, "darwin") || strings.Contains(n, "macos"):
		return FamilyMacOS, true
	case strings.HasPrefix(n, "win") || strings.Contains(n, "windows"):
		return FamilyWindows, true
	case strings.HasPrefix(n, "linux") || strings.Contains(n, "x11"):
		return FamilyLinux, true
	default:
		return "", false
	}
}

// resolveTemplate 归属 profile 名到家族画像基线；未知家族返回结构化错误
// （派生失败只源于"输入身份非法"，design「失败/超时/取消」）。
func (e *Engine) resolveTemplate(profile string) (familyTemplate, error) {
	fam, ok := familyForProfile(profile)
	if !ok {
		return familyTemplate{}, &DeriveError{Reason: fmt.Sprintf("无法从 profile %q 归属 OS 家族", profile)}
	}
	tpl, ok := e.templates[string(fam)]
	if !ok {
		return familyTemplate{}, &DeriveError{Reason: fmt.Sprintf("OS 家族 %q 无内置画像基线", fam)}
	}
	return tpl, nil
}

// deriveUA 派生完整 User-Agent 字符串（家族 OS 记号 + 家族 Chrome 版本，家族恒定）。
func (t familyTemplate) deriveUA() string {
	return fmt.Sprintf(
		"Mozilla/5.0 (%s) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/%s Safari/537.36",
		t.uaOSToken, t.chromeVersion,
	)
}

// deriveClientHints 派生 UA-CH 高熵提示。brands/fullVersionList 与 UA 的 Chrome 版本
// 同源（design spec「请求头与 JS 面同源一致」），platform/arch/navigator.platform 取
// 家族固定真实值——供请求头（Fetch.fulfillRequest）与 JS（navigator.userAgentData）
// 逐字段一致，不出现头/JS 面矛盾。
func (t familyTemplate) deriveClientHints() UAClientHints {
	brands := []BrandVersion{
		{Brand: "Not/A)Brand", Version: "8"},
		{Brand: "Chromium", Version: t.chromeMajor},
		{Brand: "Google Chrome", Version: t.chromeMajor},
	}
	fullList := []BrandVersion{
		{Brand: "Not/A)Brand", Version: "8.0.0.0"},
		{Brand: "Chromium", Version: t.chromeVersion},
		{Brand: "Google Chrome", Version: t.chromeVersion},
	}
	return UAClientHints{
		Platform:          t.uaPlatform,
		PlatformVersion:   t.platformVersion,
		Architecture:      t.arch,
		Bitness:           t.bitness,
		Model:             "",
		Mobile:            false,
		NavigatorPlatform: t.navPlatform,
		Brands:            brands,
		FullVersionList:   fullList,
	}
}

// deriveWebGL 从家族 renderer 候选逐 seed 选一个（家族恒定、型号在家族内变化）。
func (t familyTemplate) deriveWebGL(s *stream) WebGLParams {
	if len(t.webgl) == 0 {
		return WebGLParams{}
	}
	return t.webgl[s.intn(len(t.webgl))]
}

// deriveScreen 从家族 screen 候选逐 seed 选一个（家族内可信，不翻转家族）。
func (t familyTemplate) deriveScreen(s *stream) ScreenParams {
	if len(t.screens) == 0 {
		return ScreenParams{}
	}
	return t.screens[s.intn(len(t.screens))]
}

// deriveFonts 从家族字体全集派生一个稳定子集：核心字体恒含（家族标识性），其余按
// sub-seed 逐一决定纳入与否（逐身份差异但落家族内可信范围）。产出按全集原序，保证
// 同 seed 字节级稳定。
func (t familyTemplate) deriveFonts(s *stream) []string {
	if len(t.fontSet) == 0 {
		return nil
	}
	out := make([]string, 0, len(t.fontSet))
	for i, f := range t.fontSet {
		// 前三个视为家族核心字体，恒含（保证家族可识别、子集非空）。
		if i < 3 || s.intn(2) == 1 {
			out = append(out, f)
		}
	}
	return out
}
