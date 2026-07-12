package config

// 覆盖 orchestration-governance 任务 6.1（config spec MODIFIED「配置结构与
// 默认值」）：orchestrator/policy/observability 三个治理段注册为合法顶层 key、
// 结构透传给消费方；空段/缺段是合法的未配置状态（I-6）。

import (
	"strings"
	"testing"
)

// TestEmptyConfigYieldsEmptyGovernanceSections 覆盖 scenario「空配置获得完整
// 默认值」：0 字节配置下三个治理段均为空 = 未配置。
func TestEmptyConfigYieldsEmptyGovernanceSections(t *testing.T) {
	isolate(t)
	path := writeFile(t, t.TempDir(), FileName, "")
	cfg, _, err := Load(path)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if len(cfg.Orchestrator) != 0 || len(cfg.Policy) != 0 || len(cfg.Observability) != 0 {
		t.Errorf("空配置下治理段应为空: orchestrator=%#v policy=%#v observability=%#v",
			cfg.Orchestrator, cfg.Policy, cfg.Observability)
	}
}

// TestGovernanceSectionsAreLegalTopLevelKeys 覆盖 scenario「新增治理段被识别
// 为合法顶层 key」：提供三段任意合法内容不触发"未知顶层字段"快速失败，
// 内容被解析并透传。
func TestGovernanceSectionsAreLegalTopLevelKeys(t *testing.T) {
	isolate(t)
	path := writeFile(t, t.TempDir(), FileName, `
orchestrator:
  queue:
    max_retries: 5
policy:
  sites:
    ecom-x.example:
      concurrency: 3
observability:
  alerts:
    heal_frequency_threshold: 0.5
`)
	cfg, _, err := Load(path)
	if err != nil {
		t.Fatalf("治理段应为合法顶层 key: %v", err)
	}
	queue, ok := cfg.Orchestrator["queue"].(map[string]any)
	if !ok || queue["max_retries"] != 5 {
		t.Errorf("orchestrator 段未透传: %#v", cfg.Orchestrator)
	}
	if _, ok := cfg.Policy["sites"].(map[string]any); !ok {
		t.Errorf("policy 段未透传: %#v", cfg.Policy)
	}
	if _, ok := cfg.Observability["alerts"].(map[string]any); !ok {
		t.Errorf("observability 段未透传: %#v", cfg.Observability)
	}
}

// TestMissingGovernanceSectionsNotAnError 覆盖 scenario「空治理段不视为错误」：
// 配置整体缺失三段时以内置默认正常加载，不报错（I-6）。
func TestMissingGovernanceSectionsNotAnError(t *testing.T) {
	isolate(t)
	path := writeFile(t, t.TempDir(), FileName, "daemon:\n  listen: \"127.0.0.1:7420\"\n")
	cfg, _, err := Load(path)
	if err != nil {
		t.Fatalf("缺失治理段不应报错: %v", err)
	}
	if len(cfg.Orchestrator) != 0 || len(cfg.Policy) != 0 || len(cfg.Observability) != 0 {
		t.Error("缺失治理段应保持空 = 未配置")
	}
}

// TestUnknownTopLevelKeyStillRejected 守护既有约束不被弱化：注册三段之后，
// 其它未知顶层 key 仍触发快速失败。
func TestUnknownTopLevelKeyStillRejected(t *testing.T) {
	isolate(t)
	path := writeFile(t, t.TempDir(), FileName, "governance:\n  foo: 1\n")
	_, _, err := Load(path)
	if err == nil {
		t.Fatal("未注册顶层 key 应快速失败")
	}
	if !strings.Contains(err.Error(), "governance") {
		t.Errorf("错误信息应指出未知 key: %v", err)
	}
}
