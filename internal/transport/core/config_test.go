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
			// runtime.driver 缺省 = 无驱动空池（I-6）：Enabled=false、Kind=cdp。
			if cfg.Driver.Enabled {
				t.Error("driver.enabled 默认应为 false（无驱动空池，I-6）")
			}
			if cfg.Driver.Kind != DefaultDriverKind {
				t.Errorf("driver.kind 默认应为 %q，实际 %q", DefaultDriverKind, cfg.Driver.Kind)
			}
		})
	}
}

// TestParseDriverConfig 覆盖 runtime.driver 解析三分支（缺省禁用/启用合法/
// 启用但定位字段缺失=报错），对应 spec「runtime.driver 配置子段与默认无驱动」。
func TestParseDriverConfig(t *testing.T) {
	t.Run("启用且字段合法", func(t *testing.T) {
		raw := map[string]any{
			"driver": map[string]any{
				"enabled":     true,
				"kind":        "cdp",
				"venv_python": "/repo/drivers/driver-cdp/.venv/bin/python",
				"chrome_path": "/Applications/Google Chrome.app/Contents/MacOS/Google Chrome",
				"args":        []any{"-m", "driver_cdp"},
				"tier_map":    map[string]any{"T2": "cdp"},
			},
		}
		cfg, err := ParseRuntimeConfig(raw)
		if err != nil {
			t.Fatalf("合法驱动配置不应报错: %v", err)
		}
		d := cfg.Driver
		if !d.Enabled || d.Kind != "cdp" || d.VenvPython == "" || d.ChromePath == "" {
			t.Errorf("driver 解析错误: %+v", d)
		}
		if len(d.Args) != 2 || d.Args[0] != "-m" {
			t.Errorf("driver.args 解析错误: %+v", d.Args)
		}
		if d.TierMap["T2"] != "cdp" {
			t.Errorf("driver.tier_map 解析错误: %+v", d.TierMap)
		}
		if !d.DriverLocated() {
			t.Error("DriverLocated 应为 true（给出了 venv_python）")
		}
	})

	t.Run("命令定位方式", func(t *testing.T) {
		raw := map[string]any{
			"driver": map[string]any{"enabled": true, "command": "/usr/local/bin/driver-cdp"},
		}
		cfg, err := ParseRuntimeConfig(raw)
		if err != nil {
			t.Fatalf("command 定位方式不应报错: %v", err)
		}
		if cfg.Driver.Command == "" || !cfg.Driver.DriverLocated() {
			t.Errorf("command 定位解析错误: %+v", cfg.Driver)
		}
	})

	errTests := []struct {
		name     string
		raw      map[string]any
		contains string
	}{
		{
			"启用但定位字段缺失",
			map[string]any{"driver": map[string]any{"enabled": true}},
			"缺少驱动定位字段",
		},
		{
			"禁用时 venv 与 command 仍冲突",
			map[string]any{"driver": map[string]any{
				"enabled": false, "venv_python": "/venv/bin/python", "command": "/bin/driver-cdp",
			}},
			"venv_python 与 command 互斥",
		},
		{
			"启用但 kind 不支持",
			map[string]any{"driver": map[string]any{"enabled": true, "command": "x", "kind": "patchright"}},
			"暂不支持的驱动种类",
		},
		{
			"driver 未知 key",
			map[string]any{"driver": map[string]any{"bogus": 1}},
			"runtime.driver.bogus",
		},
		{
			"enabled 类型错误",
			map[string]any{"driver": map[string]any{"enabled": "yes"}},
			"runtime.driver.enabled",
		},
		{
			"tier_map 不支持其它档位",
			map[string]any{"driver": map[string]any{
				"enabled": true, "command": "x", "tier_map": map[string]any{"T1": "cdp"},
			}},
			"runtime.driver.tier_map.T1",
		},
		{
			"tier_map T2 不支持其它驱动",
			map[string]any{"driver": map[string]any{
				"enabled": true, "command": "x", "tier_map": map[string]any{"T2": "patchright"},
			}},
			"当前仅允许 \"cdp\"",
		},
	}
	for _, tt := range errTests {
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

	t.Run("禁用时定位字段缺失不报错", func(t *testing.T) {
		raw := map[string]any{"driver": map[string]any{"enabled": false}}
		if _, err := ParseRuntimeConfig(raw); err != nil {
			t.Fatalf("禁用驱动即使无定位字段也应通过（空池形态，I-6）: %v", err)
		}
	})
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
