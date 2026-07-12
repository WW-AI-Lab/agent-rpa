package behavior

import "testing"

// 任务 1.2 / 7.3：同 (profile, seed) 派生字节级稳定、可复现。
func TestDeriveByteStable(t *testing.T) {
	id := Identity{Profile: "mac-m4-chrome-stable", Seed: "identity-A"}
	a := defaultStyleSource{}.Derive(id)
	b := defaultStyleSource{}.Derive(id)
	if a != b {
		t.Fatalf("同身份两次派生不一致：%+v vs %+v", a, b)
	}
	// 换一个新构造的来源实例再派生，仍应字节级一致（跨"进程"稳定的代理）。
	c := defaultStyleSource{}.Derive(id)
	if a != c {
		t.Fatalf("同身份跨来源实例派生不一致：%+v vs %+v", a, c)
	}
}

// 任务 1.2 / 7.3：异 seed 风格可区分（不趋同）。
func TestDeriveDistinguishableAcrossSeeds(t *testing.T) {
	base := Identity{Profile: "mac-m4-chrome-stable", Seed: "identity-A"}
	seeds := []string{"identity-B", "identity-C", "identity-D", "id-42", "zzz"}
	for _, s := range seeds {
		other := Identity{Profile: base.Profile, Seed: s}
		if !StyleDistinguishable(nil, base, other) {
			t.Errorf("seed %q 与 %q 派生风格不可区分（异身份趋同）", base.Seed, s)
		}
	}
}

// 任务 1.2：派生落在标定区间内（分布参数保守、可信）。
func TestDeriveWithinCalibratedRanges(t *testing.T) {
	for _, seed := range []string{"a", "b", "c", "identity-X", "seed-9001", ""} {
		p := defaultStyleSource{}.Derive(Identity{Profile: "p", Seed: seed})
		if p.TremorMu < tremorMuLo || p.TremorMu >= tremorMuHi {
			t.Errorf("seed %q TremorMu=%v 越界", seed, p.TremorMu)
		}
		if p.WPMMean < wpmMeanLo || p.WPMMean >= wpmMeanHi {
			t.Errorf("seed %q WPMMean=%v 越界", seed, p.WPMMean)
		}
		if p.TypoRate < typoRateLo || p.TypoRate >= typoRateHi {
			t.Errorf("seed %q TypoRate=%v 越界", seed, p.TypoRate)
		}
		if p.Hand != "right" && p.Hand != "left" {
			t.Errorf("seed %q Hand=%q 非法", seed, p.Hand)
		}
		switch p.ScrollStyle {
		case "smooth", "stepped", "flick":
		default:
			t.Errorf("seed %q ScrollStyle=%q 非法", seed, p.ScrollStyle)
		}
	}
}

// 任务 1.2：Profile 也参与派生——同 seed 不同 profile 可区分（seed 仍是唯一种子输入，
// profile 只是另一身份标签，不引入第二套随机种子）。
func TestDeriveProfileParticipates(t *testing.T) {
	a := Identity{Profile: "mac-m4-chrome-stable", Seed: "same"}
	b := Identity{Profile: "win11-chrome-stable", Seed: "same"}
	if !StyleDistinguishable(nil, a, b) {
		t.Fatal("同 seed 不同 profile 派生风格应可区分")
	}
}
