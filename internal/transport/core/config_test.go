package core

import (
	"strings"
	"testing"
	"time"
)

// TestParseRuntimeConfigDefaults 断言空/缺省段返回全默认值且不报错（tasks.md 1.3）。
func TestParseRuntimeConfigDefaults(t *testing.T) {
	for name, raw := range map[string]map[string]any{
		"nil 段":   nil,
		"空 map 段": {},
	} {
		t.Run(name, func(t *testing.T) {
			cfg, err := ParseRuntimeConfig(raw)
			if err != nil {
				t.Fatalf("缺省段不应报错: %v", err)
			}
			if cfg.Pool.MaxIdle != DefaultMaxIdle || cfg.Pool.ParkedTTL != DefaultParkedTTL {
				t.Errorf("pool 默认值错误: %+v", cfg.Pool)
			}
			if !cfg.Pool.WarmReuse {
				t.Error("warm_reuse 默认应为 true")
			}
			if cfg.Recovery.MaxRetries != DefaultRecoveryMaxRetries {
				t.Errorf("recovery 默认值错误: %+v", cfg.Recovery)
			}
			if cfg.Proxy.Enabled {
				t.Error("proxy.enabled 默认应为 false（本地优先）")
			}
		})
	}
}

// TestParseRuntimeConfigFull 断言各段被正确解析。
func TestParseRuntimeConfigFull(t *testing.T) {
	raw := map[string]any{
		"pool": map[string]any{
			"max_idle":     16,
			"ttl":          "10m",
			"warm_reuse":   false,
			"idle_timeout": "90s",
		},
		"recovery": map[string]any{"max_retries": 5},
		"guardrail": map[string]any{
			"default_concurrency": 8,
			"default_rate":        10.5,
			"domains": map[string]any{
				"example.com": map[string]any{"concurrency": 2, "rate": 3},
			},
		},
		"proxy": map[string]any{"enabled": true},
	}
	cfg, err := ParseRuntimeConfig(raw)
	if err != nil {
		t.Fatalf("ParseRuntimeConfig: %v", err)
	}
	if cfg.Pool.MaxIdle != 16 || cfg.Pool.ParkedTTL != 10*time.Minute || cfg.Pool.WarmReuse ||
		cfg.Pool.IdleTimeout != 90*time.Second {
		t.Errorf("pool 解析错误: %+v", cfg.Pool)
	}
	if cfg.Recovery.MaxRetries != 5 {
		t.Errorf("recovery 解析错误: %+v", cfg.Recovery)
	}
	if cfg.Guardrail.DefaultConcurrency != 8 || cfg.Guardrail.DefaultRatePerSec != 10.5 {
		t.Errorf("guardrail 默认解析错误: %+v", cfg.Guardrail)
	}
	dg := cfg.Guardrail.For("example.com")
	if dg.Concurrency != 2 || dg.RatePerSec != 3 {
		t.Errorf("按域护栏解析错误: %+v", dg)
	}
	// 未列出的域回退默认。
	other := cfg.Guardrail.For("other.com")
	if other.Concurrency != 8 || other.RatePerSec != 10.5 {
		t.Errorf("缺省域应回退默认护栏: %+v", other)
	}
	if !cfg.Proxy.Enabled {
		t.Error("proxy.enabled 应为 true")
	}
}

// TestParseRuntimeConfigErrors 断言未知 key、类型错误、非法时长、负值被逐项报错。
func TestParseRuntimeConfigErrors(t *testing.T) {
	tests := []struct {
		name     string
		raw      map[string]any
		contains string
	}{
		{"未知顶层 key", map[string]any{"bogus": 1}, "runtime.bogus"},
		{"pool 未知 key", map[string]any{"pool": map[string]any{"nope": 1}}, "runtime.pool.nope"},
		{"max_idle 类型错误", map[string]any{"pool": map[string]any{"max_idle": "x"}}, "runtime.pool.max_idle"},
		{"ttl 非法时长", map[string]any{"pool": map[string]any{"ttl": "banana"}}, "runtime.pool.ttl"},
		{"max_idle 负值", map[string]any{"pool": map[string]any{"max_idle": -1}}, "max_idle"},
		{"pool 非映射", map[string]any{"pool": 42}, "runtime.pool"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := ParseRuntimeConfig(tt.raw)
			if err == nil {
				t.Fatal("期望报错，实际成功")
			}
			if !strings.Contains(err.Error(), tt.contains) {
				t.Errorf("错误信息缺少 %q: %v", tt.contains, err)
			}
		})
	}
}
