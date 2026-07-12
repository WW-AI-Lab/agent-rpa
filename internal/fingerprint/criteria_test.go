package fingerprint

import (
	"testing"

	"github.com/WW-AI-Lab/Agent-RPA/internal/transport/core"
)

// Test_Criteria_CoherentPasses 守护 4.1 / spec「判据判定自洽通过」：
// 观测各面同一 OS 家族时判据通过（映射 CoherenceReport.coherent=true）。
func Test_Criteria_CoherentPasses(t *testing.T) {
	e := NewEngine()
	spec, err := e.Derive(macIdentity("identity-A"), nil)
	if err != nil {
		t.Fatalf("Derive: %v", err)
	}
	coherent, notes := e.Criteria(ObservedFrom(spec, nil))
	if !coherent {
		t.Fatalf("自洽指纹被判不自洽，notes=%v", notes)
	}
}

// Test_Criteria_CrossFacetFails 守护 4.1 / spec「判据检出跨面矛盾」：
// UA 声明 macOS 但 WebGL renderer 属 Linux 家族时判失败（coherent=false）。
func Test_Criteria_CrossFacetFails(t *testing.T) {
	e := NewEngine()
	obs := Observed{
		UserAgent:         "Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/126.0.0.0 Safari/537.36",
		UAPlatform:        "macOS",
		NavigatorPlatform: "MacIntel",
		WebGLRenderer:     "ANGLE (Mesa, llvmpipe (LLVM 15.0.7, 256 bits), OpenGL 4.5)", // Linux 家族
	}
	coherent, notes := e.Criteria(obs)
	if coherent {
		t.Fatal("Mac UA + Linux WebGL 应判不自洽")
	}
	if len(notes) == 0 {
		t.Error("不自洽应产出诊断 notes")
	}
}

// Test_Criteria_UnknownFacetFails 守护 4.1：任一面无法归类 OS 家族即判不自洽
// （探针观测到不可识别的面无法确认自洽）。
func Test_Criteria_UnknownFacetFails(t *testing.T) {
	e := NewEngine()
	obs := Observed{
		UserAgent:         "Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) Chrome/126.0.0.0",
		UAPlatform:        "macOS",
		NavigatorPlatform: "MacIntel",
		WebGLRenderer:     "SomeUnknownRenderer 9000",
	}
	if coherent, _ := e.Criteria(obs); coherent {
		t.Error("含不可识别 WebGL 面应判不自洽")
	}
}

// Test_Criteria_GeoConsistency 守护 4.2 / spec「地理一致性核对」：
// 携带出口地理时，一致→GeoConsistent=true，矛盾→false（映射 geo_consistent，
// 与跨面自洽 coherent 分离，各走既有拒启原因）。
func Test_Criteria_GeoConsistency(t *testing.T) {
	e := NewEngine()
	base := Observed{
		UserAgent:         "Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/126.0.0.0 Safari/537.36",
		UAPlatform:        "macOS",
		NavigatorPlatform: "MacIntel",
		WebGLRenderer:     "ANGLE (Apple, ANGLE Metal Renderer: Apple M1, Unspecified Version)",
		Timezone:          "America/Los_Angeles",
		Language:          "en-US",
		Country:           "US",
	}

	consistent := base
	exitUS := core.Geo{Timezone: "America/Los_Angeles", Language: "en-US", Country: "US"}
	consistent.ExitGeo = &exitUS
	if !e.GeoConsistent(consistent) {
		t.Error("地理一致时 GeoConsistent 应为 true")
	}
	// coherent 仍只判跨面自洽，与地理无关。
	if coherent, _ := e.Criteria(consistent); !coherent {
		t.Error("跨面自洽但地理场景下 coherent 应为 true")
	}

	conflict := base
	exitGB := core.Geo{Timezone: "Europe/London", Language: "en-GB", Country: "GB"}
	conflict.ExitGeo = &exitGB
	if e.GeoConsistent(conflict) {
		t.Error("地理矛盾时 GeoConsistent 应为 false")
	}
	// 关键：地理矛盾 MUST NOT 让 coherent 变 false（两类拒启分离，design D5）。
	if coherent, _ := e.Criteria(conflict); !coherent {
		t.Error("地理矛盾不应污染 coherent（应仍为跨面自洽 true）")
	}
}

// Test_Criteria_NoExitGeoConsistent 守护 4.2：观测无出口地理时视为无约束（一致）。
func Test_Criteria_NoExitGeoConsistent(t *testing.T) {
	e := NewEngine()
	spec, _ := e.Derive(macIdentity("x"), nil)
	if !e.GeoConsistent(ObservedFrom(spec, nil)) {
		t.Error("无出口地理应视为一致")
	}
}
