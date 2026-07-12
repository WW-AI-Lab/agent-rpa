package observability

// 覆盖 tasks 6.1/8.9 的 capability 侧语义校验：observability 段解析/默认/
// 非法值快速失败（config 只透传顶层段，语义校验归本包）。

import (
	"strings"
	"testing"
	"time"
)

// TestParseOptionsEmptyYieldsDefaults：空段/缺段返回全默认（I-6 合法状态）。
func TestParseOptionsEmptyYieldsDefaults(t *testing.T) {
	for name, raw := range map[string]map[string]any{
		"nil 段": nil,
		"空映射":   {},
	} {
		t.Run(name, func(t *testing.T) {
			opts, err := ParseOptions(raw)
			if err != nil {
				t.Fatalf("ParseOptions: %v", err)
			}
			if opts != DefaultOptions() {
				t.Fatalf("空段应等价全默认: %+v", opts)
			}
		})
	}
}

// TestParseOptionsOverrides：合法值覆盖默认，其余保留默认。
func TestParseOptionsOverrides(t *testing.T) {
	opts, err := ParseOptions(map[string]any{
		"heal_frequency_window":     "12h",
		"heal_frequency_threshold":  0.7,
		"tier_escalation_threshold": 5,
		"artifact_retention":        "48h",
	})
	if err != nil {
		t.Fatalf("ParseOptions: %v", err)
	}
	if opts.HealFrequencyWindow != 12*time.Hour || opts.HealFrequencyThreshold != 0.7 {
		t.Fatalf("自愈频率配置未生效: %+v", opts)
	}
	if opts.TierEscalationThreshold != 5 || opts.ArtifactRetention != 48*time.Hour {
		t.Fatalf("升档/保留期配置未生效: %+v", opts)
	}
	if opts.TrustReviewThreshold != DefaultOptions().TrustReviewThreshold {
		t.Fatal("未配置字段应保留默认")
	}
}

// TestParseOptionsFastFail：未知 key / 类型错误 / 越界值聚合报错（启动期
// 快速失败，tasks 8.9），错误信息含字段路径。
func TestParseOptionsFastFail(t *testing.T) {
	cases := []struct {
		name string
		raw  map[string]any
		want string
	}{
		{"未知 key", map[string]any{"bogus": 1}, "observability.bogus"},
		{"时长类型错误", map[string]any{"heal_frequency_window": 24}, "heal_frequency_window"},
		{"非法时长", map[string]any{"artifact_retention": "banana"}, "artifact_retention"},
		{"阈值越界", map[string]any{"trust_review_threshold": 1.5}, "须在 [0,1]"},
		{"负值", map[string]any{"tier_escalation_threshold": -1}, "不得为负"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := ParseOptions(tc.raw)
			if err == nil {
				t.Fatal("期望解析失败，实际成功")
			}
			if !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("错误信息缺少 %q: %v", tc.want, err)
			}
		})
	}
}

// TestParseOptionsAggregatesErrors：多项错误一次性列出，让用户一次修完。
func TestParseOptionsAggregatesErrors(t *testing.T) {
	_, err := ParseOptions(map[string]any{
		"bogus":                  1,
		"trust_review_threshold": 2.0,
	})
	if err == nil {
		t.Fatal("期望解析失败")
	}
	for _, want := range []string{"observability.bogus"} {
		if !strings.Contains(err.Error(), want) {
			t.Fatalf("聚合错误缺少 %q: %v", want, err)
		}
	}
}
