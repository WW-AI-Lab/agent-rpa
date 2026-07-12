package config

// 覆盖 service-mode-multinode 任务 5.1（config spec MODIFIED「配置结构与
// 默认值」）：`service` 段注册为合法顶层 key、结构透传给 service-mode 消费；
// 段缺省/空 = 本地模式，是合法默认状态（守 I-6/本地优先）。

import (
	"strings"
	"testing"
)

// TestEmptyConfigYieldsEmptyServiceSection 覆盖 scenario「空配置获得完整
// 默认值」：0 字节配置下 service 段为空 = 本地模式。
func TestEmptyConfigYieldsEmptyServiceSection(t *testing.T) {
	isolate(t)
	path := writeFile(t, t.TempDir(), FileName, "")
	cfg, _, err := Load(path)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if len(cfg.Service) != 0 {
		t.Errorf("空配置下 service 段应为空（本地模式）: %#v", cfg.Service)
	}
}

// TestServiceSectionIsLegalTopLevelKey 覆盖 scenario「service 段被识别为
// 合法顶层 key」：提供 mTLS 占位/集群/存储后端内容不触发"未知顶层字段"
// 快速失败，内容被解析并透传（证书字段解析期原样保留占位，不解引用）。
func TestServiceSectionIsLegalTopLevelKey(t *testing.T) {
	isolate(t)
	path := writeFile(t, t.TempDir(), FileName, `
service:
  mtls:
    ca_cert: "%vault:cluster.ca_cert%"
    cert: "%vault:cluster.control_cert%"
    key: "%vault:cluster.control_key%"
  cluster:
    nodes:
      - id: node-1
        addr: "10.0.0.5:7500"
  storage:
    backend: postgres
    dsn: "%vault:storage.pg_dsn%"
`)
	cfg, _, err := Load(path)
	if err != nil {
		t.Fatalf("service 段应为合法顶层 key: %v", err)
	}
	mtls, ok := cfg.Service["mtls"].(map[string]any)
	if !ok {
		t.Fatalf("service.mtls 未透传: %#v", cfg.Service)
	}
	// I-5 入口约束：占位符解析阶段原样透传、绝不解引用。
	if mtls["ca_cert"] != "%vault:cluster.ca_cert%" {
		t.Errorf("证书占位应原样保留: %#v", mtls["ca_cert"])
	}
	if _, ok := cfg.Service["cluster"].(map[string]any); !ok {
		t.Errorf("service.cluster 段未透传: %#v", cfg.Service)
	}
	if _, ok := cfg.Service["storage"].(map[string]any); !ok {
		t.Errorf("service.storage 段未透传: %#v", cfg.Service)
	}
}

// TestMissingServiceSectionNotAnError 覆盖 scenario「空 service 段即本地
// 模式不报错」：配置整体缺失 service 段时以内置默认正常加载（本地模式）。
func TestMissingServiceSectionNotAnError(t *testing.T) {
	isolate(t)
	path := writeFile(t, t.TempDir(), FileName, "daemon:\n  listen: \"127.0.0.1:7420\"\n")
	cfg, _, err := Load(path)
	if err != nil {
		t.Fatalf("缺失 service 段不应报错（本地模式）: %v", err)
	}
	if len(cfg.Service) != 0 {
		t.Error("缺失 service 段应保持空 = 本地模式")
	}
}

// TestServiceRegistrationKeepsUnknownKeyRejection 守护既有约束不被弱化：
// 注册 service 段之后，其它未知顶层 key 仍触发快速失败。
func TestServiceRegistrationKeepsUnknownKeyRejection(t *testing.T) {
	isolate(t)
	path := writeFile(t, t.TempDir(), FileName, "servicemode:\n  foo: 1\n")
	_, _, err := Load(path)
	if err == nil {
		t.Fatal("未注册顶层 key 应快速失败")
	}
	if !strings.Contains(err.Error(), "servicemode") {
		t.Errorf("错误信息应指出未知 key: %v", err)
	}
}
