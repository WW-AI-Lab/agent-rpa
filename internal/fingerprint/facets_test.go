package fingerprint

import (
	"strings"
	"testing"

	"github.com/WW-AI-Lab/Agent-RPA/internal/transport/core"
)

func macIdentity(seed string) core.Identity {
	return core.Identity{
		Spec: core.IdentitySpec{Profile: "mac-m4-chrome-stable", Seed: seed},
		Geo:  core.Geo{Timezone: "America/Los_Angeles", Language: "en-US", Country: "US"},
	}
}

// Test_OSFamilyPropagation_Mac 守护 2.1 / spec「Mac UA 必配 Mac WebGL」：
// macOS 家族派生的 UA/UA-CH 平台、WebGL/ANGLE、navigator.platform 全落 macOS 家族。
func Test_OSFamilyPropagation_Mac(t *testing.T) {
	e := NewEngine()
	spec, err := e.Derive(macIdentity("identity-A"), nil)
	if err != nil {
		t.Fatalf("Derive: %v", err)
	}
	if spec.OSFamily != FamilyMacOS {
		t.Fatalf("OSFamily = %q, want macOS", spec.OSFamily)
	}
	if familyFromUA(spec.UserAgent) != FamilyMacOS {
		t.Errorf("UA 家族非 macOS：%s", spec.UserAgent)
	}
	if familyFromUAPlatform(spec.ClientHints.Platform) != FamilyMacOS {
		t.Errorf("UA-CH platform 家族非 macOS：%s", spec.ClientHints.Platform)
	}
	if familyFromNavigatorPlatform(spec.ClientHints.NavigatorPlatform) != FamilyMacOS {
		t.Errorf("navigator.platform 家族非 macOS：%s", spec.ClientHints.NavigatorPlatform)
	}
	if familyFromWebGL(spec.WebGL.UnmaskedRenderer) != FamilyMacOS {
		t.Errorf("WebGL 家族非 macOS：%s", spec.WebGL.UnmaskedRenderer)
	}
}

// Test_OSFamily_StructurallyNoCrossFamily 守护 2.1 / spec「结构上排除跨面矛盾」：
// 对全部内置画像 × 多 seed，UA/UA-CH/platform/WebGL 恒同家族，不存在跨家族组合。
func Test_OSFamily_StructurallyNoCrossFamily(t *testing.T) {
	e := NewEngine()
	profiles := []string{"mac-m4-chrome-stable", "mac-m3-chrome-stable", "win11-x64-chrome-stable", "linux-x64-chrome-stable"}
	for _, p := range profiles {
		for i := 0; i < 50; i++ {
			seed := "identity-" + string(rune('A'+i%26)) + string(rune('0'+i/26))
			spec, err := e.Derive(core.Identity{Spec: core.IdentitySpec{Profile: p, Seed: seed}}, nil)
			if err != nil {
				t.Fatalf("Derive(%s,%s): %v", p, seed, err)
			}
			fams := map[string]OSFamily{
				"ua":       familyFromUA(spec.UserAgent),
				"uaCH":     familyFromUAPlatform(spec.ClientHints.Platform),
				"platform": familyFromNavigatorPlatform(spec.ClientHints.NavigatorPlatform),
				"webgl":    familyFromWebGL(spec.WebGL.UnmaskedRenderer),
			}
			for name, f := range fams {
				if f != spec.OSFamily {
					t.Fatalf("profile=%s seed=%s 面 %s 家族=%s 与 OSFamily=%s 不一致", p, seed, name, f, spec.OSFamily)
				}
			}
		}
	}
}

// Test_AllFacetsPresent 守护 2.2 / spec「派生产出完整指纹面」：完整指纹面无缺失。
func Test_AllFacetsPresent(t *testing.T) {
	e := NewEngine()
	spec, err := e.Derive(macIdentity("identity-A"), nil)
	if err != nil {
		t.Fatalf("Derive: %v", err)
	}
	if spec.UserAgent == "" {
		t.Error("UserAgent 缺失")
	}
	if spec.ClientHints.Platform == "" || len(spec.ClientHints.FullVersionList) == 0 {
		t.Error("UA-CH 高熵提示缺失")
	}
	if spec.WebGL.UnmaskedRenderer == "" || spec.WebGL.UnmaskedVendor == "" {
		t.Error("WebGL/ANGLE 缺失")
	}
	if spec.Screen.Width == 0 || spec.Screen.DevicePixelRatio == 0 {
		t.Error("screen/DPR 缺失")
	}
	if len(spec.Fonts) == 0 {
		t.Error("字体子集缺失")
	}
	if spec.Geo.Timezone == "" || spec.Geo.Language == "" {
		t.Error("时区/语言缺失")
	}
	if spec.ChromeVersion == "" {
		t.Error("Chrome 版本基线缺失")
	}
	// UA-CH 与 UA 同源一致：fullVersionList 的 Chrome 版本须等于 UA 里的版本。
	if !strings.Contains(spec.UserAgent, spec.ChromeVersion) {
		t.Errorf("UA(%s) 与 ChromeVersion(%s) 不同源", spec.UserAgent, spec.ChromeVersion)
	}
}

// Test_Facets_Deterministic 守护 2.2 / spec「派生确定性无随机」：同输入双跑各面一致。
func Test_Facets_Deterministic(t *testing.T) {
	e := NewEngine()
	a, err1 := e.Derive(macIdentity("identity-A"), nil)
	b, err2 := e.Derive(macIdentity("identity-A"), nil)
	if err1 != nil || err2 != nil {
		t.Fatalf("Derive 出错：%v %v", err1, err2)
	}
	if a.WebGL != b.WebGL {
		t.Errorf("WebGL 非确定：%+v != %+v", a.WebGL, b.WebGL)
	}
	if a.Screen != b.Screen {
		t.Errorf("Screen 非确定：%+v != %+v", a.Screen, b.Screen)
	}
	if strings.Join(a.Fonts, ",") != strings.Join(b.Fonts, ",") {
		t.Errorf("Fonts 非确定：%v != %v", a.Fonts, b.Fonts)
	}
}

// Test_Derive_UnknownProfile 守护 facets：无法归属家族的 profile 返回结构化错误。
func Test_Derive_UnknownProfile(t *testing.T) {
	e := NewEngine()
	_, err := e.Derive(core.Identity{Spec: core.IdentitySpec{Profile: "solaris-sparc", Seed: "x"}}, nil)
	if err == nil {
		t.Fatal("未知家族 profile 应返回错误")
	}
	if _, ok := err.(*DeriveError); !ok {
		t.Errorf("错误类型 = %T, want *DeriveError", err)
	}
}

// Test_Derive_EmptyProfile 守护 facets：空 profile 返回结构化错误。
func Test_Derive_EmptyProfile(t *testing.T) {
	e := NewEngine()
	_, err := e.Derive(core.Identity{Spec: core.IdentitySpec{Profile: "", Seed: "x"}}, nil)
	if _, ok := err.(*DeriveError); !ok {
		t.Errorf("空 profile 错误类型 = %T, want *DeriveError", err)
	}
}
