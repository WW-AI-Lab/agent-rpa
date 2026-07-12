package transport

import (
	"reflect"
	"testing"

	"google.golang.org/protobuf/proto"

	browsernode "github.com/WW-AI-Lab/Agent-RPA/api/proto"
	"github.com/WW-AI-Lab/Agent-RPA/internal/fingerprint"
	"github.com/WW-AI-Lab/Agent-RPA/internal/transport/core"
)

func macIdentity(seed string) core.Identity {
	return core.Identity{
		Spec: core.IdentitySpec{Profile: "mac-m4-chrome-stable", Seed: seed},
		Geo:  core.Geo{Timezone: "America/Los_Angeles", Language: "en-US", Country: "US"},
	}
}

// Test_FingerprintRoundTrip 守护 5.2：领域 FingerprintSpec → proto → 领域 往返无损。
func Test_FingerprintRoundTrip(t *testing.T) {
	e := fingerprint.NewEngine()
	fp, err := e.Derive(macIdentity("identity-A"), nil)
	if err != nil {
		t.Fatalf("Derive: %v", err)
	}
	got := FromProtoFingerprint(ToProtoFingerprint(fp))
	if !reflect.DeepEqual(fp, got) {
		t.Fatalf("往返转换不等\nsrc=%+v\ngot=%+v", fp, got)
	}
}

// Test_FromProtoFingerprint_Nil 守护 5.2：nil（未携带）逆转为领域零值，
// 对应"缺省=既有占位语义"。
func Test_FromProtoFingerprint_Nil(t *testing.T) {
	if got := FromProtoFingerprint(nil); !reflect.DeepEqual(got, fingerprint.FingerprintSpec{}) {
		t.Errorf("nil 逆转应得零值，got %+v", got)
	}
}

// Test_BuildLaunchRequest_CarriesFingerprint 守护 5.3：引擎非 nil 时启动请求携带派生指纹，
// 且身份/档位一并翻译。
func Test_BuildLaunchRequest_CarriesFingerprint(t *testing.T) {
	e := fingerprint.NewEngine()
	req, err := BuildLaunchRequest(e, macIdentity("identity-A"), core.TierT2, nil)
	if err != nil {
		t.Fatalf("BuildLaunchRequest: %v", err)
	}
	if req.GetFingerprint() == nil {
		t.Fatal("请求未携带派生指纹")
	}
	if req.GetIdentity().GetProfile() != "mac-m4-chrome-stable" || req.GetIdentity().GetSeed() != "identity-A" {
		t.Errorf("身份翻译错误：%+v", req.GetIdentity())
	}
	if req.GetTier() != browsernode.Tier_TIER_T2 {
		t.Errorf("档位翻译错误：%v", req.GetTier())
	}
	if req.GetFingerprint().GetOsFamily() != "macOS" {
		t.Errorf("指纹家族错误：%s", req.GetFingerprint().GetOsFamily())
	}
}

// Test_BuildLaunchRequest_ColdAndRecoverIdentical 守护 5.3 / design「谁在何时派生」：
// 冷启动与恢复重建以同一 Identity 经同一适配点，派生指纹字节级一致（声誉连续）。
func Test_BuildLaunchRequest_ColdAndRecoverIdentical(t *testing.T) {
	e := fingerprint.NewEngine()
	id := macIdentity("identity-A")
	cold, err := BuildLaunchRequest(e, id, core.TierT2, nil)
	if err != nil {
		t.Fatalf("cold: %v", err)
	}
	recover, err := BuildLaunchRequest(e, id, core.TierT2, nil)
	if err != nil {
		t.Fatalf("recover: %v", err)
	}
	if !proto.Equal(cold.GetFingerprint(), recover.GetFingerprint()) {
		t.Fatal("冷启动与恢复重建派生指纹不一致（声誉不连续）")
	}
}

// Test_BuildLaunchRequest_NilEngineRollback 守护 5.3 / Migration Plan 回滚路径：
// engine 为 nil 时请求不携带指纹，退回既有占位语义（向后兼容）。
func Test_BuildLaunchRequest_NilEngineRollback(t *testing.T) {
	req, err := BuildLaunchRequest(nil, macIdentity("identity-A"), core.TierT2, nil)
	if err != nil {
		t.Fatalf("BuildLaunchRequest(nil engine): %v", err)
	}
	if req.GetFingerprint() != nil {
		t.Error("nil engine 不应填充指纹（回滚路径）")
	}
	if req.GetIdentity() == nil {
		t.Error("回滚路径仍应翻译身份")
	}
}

// Test_BuildLaunchRequest_ProxyGeoMismatch 守护 5.3 + 3.2：出口地理与画像不可调和时，
// 携带的指纹标注 geo.mismatch=true（交自检门以 GeoMismatch 拒启，不制造矛盾指纹）。
func Test_BuildLaunchRequest_ProxyGeoMismatch(t *testing.T) {
	e := fingerprint.NewEngine()
	proxy := &core.ProxySpec{
		URL: "http://exit.example",
		Geo: core.Geo{Timezone: "Europe/London", Language: "en-GB", Country: "GB"},
	}
	req, err := BuildLaunchRequest(e, macIdentity("identity-A"), core.TierT3, proxy)
	if err != nil {
		t.Fatalf("BuildLaunchRequest: %v", err)
	}
	if !req.GetFingerprint().GetGeo().GetMismatch() {
		t.Error("不可调和出口地理应在携带指纹上标注 geo.mismatch")
	}
	// 不制造矛盾：保留画像真实地理（US），不改写为出口。
	if req.GetFingerprint().GetGeo().GetCountry() != "US" {
		t.Errorf("Mismatch 时不应改写为出口地理，got %s", req.GetFingerprint().GetGeo().GetCountry())
	}
}

// Test_BuildLaunchRequest_UnknownProfileError 守护 5.3：派生失败（身份非法）返回错误，
// 由调用方按启动失败处理。
func Test_BuildLaunchRequest_UnknownProfileError(t *testing.T) {
	e := fingerprint.NewEngine()
	_, err := BuildLaunchRequest(e, core.Identity{Spec: core.IdentitySpec{Profile: "solaris", Seed: "x"}}, core.TierT2, nil)
	if err == nil {
		t.Fatal("未知家族 profile 应返回错误")
	}
}
