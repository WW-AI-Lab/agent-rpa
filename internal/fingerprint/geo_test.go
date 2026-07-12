package fingerprint

import (
	"testing"

	"github.com/WW-AI-Lab/Agent-RPA/internal/transport/core"
)

// Test_Geo_BaselineWithoutExit 守护 3.1 / spec「无出口用基线」：无 proxyGeo 时
// 时区/语言/地理取画像确定性基线，Source=baseline，无 Mismatch。
func Test_Geo_BaselineWithoutExit(t *testing.T) {
	e := NewEngine()
	id := macIdentity("identity-A") // 基线 America/Los_Angeles / en-US / US
	spec, err := e.Derive(id, nil)
	if err != nil {
		t.Fatalf("Derive: %v", err)
	}
	if spec.Geo.Timezone != "America/Los_Angeles" || spec.Geo.Language != "en-US" || spec.Geo.Country != "US" {
		t.Errorf("基线地理未透传：%+v", spec.Geo)
	}
	if spec.Geo.Source != GeoSourceBaseline {
		t.Errorf("Source = %q, want baseline", spec.Geo.Source)
	}
	if spec.Geo.Mismatch {
		t.Error("无出口不应产生 Mismatch")
	}
}

// Test_Geo_ProxyCorrection 守护 3.1 / spec「代理出口地理同步校正」：出口与基线可调和
// 时（此处基线与出口同为 GB，模拟 profile.pickGeoConsistent 已选出地理一致画像），
// 指纹地理向出口校正，Source=proxy-corrected，无 Mismatch。
func Test_Geo_ProxyCorrection(t *testing.T) {
	e := NewEngine()
	// 基线用 mac-m3（Europe/London / en-GB / GB），出口 GB —— 可调和。
	id := core.Identity{
		Spec: core.IdentitySpec{Profile: "mac-m3-chrome-stable", Seed: "identity-A"},
		Geo:  core.Geo{Timezone: "Europe/London", Language: "en-GB", Country: "GB"},
	}
	exit := core.Geo{Timezone: "Europe/London", Language: "en-GB", Country: "GB"}
	spec, err := e.Derive(id, &exit)
	if err != nil {
		t.Fatalf("Derive: %v", err)
	}
	if spec.Geo.Country != "GB" || spec.Geo.Timezone != "Europe/London" || spec.Geo.Language != "en-GB" {
		t.Errorf("未向出口校正：%+v", spec.Geo)
	}
	if spec.Geo.Source != GeoSourceProxyCorrected {
		t.Errorf("Source = %q, want proxy-corrected", spec.Geo.Source)
	}
	if spec.Geo.Mismatch {
		t.Error("可调和出口不应产生 Mismatch")
	}
}

// Test_Geo_MismatchWhenIrreconcilable 守护 3.2 / spec「地理冲突产出 GeoMismatch 判据」：
// 画像固定地理（US）与出口（GB）不可调和时标注 Mismatch，且不产出与出口一致的假地理。
func Test_Geo_MismatchWhenIrreconcilable(t *testing.T) {
	e := NewEngine()
	id := macIdentity("identity-A") // 基线 US
	exit := core.Geo{Timezone: "Europe/London", Language: "en-GB", Country: "GB"}
	spec, err := e.Derive(id, &exit)
	if err != nil {
		t.Fatalf("Derive: %v", err)
	}
	if !spec.Geo.Mismatch {
		t.Fatal("不可调和地理未标注 Mismatch")
	}
	// 不制造矛盾：保留画像真实地理（US），不产出与出口一致的假象。
	if spec.Geo.Country != "US" {
		t.Errorf("Mismatch 时不应改写为出口地理，got Country=%s", spec.Geo.Country)
	}
}

// Test_Geo_PartialExitFields 守护 3.1：出口只声明部分面（如仅 Country）时，未声明面
// 回落基线，声明面向出口校正（与 core.Geo.Consistent 空字段=未约束语义对齐）。
func Test_Geo_PartialExitFields(t *testing.T) {
	e := NewEngine()
	id := core.Identity{
		Spec: core.IdentitySpec{Profile: "mac-m3-chrome-stable", Seed: "x"},
		Geo:  core.Geo{Timezone: "Europe/London", Language: "en-GB", Country: "GB"},
	}
	exit := core.Geo{Country: "GB"} // 仅国家
	spec, err := e.Derive(id, &exit)
	if err != nil {
		t.Fatalf("Derive: %v", err)
	}
	if spec.Geo.Mismatch {
		t.Fatal("仅国家一致的出口应可调和")
	}
	if spec.Geo.Timezone != "Europe/London" || spec.Geo.Country != "GB" {
		t.Errorf("部分出口面校正错误：%+v", spec.Geo)
	}
}
