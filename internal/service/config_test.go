package service

// 覆盖 tasks 5.1 的段内 schema 校验（spec config MODIFIED 四组 scenario 的
// service-mode 侧）：空段即本地模式不报错、证书字段只接受占位、非法段值
// 启动期快速失败、合法段解析为强类型设置。

import (
	"errors"
	"testing"
	"time"
)

// TestParseConfigEmptyIsLocalMode 覆盖 scenario「空 service 段即本地模式
// 不报错」：nil/空映射解析为未配置 = 本地模式，后端全默认（SQLite/文件）。
func TestParseConfigEmptyIsLocalMode(t *testing.T) {
	for name, section := range map[string]map[string]any{"nil": nil, "empty": {}} {
		t.Run(name, func(t *testing.T) {
			s, err := ParseConfig(section)
			if err != nil {
				t.Fatalf("空 service 段不应报错: %v", err)
			}
			if s.Configured() {
				t.Error("空段应为未配置 = 本地模式")
			}
			if s.Storage.Backend != StorageSQLite {
				t.Errorf("缺省存储后端应为 sqlite: %q", s.Storage.Backend)
			}
			if s.Artifacts.Backend != ArtifactsFile {
				t.Errorf("缺省 artifacts 后端应为本地文件: %q", s.Artifacts.Backend)
			}
		})
	}
}

// TestParseConfigFull 覆盖合法服务化段的强类型解析：mTLS 占位保留、
// 节点清单、Postgres/S3 后端选择、心跳参数。
func TestParseConfigFull(t *testing.T) {
	s, err := ParseConfig(map[string]any{
		"mtls": map[string]any{
			"ca_cert": "%vault:cluster.ca_cert%",
			"cert":    "%vault:cluster.control_cert%",
			"key":     "%vault:cluster.control_key%",
		},
		"cluster": map[string]any{
			"heartbeat_interval": "2s",
			"heartbeat_timeout":  "7s",
			"nodes": []any{
				map[string]any{"id": "node-1", "addr": "10.0.0.5:7500"},
			},
		},
		"storage":        map[string]any{"backend": "postgres", "dsn": "%vault:storage.pg_dsn%"},
		"artifacts":      map[string]any{"backend": "s3", "endpoint": "http://minio.local:9000", "bucket": "praxis", "access_key": "%vault:artifacts.ak%", "secret_key": "%vault:artifacts.sk%"},
		"remote_inbound": true,
	})
	if err != nil {
		t.Fatalf("ParseConfig: %v", err)
	}
	if !s.Configured() {
		t.Error("非空段应为已配置")
	}
	if s.MTLS.CACert != "%vault:cluster.ca_cert%" || !s.MTLS.Configured() {
		t.Errorf("mTLS 占位未按原样保留: %#v", s.MTLS)
	}
	if s.Cluster.HeartbeatInterval != 2*time.Second || s.Cluster.HeartbeatTimeout != 7*time.Second {
		t.Errorf("心跳参数解析错误: %#v", s.Cluster)
	}
	if len(s.Cluster.Nodes) != 1 || s.Cluster.Nodes[0].Addr != "10.0.0.5:7500" {
		t.Errorf("节点清单解析错误: %#v", s.Cluster.Nodes)
	}
	if s.Storage.Backend != StoragePostgres || s.Artifacts.Backend != ArtifactsS3 {
		t.Errorf("后端选择解析错误: storage=%q artifacts=%q", s.Storage.Backend, s.Artifacts.Backend)
	}
	if !s.RemoteInbound {
		t.Error("remote_inbound 未解析")
	}
}

// TestParseConfigCertsPlaceholderOnly 覆盖「证书字段只接受占位」：明文 PEM、
// 文件路径、非法占位一律启动期拒绝（守 I-5）。
func TestParseConfigCertsPlaceholderOnly(t *testing.T) {
	for name, val := range map[string]string{
		"pem":        "-----BEGIN CERTIFICATE-----\nMIIB...",
		"path":       "/etc/praxis/ca.pem",
		"bad-ref":    "%vault:%",
		"not-quoted": "vault:cluster.ca",
	} {
		t.Run(name, func(t *testing.T) {
			_, err := ParseConfig(map[string]any{
				"mtls": map[string]any{"ca_cert": val},
			})
			if !errors.Is(err, ErrInvalidConfig) {
				t.Fatalf("证书字段 %q 应被拒绝（只接受占位），err=%v", val, err)
			}
		})
	}
}

// TestParseConfigUnknownFieldFastFails 覆盖非法段值启动期快速失败：
// 未知字段/非法枚举/非法时长。
func TestParseConfigUnknownFieldFastFails(t *testing.T) {
	cases := map[string]map[string]any{
		"unknown-top":     {"typo_field": true},
		"unknown-cluster": {"cluster": map[string]any{"heart_beat": "5s"}},
		"bad-backend":     {"storage": map[string]any{"backend": "mysql"}},
		"bad-duration":    {"cluster": map[string]any{"heartbeat_interval": "fast"}},
		"pg-needs-dsn":    {"storage": map[string]any{"backend": "postgres"}},
		"s3-needs-bucket": {"artifacts": map[string]any{"backend": "s3"}},
		"s3-plain-secret": {"artifacts": map[string]any{"backend": "s3", "endpoint": "http://x:9000", "bucket": "b", "secret_key": "AKIA-plaintext"}},
		"timeout-le-interval": {"cluster": map[string]any{
			"heartbeat_interval": "10s", "heartbeat_timeout": "10s"}},
	}
	for name, section := range cases {
		t.Run(name, func(t *testing.T) {
			if _, err := ParseConfig(section); !errors.Is(err, ErrInvalidConfig) {
				t.Fatalf("应返回 ErrInvalidConfig, got %v", err)
			}
		})
	}
}

// TestParseConfigClusterRequiresMTLS 覆盖「无 mTLS 不得配置远程面」：
// 节点集群与 remote_inbound 都必须叠加 mTLS 占位（启动期快速失败）。
func TestParseConfigClusterRequiresMTLS(t *testing.T) {
	if _, err := ParseConfig(map[string]any{
		"cluster": map[string]any{"nodes": []any{
			map[string]any{"id": "n1", "addr": "10.0.0.5:7500"},
		}},
	}); !errors.Is(err, ErrInvalidConfig) {
		t.Fatalf("集群无 mTLS 应快速失败, got %v", err)
	}
	if _, err := ParseConfig(map[string]any{
		"remote_inbound": true,
	}); !errors.Is(err, ErrInvalidConfig) {
		t.Fatalf("remote_inbound 无 mTLS 应快速失败, got %v", err)
	}
}
