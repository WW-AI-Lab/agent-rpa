// config.go 解析 `service` 顶层配置段（tasks 5.1，spec config MODIFIED
// 「配置结构与默认值」、design D6）：config 能力只把 `service` 注册为合法
// 顶层 key 并宽松透传，段内 schema 与语义校验由本包（service-mode）拥有。
//
// 段缺省/为空 = 本地模式（UDS/SQLite/本地文件），是合法默认状态（守 I-6/
// 本地优先，design D10）。非法值在启动期报错，不留到运行期。
// 证书/机密字段只接受 %vault:...% 占位，解析期绝不解引用（守 I-5，design D8）。
package service

import (
	"fmt"
	"net"
	"regexp"
	"time"
)

// 心跳缺省值：本地网内 5s 心跳 / 3 个周期超时是保守起点（Open Questions
// 「心跳超时阈值」的实施期标定）。
const (
	DefaultHeartbeatInterval = 5 * time.Second
	DefaultHeartbeatTimeout  = 15 * time.Second
)

// 存储/artifact 后端枚举。缺省即本地后端（SQLite/本地文件）。
const (
	StorageSQLite   = "sqlite"
	StoragePostgres = "postgres"

	ArtifactsFile = "file"
	ArtifactsS3   = "s3"
)

// vaultRefRe 匹配 %vault:<key>% 占位（与 vault broker 的引用格式一致：
// 非空 key、不含空白与 %）。
var vaultRefRe = regexp.MustCompile(`^%vault:[^%\s]+%$`)

// IsVaultRef 报告 s 是否为合法的 %vault:...% 占位引用。
func IsVaultRef(s string) bool { return vaultRefRe.MatchString(s) }

// Settings 是 service 段的强类型形态。零值 = 段缺省 = 本地模式。
type Settings struct {
	configured bool

	Cluster   ClusterSettings
	MTLS      MTLSSettings
	Storage   StorageSettings
	Artifacts ArtifactsSettings

	// RemoteInbound 为 true 时 inbound MCP/gRPC/REST 允许远程暴露——
	// 仍须叠加 daemon.allow_remote 与 mTLS（spec「inbound 接口远程承载演进」，
	// 校验在 ValidateInbound）。
	RemoteInbound bool
}

// ClusterSettings 是多执行节点集群段。
type ClusterSettings struct {
	HeartbeatInterval time.Duration
	HeartbeatTimeout  time.Duration
	// Nodes 是静态节点清单（发现机制的最小形态，不锁编排系统）。
	Nodes []StaticNode
}

// StaticNode 是静态配置的执行节点端点。
type StaticNode struct {
	ID   string
	Addr string // mTLS+TCP 承载地址（host:port）
}

// MTLSSettings 承载 mTLS 证书的 %vault:...% 占位引用（守 I-5）：
// 字段只存占位，运行时经 SecretResolver 解引用、明文仅驻进程内存。
type MTLSSettings struct {
	CACert string // 集群 CA 证书占位
	Cert   string // 本端（控制面）证书占位
	Key    string // 本端私钥占位
}

// Configured 报告三个证书字段是否齐备（mTLS 承载可装配）。
func (m MTLSSettings) Configured() bool {
	return m.CACert != "" && m.Cert != "" && m.Key != ""
}

// StorageSettings 是控制面存储后端选择（spec「控制面存储演进为 Postgres」）。
type StorageSettings struct {
	Backend string // ""|sqlite|postgres；缺省 sqlite
	// DSN 是 Postgres 连接串：接受 %vault:...% 占位（含凭据时必须占位）
	// 或不含机密的明文串（如 trust 认证的本地实例）。
	DSN string
}

// ArtifactsSettings 是 artifacts blob 后端选择（spec「artifacts 演进为对象存储」）。
type ArtifactsSettings struct {
	Backend  string // ""|file|s3；缺省 file
	Endpoint string // S3 兼容端点
	Bucket   string
	Region   string
	// AccessKey/SecretKey 只接受 %vault:...% 占位（守 I-5）。
	AccessKey string
	SecretKey string
}

// Configured 报告 service 段是否有内容。false = 本地模式（守 I-6）。
func (s Settings) Configured() bool { return s.configured }

