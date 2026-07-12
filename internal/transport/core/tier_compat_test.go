package core

import "testing"

// TestTierCompatibleDowngrade 覆盖 stealth-ladder「档位降档兼容规则」（tasks 1.2）：
// 更高/同档会话可服务更低/同档请求（降档兼容），更低档不可服务更高档，未指定任意兼容。
func TestTierCompatibleDowngrade(t *testing.T) {
	cases := []struct {
		name string
		want Tier
		have Tier
		ok   bool
	}{
		// 高档会话服务低档请求（降档兼容）：T2 可服务 T1/T0。
		{"T2 serves T1", TierT1, TierT2, true},
		{"T2 serves T0", TierT0, TierT2, true},
		{"T3 serves T2", TierT2, TierT3, true},
		// 同档兼容。
		{"T2 serves T2", TierT2, TierT2, true},
		{"T0 serves T0", TierT0, TierT0, true},
		// 低档会话 MUST NOT 服务高档请求。
		{"T1 rejects T2", TierT2, TierT1, false},
		{"T0 rejects T1", TierT1, TierT0, false},
		{"T2 rejects T3", TierT3, TierT2, false},
		// 期望未指定 = 任意兼容（保持既有语义）。
		{"unspecified any T0", TierUnspecified, TierT0, true},
		{"unspecified any T3", TierUnspecified, TierT3, true},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := c.want.Compatible(c.have); got != c.ok {
				t.Fatalf("want=%v have=%v Compatible=%v，期望 %v", c.want, c.have, got, c.ok)
			}
		})
	}
}
