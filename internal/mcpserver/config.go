// config.go 解析 adapters.mcp 配置子段（mcp-agent-interface 任务 1.2，
// design D10）：消费 M0 config 预留的 adapters 顶层占位段的宽松映射，
// 不新增 config 顶层段；段内 schema 归 mcp-server spec 拥有。
//
// 缺省值冻结（design Open Questions 的实施首任务决议）：enabled 缺省 true、
// listen 缺省 loopback 127.0.0.1:7421（daemon 7420 的相邻端口）、UDS 可配
// （配置后优先于 TCP）、会话容量上界 64、Run 归属映射上界 1024。
package mcpserver

import (
	"fmt"
	"net"
)

// 缺省值（spec「inbound MCP Server 组件与占位替换」）。
const (
	DefaultListen      = "127.0.0.1:7421"
	DefaultMaxSessions = 64
	DefaultMaxRuns     = 1024
	// DefaultAdapterName 是会话对应的 mcp-server-inbound 类型适配器注册名
	// 缺省值（cognition-port delta：AdapterName 指向该会话的回调适配器；
	// 真实适配器注册随 agent-driver-adapters 落地，名字先行冻结）。
	DefaultAdapterName = "mcp-inbound"
)

// Config 是 adapters.mcp 子段的强类型形态。
type Config struct {
	Enabled bool
	// Listen 是 loopback TCP 端点；UDS 非空时被忽略。
	Listen string
	// UDS 是 Unix Domain Socket 路径（本机更强隔离，可选）。
	UDS         string
	MaxSessions int
	MaxRuns     int
	AdapterName string
}

// ParseConfig 从 config 的 adapters 宽松映射解析 mcp 子段。
// adapters 缺失/无 mcp 子段是合法状态（全缺省，enabled）；非法值在启动期
// 报错，不留到运行期（对齐 cognition/runtime 段的既定模式）。
func ParseConfig(adapters map[string]any) (Config, error) {
	cfg := Config{
		Enabled:     true,
		Listen:      DefaultListen,
		MaxSessions: DefaultMaxSessions,
		MaxRuns:     DefaultMaxRuns,
		AdapterName: DefaultAdapterName,
	}
	raw, ok := adapters["mcp"]
	if !ok || raw == nil {
		return cfg, nil
	}
	section, ok := raw.(map[string]any)
	if !ok {
		return cfg, fmt.Errorf("mcpserver: adapters.mcp 必须是映射")
	}
	for key, v := range section {
		switch key {
		case "enabled":
			b, ok := v.(bool)
			if !ok {
				return cfg, fmt.Errorf("mcpserver: adapters.mcp.enabled 必须是布尔值")
			}
			cfg.Enabled = b
		case "listen":
			s, ok := v.(string)
			if !ok {
				return cfg, fmt.Errorf("mcpserver: adapters.mcp.listen 必须是字符串")
			}
			cfg.Listen = s
		case "uds":
			s, ok := v.(string)
			if !ok {
				return cfg, fmt.Errorf("mcpserver: adapters.mcp.uds 必须是字符串")
			}
			cfg.UDS = s
		case "max_sessions":
			n, ok := intValue(v)
			if !ok || n <= 0 {
				return cfg, fmt.Errorf("mcpserver: adapters.mcp.max_sessions 必须是正整数")
			}
			cfg.MaxSessions = n
		case "max_runs":
			n, ok := intValue(v)
			if !ok || n <= 0 {
				return cfg, fmt.Errorf("mcpserver: adapters.mcp.max_runs 必须是正整数")
			}
			cfg.MaxRuns = n
		case "adapter_name":
			s, ok := v.(string)
			if !ok || s == "" {
				return cfg, fmt.Errorf("mcpserver: adapters.mcp.adapter_name 必须是非空字符串")
			}
			cfg.AdapterName = s
		default:
			// 未知字段报错：与 config「未知顶层字段报错」同一防拼写漂移取舍。
			return cfg, fmt.Errorf("mcpserver: adapters.mcp 含未知字段 %q", key)
		}
	}
	if err := cfg.validate(); err != nil {
		return cfg, err
	}
	return cfg, nil
}

// validate 强制监听端点约束：loopback TCP 或 UDS，非本机监听属 M6
// service-mode-multinode 范围（spec：不提前开洞）。
func (c Config) validate() error {
	if !c.Enabled || c.UDS != "" {
		return nil
	}
	host, _, err := net.SplitHostPort(c.Listen)
	if err != nil {
		return fmt.Errorf("mcpserver: 非法监听端点 %q: %w", c.Listen, err)
	}
	if host == "localhost" {
		return nil
	}
	ip := net.ParseIP(host)
	if ip == nil || !ip.IsLoopback() {
		return fmt.Errorf("mcpserver: 监听端点 %q 不是 loopback——非本机监听属 M6 服务化范围", c.Listen)
	}
	return nil
}

// intValue 兼容 YAML 宽松映射的整数形态。
func intValue(v any) (int, bool) {
	switch n := v.(type) {
	case int:
		return n, true
	case int64:
		return int(n), true
	case float64:
		if n != float64(int(n)) {
			return 0, false
		}
		return int(n), true
	default:
		return 0, false
	}
}