// ParseConfig 从 config 的 service 宽松映射解析强类型设置。
// 段缺失/为空是合法状态（本地模式全默认）；未知字段与非法值启动期报错。
func ParseConfig(section map[string]any) (Settings, error) {
	s := Settings{
		Cluster: ClusterSettings{
			HeartbeatInterval: DefaultHeartbeatInterval,
			HeartbeatTimeout:  DefaultHeartbeatTimeout,
		},
		Storage:   StorageSettings{Backend: StorageSQLite},
		Artifacts: ArtifactsSettings{Backend: ArtifactsFile},
	}
	if len(section) == 0 {
		return s, nil
	}
	s.configured = true
	for key, v := range section {
		var err error
		switch key {
		case "cluster":
			err = s.parseCluster(v)
		case "mtls":
			err = s.parseMTLS(v)
		case "storage":
			err = s.parseStorage(v)
		case "artifacts":
			err = s.parseArtifacts(v)
		case "remote_inbound":
			b, ok := v.(bool)
			if !ok {
				err = fmt.Errorf("%w: service.remote_inbound 必须是布尔值", ErrInvalidConfig)
			}
			s.RemoteInbound = b
		default:
			// 未知字段报错：与 config「未知顶层字段报错」同一防拼写漂移取舍。
			err = fmt.Errorf("%w: service 段含未知字段 %q", ErrInvalidConfig, key)
		}
		if err != nil {
			return s, err
		}
	}
	if err := s.validate(); err != nil {
		return s, err
	}
	return s, nil
}

func (s *Settings) parseCluster(v any) error {
	m, ok := asMap(v)
	if !ok {
		return fmt.Errorf("%w: service.cluster 必须是映射", ErrInvalidConfig)
	}
	for key, val := range m {
		switch key {
		case "heartbeat_interval":
			d, err := durationValue(val)
			if err != nil {
				return fmt.Errorf("%w: service.cluster.heartbeat_interval: %v", ErrInvalidConfig, err)
			}
			s.Cluster.HeartbeatInterval = d
		case "heartbeat_timeout":
			d, err := durationValue(val)
			if err != nil {
				return fmt.Errorf("%w: service.cluster.heartbeat_timeout: %v", ErrInvalidConfig, err)
			}
			s.Cluster.HeartbeatTimeout = d
		case "nodes":
			list, ok := val.([]any)
			if !ok {
				return fmt.Errorf("%w: service.cluster.nodes 必须是列表", ErrInvalidConfig)
			}
			for i, item := range list {
				node, err := parseStaticNode(item)
				if err != nil {
					return fmt.Errorf("%w: service.cluster.nodes[%d]: %v", ErrInvalidConfig, i, err)
				}
				s.Cluster.Nodes = append(s.Cluster.Nodes, node)
			}
		default:
			return fmt.Errorf("%w: service.cluster 含未知字段 %q", ErrInvalidConfig, key)
		}
	}
	return nil
}

func parseStaticNode(v any) (StaticNode, error) {
	m, ok := asMap(v)
	if !ok {
		return StaticNode{}, fmt.Errorf("节点必须是映射")
	}
	var node StaticNode
	for key, val := range m {
		str, isStr := val.(string)
		switch key {
		case "id":
			if !isStr || str == "" {
				return node, fmt.Errorf("id 必须是非空字符串")
			}
			node.ID = str
		case "addr":
			if !isStr {
				return node, fmt.Errorf("addr 必须是字符串")
			}
			if _, _, err := net.SplitHostPort(str); err != nil {
				return node, fmt.Errorf("addr %q 不是合法的 host:port: %v", str, err)
			}
			node.Addr = str
		default:
			return node, fmt.Errorf("含未知字段 %q", key)
		}
	}
	if node.ID == "" || node.Addr == "" {
		return node, fmt.Errorf("id 与 addr 均为必填")
	}
	return node, nil
}

// parseMTLS 只接受 %vault:...% 占位——证书/私钥明文（PEM 内容或文件路径）
// 一律启动期拒绝（守 I-5：机密只进 Vault，解析期不解引用）。
func (s *Settings) parseMTLS(v any) error {
	m, ok := asMap(v)
	if !ok {
		return fmt.Errorf("%w: service.mtls 必须是映射", ErrInvalidConfig)
	}
	for key, val := range m {
		str, isStr := val.(string)
		if !isStr || !IsVaultRef(str) {
			return fmt.Errorf("%w: service.mtls.%s 只接受 %%vault:...%% 占位引用（守 I-5），不接受明文", ErrInvalidConfig, key)
		}
		switch key {
		case "ca_cert":
			s.MTLS.CACert = str
		case "cert":
			s.MTLS.Cert = str
		case "key":
			s.MTLS.Key = str
		default:
			return fmt.Errorf("%w: service.mtls 含未知字段 %q", ErrInvalidConfig, key)
		}
	}
	return nil
}

