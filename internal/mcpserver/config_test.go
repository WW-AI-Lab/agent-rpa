package mcpserver

// adapters.mcp 配置解析单测（mcp-agent-interface 任务 1.2 完成标准：
// 缺省/禁用/非法端点三组）。

import (
	"context"
	"errors"
	"net"
	"strings"
	"testing"

	"github.com/WW-AI-Lab/Agent-RPA/internal/agenttools"
)

// Scenario: adapters 段缺失/无 mcp 子段时全部缺省（enabled + loopback）。
func TestParseConfigDefaults(t *testing.T) {
	for name, adapters := range map[string]map[string]any{
		"adapters 为 nil": nil,
		"adapters 为空映射":  {},
		"mcp 子段为 nil":    {"mcp": nil},
		"其它子段不干扰 mcp 缺省": {"cursor": map[string]any{"foo": "bar"}},
	} {
		t.Run(name, func(t *testing.T) {
			cfg, err := ParseConfig(adapters)
			if err != nil {
				t.Fatalf("ParseConfig: %v", err)
			}
			if !cfg.Enabled {
				t.Error("enabled 缺省必须为 true")
			}
			if cfg.Listen != DefaultListen {
				t.Errorf("listen = %q, want %q", cfg.Listen, DefaultListen)
			}
			if cfg.MaxSessions != DefaultMaxSessions || cfg.MaxRuns != DefaultMaxRuns {
				t.Errorf("容量缺省 = (%d, %d), want (%d, %d)",
					cfg.MaxSessions, cfg.MaxRuns, DefaultMaxSessions, DefaultMaxRuns)
			}
			if cfg.AdapterName != DefaultAdapterName {
				t.Errorf("adapter_name = %q, want %q", cfg.AdapterName, DefaultAdapterName)
			}
		})
	}
}

// Scenario: 显式禁用解析生效，且组件 Start 成功但不监听（I-6）。
func TestParseConfigDisabled(t *testing.T) {
	cfg, err := ParseConfig(map[string]any{"mcp": map[string]any{"enabled": false}})
	if err != nil {
		t.Fatalf("ParseConfig: %v", err)
	}
	if cfg.Enabled {
		t.Fatal("enabled = true, want false")
	}

	comp := New(cfg, agenttools.NewRegistry())
	ctx := context.Background()
	if err := comp.Start(ctx); err != nil {
		t.Fatalf("禁用配置下 Start 必须成功: %v", err)
	}
	if comp.Endpoint() != "" {
		t.Errorf("禁用时不得监听任何端点，got %q", comp.Endpoint())
	}
	if err := comp.Stop(ctx); err != nil {
		t.Fatalf("Stop: %v", err)
	}
}

// Scenario: 非法端点在解析期报错（非 loopback / 端点格式非法 / 未知字段 /
// 非法类型），不留到运行期。
func TestParseConfigInvalid(t *testing.T) {
	cases := map[string]map[string]any{
		"非 loopback 监听": {"mcp": map[string]any{"listen": "0.0.0.0:7421"}},
		"公网地址监听":        {"mcp": map[string]any{"listen": "203.0.113.7:7421"}},
		"端点缺端口":         {"mcp": map[string]any{"listen": "127.0.0.1"}},
		"enabled 非布尔":   {"mcp": map[string]any{"enabled": "yes"}},
		"未知字段":          {"mcp": map[string]any{"listne": "127.0.0.1:7421"}},
		"容量非正":          {"mcp": map[string]any{"max_sessions": 0}},
		"mcp 子段非映射":     {"mcp": "loopback"},
	}
	for name, adapters := range cases {
		t.Run(name, func(t *testing.T) {
			if _, err := ParseConfig(adapters); err == nil {
				t.Error("期望解析报错，got nil")
			}
		})
	}
}

// Scenario: UDS 配置合法且优先于 TCP；localhost 与 127.0.0.1 均视为 loopback。
func TestParseConfigListenVariants(t *testing.T) {
	cfg, err := ParseConfig(map[string]any{"mcp": map[string]any{
		"listen": "localhost:7421",
	}})
	if err != nil {
		t.Fatalf("localhost 应视为 loopback: %v", err)
	}
	if cfg.Listen != "localhost:7421" {
		t.Errorf("listen = %q", cfg.Listen)
	}

	cfg, err = ParseConfig(map[string]any{"mcp": map[string]any{
		// UDS 配置时不校验 listen 形态（被忽略）。
		"uds":    "/tmp/praxis-mcp-test.sock",
		"listen": "0.0.0.0:1",
	}})
	if err != nil {
		t.Fatalf("UDS 配置应合法: %v", err)
	}
	if cfg.UDS == "" {
		t.Error("UDS 未生效")
	}
}

// Scenario: 监听端点被占用导致 Start 失败（daemon 据此中止启动）。
func TestStartFailsOnOccupiedPort(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("占位监听失败: %v", err)
	}
	defer ln.Close()

	cfg := Config{Enabled: true, Listen: ln.Addr().String(),
		MaxSessions: 4, MaxRuns: 8, AdapterName: DefaultAdapterName}
	comp := New(cfg, agenttools.NewRegistry())
	err = comp.Start(context.Background())
	if err == nil {
		comp.Stop(context.Background())
		t.Fatal("端口被占用时 Start 必须失败")
	}
	if !strings.Contains(err.Error(), "监听") {
		t.Errorf("错误信息应指明监听失败: %v", err)
	}
}

// Scenario: Start 监听成功、Stop 释放监听且幂等（无资源泄漏）。
func TestStartStopLifecycle(t *testing.T) {
	cfg := Config{Enabled: true, Listen: "127.0.0.1:0",
		MaxSessions: 4, MaxRuns: 8, AdapterName: DefaultAdapterName}
	comp := New(cfg, agenttools.NewRegistry())
	ctx := context.Background()
	if err := comp.Start(ctx); err != nil {
		t.Fatalf("Start: %v", err)
	}
	addr := comp.Endpoint()
	if addr == "" {
		t.Fatal("Start 后必须有监听端点")
	}
	if err := comp.Stop(ctx); err != nil {
		t.Fatalf("Stop: %v", err)
	}
	// 端口已释放：同端点可再次监听。
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		t.Fatalf("Stop 后端点未释放: %v", err)
	}
	ln.Close()
	if err := comp.Stop(ctx); err != nil {
		t.Fatalf("Stop 必须幂等: %v", err)
	}
	if s, r := comp.Sessions().Counts(); s != 0 || r != 0 {
		t.Errorf("Stop 后会话表必须清空, got (%d, %d)", s, r)
	}

	var errCap error = ErrSessionCapacity
	if !errors.Is(errCap, ErrSessionCapacity) {
		t.Error("哨兵错误身份必须稳定")
	}
}
