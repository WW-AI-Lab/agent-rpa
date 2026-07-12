package fingerprint

import (
	"encoding/json"
	"reflect"
	"testing"

	"github.com/WW-AI-Lab/Agent-RPA/internal/transport/core"
)

// specBytes 把 FingerprintSpec 规范序列化为字节，用于"逐字节稳定"断言。
func specBytes(t *testing.T, spec FingerprintSpec) []byte {
	t.Helper()
	b, err := json.Marshal(spec)
	if err != nil {
		t.Fatalf("序列化 FingerprintSpec: %v", err)
	}
	return b
}

// Test_Derive_ByteStable_SameIdentity 守护 2.4 / spec「同身份字节级稳定」：
// 同 (profile, seed) 跨"引擎实例（进程重启）"派生逐字节相等。
func Test_Derive_ByteStable_SameIdentity(t *testing.T) {
	id := macIdentity("identity-A")
	a, err := NewEngine().Derive(id, nil)
	if err != nil {
		t.Fatalf("Derive: %v", err)
	}
	b, err := NewEngine().Derive(id, nil) // 独立引擎实例，模拟进程重启
	if err != nil {
		t.Fatalf("Derive: %v", err)
	}
	if !reflect.DeepEqual(a, b) {
		t.Fatalf("同身份两次派生结构不等\na=%+v\nb=%+v", a, b)
	}
	if string(specBytes(t, a)) != string(specBytes(t, b)) {
		t.Fatal("同身份两次派生序列化字节不等")
	}
}

// Test_Derive_DiffSeed_DifferentButCoherent 守护 2.4 / spec「不同 seed 得不同但各自自洽」：
// 同 profile 不同 seed 在可变面上不同，但各自跨面自洽（OS 家族一致），可分离声誉。
func Test_Derive_DiffSeed_DifferentButCoherent(t *testing.T) {
	e := NewEngine()
	a, err := e.Derive(macIdentity("identity-A"), nil)
	if err != nil {
		t.Fatalf("Derive A: %v", err)
	}
	b, err := e.Derive(macIdentity("identity-B"), nil)
	if err != nil {
		t.Fatalf("Derive B: %v", err)
	}

	// 各自跨面自洽（同一 OS 家族）。
	if a.OSFamily != FamilyMacOS || b.OSFamily != FamilyMacOS {
		t.Fatalf("OS 家族被翻转：a=%s b=%s", a.OSFamily, b.OSFamily)
	}
	if coherentA, _ := e.Criteria(ObservedFrom(a, nil)); !coherentA {
		t.Error("identity-A 派生指纹不自洽")
	}
	if coherentB, _ := e.Criteria(ObservedFrom(b, nil)); !coherentB {
		t.Error("identity-B 派生指纹不自洽")
	}

	// 可变面上应有差异（canvas/audio 至少之一不同）——否则两身份共享同一枚指纹。
	if a.Canvas == b.Canvas && a.Audio == b.Audio {
		t.Error("不同 seed 的噪声面完全相同，未分离声誉")
	}
	if string(specBytes(t, a)) == string(specBytes(t, b)) {
		t.Error("不同 seed 派生出完全相同的指纹")
	}
}

// Test_Derive_HostMatched_NoFamilyFlip 守护 spec「逐 seed 变化不越出家族可信范围」：
// 同一 host-matched 画像的多个 seed，OS 家族面完全一致（家族恒定真实值），
// 仅噪声/screen/字体等在家族内变化，绝不翻转家族。
func Test_Derive_HostMatched_NoFamilyFlip(t *testing.T) {
	e := NewEngine()
	var ua, uaPlatform, navPlatform string
	for i := 0; i < 30; i++ {
		seed := "id-" + string(rune('A'+i))
		spec, err := e.Derive(core.Identity{Spec: core.IdentitySpec{Profile: "mac-m4-chrome-stable", Seed: seed}}, nil)
		if err != nil {
			t.Fatalf("Derive: %v", err)
		}
		if i == 0 {
			ua, uaPlatform, navPlatform = spec.UserAgent, spec.ClientHints.Platform, spec.ClientHints.NavigatorPlatform
			continue
		}
		// 家族面（UA/UA-CH 平台/navigator.platform）逐 seed 恒定。
		if spec.UserAgent != ua {
			t.Errorf("seed=%s UA 随 seed 变化（家族面应恒定）：%s", seed, spec.UserAgent)
		}
		if spec.ClientHints.Platform != uaPlatform {
			t.Errorf("seed=%s UA-CH platform 随 seed 变化：%s", seed, spec.ClientHints.Platform)
		}
		if spec.ClientHints.NavigatorPlatform != navPlatform {
			t.Errorf("seed=%s navigator.platform 随 seed 变化：%s", seed, spec.ClientHints.NavigatorPlatform)
		}
	}
}