func (s *Settings) parseStorage(v any) error {
	m, ok := asMap(v)
	if !ok {
		return fmt.Errorf("%w: service.storage 必须是映射", ErrInvalidConfig)
	}
	for key, val := range m {
		str, isStr := val.(string)
		switch key {
		case "backend":
			if !isStr || (str != StorageSQLite && str != StoragePostgres) {
				return fmt.Errorf("%w: service.storage.backend 合法取值为 %s|%s", ErrInvalidConfig, StorageSQLite, StoragePostgres)
			}
			s.Storage.Backend = str
		case "dsn":
			if !isStr {
				return fmt.Errorf("%w: service.storage.dsn 必须是字符串", ErrInvalidConfig)
			}
			s.Storage.DSN = str
		default:
			return fmt.Errorf("%w: service.storage 含未知字段 %q", ErrInvalidConfig, key)
		}
	}
	return nil
}

func (s *Settings) parseArtifacts(v any) error {
	m, ok := asMap(v)
	if !ok {
		return fmt.Errorf("%w: service.artifacts 必须是映射", ErrInvalidConfig)
	}
	for key, val := range m {
		str, isStr := val.(string)
		if !isStr {
			return fmt.Errorf("%w: service.artifacts.%s 必须是字符串", ErrInvalidConfig, key)
		}
		switch key {
		case "backend":
			if str != ArtifactsFile && str != ArtifactsS3 {
				return fmt.Errorf("%w: service.artifacts.backend 合法取值为 %s|%s", ErrInvalidConfig, ArtifactsFile, ArtifactsS3)
			}
			s.Artifacts.Backend = str
		case "endpoint":
			s.Artifacts.Endpoint = str
		case "bucket":
			s.Artifacts.Bucket = str
		case "region":
			s.Artifacts.Region = str
		case "access_key", "secret_key":
			// 对象存储凭据是机密：只接受占位（守 I-5）。
			if !IsVaultRef(str) {
				return fmt.Errorf("%w: service.artifacts.%s 只接受 %%vault:...%% 占位引用（守 I-5）", ErrInvalidConfig, key)
			}
			if key == "access_key" {
				s.Artifacts.AccessKey = str
			} else {
				s.Artifacts.SecretKey = str
			}
		default:
			return fmt.Errorf("%w: service.artifacts 含未知字段 %q", ErrInvalidConfig, key)
		}
	}
	return nil
}

// validate 做跨字段一致性校验（启动期快速失败）。
func (s *Settings) validate() error {
	if s.Cluster.HeartbeatInterval <= 0 {
		return fmt.Errorf("%w: service.cluster.heartbeat_interval 必须为正时长", ErrInvalidConfig)
	}
	if s.Cluster.HeartbeatTimeout <= s.Cluster.HeartbeatInterval {
		return fmt.Errorf("%w: service.cluster.heartbeat_timeout 必须大于 heartbeat_interval", ErrInvalidConfig)
	}
	if s.Storage.Backend == StoragePostgres && s.Storage.DSN == "" {
		return fmt.Errorf("%w: service.storage.backend=postgres 需要 service.storage.dsn", ErrInvalidConfig)
	}
	if s.Artifacts.Backend == ArtifactsS3 {
		if s.Artifacts.Endpoint == "" || s.Artifacts.Bucket == "" {
			return fmt.Errorf("%w: service.artifacts.backend=s3 需要 endpoint 与 bucket", ErrInvalidConfig)
		}
	}
	// 集群节点/远程 inbound 都要求 mTLS 承载在场：无 mTLS 不对任何
	// 非 loopback 面暴露（spec「mTLS 双向鉴权」「inbound 接口远程承载演进」）。
	if len(s.Cluster.Nodes) > 0 && !s.MTLS.Configured() {
		return fmt.Errorf("%w: 配置执行节点集群必须同时配置 service.mtls（ca_cert/cert/key 占位）", ErrInvalidConfig)
	}
	if s.RemoteInbound && !s.MTLS.Configured() {
		return fmt.Errorf("%w: service.remote_inbound 必须叠加 service.mtls（%v）", ErrInvalidConfig, ErrMTLSRequired)
	}
	return nil
}

func asMap(v any) (map[string]any, bool) {
	m, ok := v.(map[string]any)
	return m, ok
}

func durationValue(v any) (time.Duration, error) {
	str, ok := v.(string)
	if !ok {
		return 0, fmt.Errorf("必须是时长字符串（如 \"5s\"）")
	}
	d, err := time.ParseDuration(str)
	if err != nil {
		return 0, fmt.Errorf("非法时长 %q: %v", str, err)
	}
	if d <= 0 {
		return 0, fmt.Errorf("必须为正时长，当前 %s", str)
	}
	return d, nil
}
