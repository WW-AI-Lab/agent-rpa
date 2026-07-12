// Package config 拥有 praxis.config 的定位、解析、校验与默认值。
// 只读文件与环境变量，不持有运行态（design.md 边界约定）。
package config

import (
	"fmt"
	"time"

	"gopkg.in/yaml.v3"
)

// 内置默认值（spec「配置结构与默认值」）。
const (
	DefaultListen          = "127.0.0.1:7420"
	DefaultShutdownTimeout = 10 * time.Second
	DefaultLogFormat       = "text"
	DefaultLogLevel        = "info"
)

// 枚举合法取值集合导出为单一真理之源：校验错误信息与后续 daemon 变更共用，
// 避免两处漂移。
var (
	LogFormats = []string{"text", "json"}
	LogLevels  = []string{"debug", "info", "warn", "error"}
)

// Config 是 praxis.config 的顶层结构。全部段可省略，缺省用内置默认值。
type Config struct {
	Daemon DaemonConfig `yaml:"daemon"`

	// cognition/adapters/vault/runtime 是宽松占位段：保留原始映射、不定义强类型
	// 字段，避免提前冻结未来变更的契约（design.md 风险项）。段内出现的
	// %vault:...% 占位符在解析阶段原样透传、绝不解引用（I-5 入口约束）。
	// runtime 段由 internal/transport 的 ParseRuntimeConfig 解析为强类型
	// 会话池/护栏/代理配置（browser-runtime-lifecycle 任务 1.3）。
	Cognition map[string]any `yaml:"cognition"`
	Adapters  map[string]any `yaml:"adapters"`
	Vault     map[string]any `yaml:"vault"`
	Runtime   map[string]any `yaml:"runtime"`

	// orchestrator/policy/observability 是 M4 orchestration-governance 注册的
	// 治理段（config spec MODIFIED「配置结构与默认值」）：config 只把它们
	// 注册为合法顶层 key 并结构透传，详细 schema 与语义校验由对应 capability
	// 拥有（对称于 cognition/runtime 的既定模式，design D6）。默认空 =
	// 未配置的合法状态（守 I-6）。
	Orchestrator  map[string]any `yaml:"orchestrator"`
	Policy        map[string]any `yaml:"policy"`
	Observability map[string]any `yaml:"observability"`

	// service 是 M6 service-mode-multinode 注册的服务化演进段（config spec
	// MODIFIED「配置结构与默认值」）：宽松透传，段内 schema（mTLS 证书
	// %vault:...% 占位、节点集群/发现、存储后端选择、远程 inbound 开关）归
	// service-mode 拥有（internal/service.ParseConfig）。默认空 = 本地模式
	// （UDS/SQLite/本地文件），不是错误（守 I-6/本地优先）。
	Service map[string]any `yaml:"service"`
}

// DaemonConfig 是 daemon 段。
type DaemonConfig struct {
	Listen          string    `yaml:"listen"`
	ShutdownTimeout Duration  `yaml:"shutdown_timeout"`
	AllowRemote     bool      `yaml:"allow_remote"`
	Log             LogConfig `yaml:"log"`
}

// LogConfig 是 daemon.log 段。
type LogConfig struct {
	Format string `yaml:"format"`
	Level  string `yaml:"level"`
}

// Duration 包装 time.Duration：yaml.v3 无法把 "10s" 这类人类可读时长
// 直接解码进 time.Duration（底层是 int64），需要自定义解码。
type Duration time.Duration

// Duration 返回标准库类型，供 main 装配直接消费。
func (d Duration) Duration() time.Duration { return time.Duration(d) }

func (d *Duration) UnmarshalYAML(node *yaml.Node) error {
	var raw string
	if err := node.Decode(&raw); err != nil {
		return fmt.Errorf("行 %d: 时长必须是字符串（如 \"10s\"）", node.Line)
	}
	parsed, err := time.ParseDuration(raw)
	if err != nil {
		return fmt.Errorf("行 %d: 非法时长 %q: %w", node.Line, raw, err)
	}
	*d = Duration(parsed)
	return nil
}

// Default 返回内置默认配置。占位段保持 nil，即「未配置」的合法状态（I-6）。
func Default() *Config {
	return &Config{
		Daemon: DaemonConfig{
			Listen:          DefaultListen,
			ShutdownTimeout: Duration(DefaultShutdownTimeout),
			Log: LogConfig{
				Format: DefaultLogFormat,
				Level:  DefaultLogLevel,
			},
		},
	}
}

// CognitionConfigured 报告 cognition 段是否有内容。为空/缺失不是错误，
// daemon 必须照常启动（I-6）；此方法供 /statusz 汇报 cognition.configured。
func (c *Config) CognitionConfigured() bool {
	return len(c.Cognition) > 0
}
