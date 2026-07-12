// cognition.go 是 agent-driver-adapters（M5）的 daemon 装配层（tasks 6.1）：
// 把 cognition 占位组件替换为真实装配——adapters 注册表/工厂注入、
// inbound 桩作为会话源、审计落 daemon 结构化日志、Probe 告警不阻断启动。
// SecretResolver 缺省桥接 M4 vault Secret Broker（生产语义）；显式设置
// PRAXIS_COGNITION_DEV_SECRETS=1 时切换为 dev-only 环境变量映射实现
// （本地开发/手动验收用，命名显式标注防误用）。
package main

import (
	"context"
	"log/slog"
	"os"

	"github.com/WW-AI-Lab/Agent-RPA/internal/cognition"
	"github.com/WW-AI-Lab/Agent-RPA/internal/cognition/adapters"
	"github.com/WW-AI-Lab/Agent-RPA/internal/vault"
)

// assembleCognition 构造装配完整的 cognition 组件。
// sessions 传 inbound MCP 桩（M5 mcp-agent-interface 落地真实会话表后，
// 同一注入点换成真实会话源即可，attached 路由与 Cursor 回调适配器零改动——
// tasks 6.2 的跨 change gate 接线位）。
func assembleCognition(
	settings *cognition.CognitionSettings,
	sessions cognition.CallerSessionSource,
	broker *vault.Broker,
	logger *slog.Logger,
) *cognition.Service {
	var secrets adapters.SecretResolver = brokerSecrets{broker: broker}
	if os.Getenv("PRAXIS_COGNITION_DEV_SECRETS") == "1" {
		logger.Warn("cognition secrets resolver is DEV-ONLY env mapping; do not use in production",
			"component", "cognition")
		secrets = adapters.NewDevEnvSecretResolver()
	}

	deps := adapters.Deps{Secrets: secrets}
	factory := func(cfg cognition.AdapterConfig) (cognition.Adapter, error) {
		return adapters.New(cfg.Type, deps)
	}

	return cognition.New(
		cognition.WithSettings(settings),
		cognition.WithAdapterRuntime(adapters.NewRegistry(), factory),
		cognition.WithSessions(sessions),
		cognition.WithAudit(slogAudit{logger: logger}),
		cognition.WithAssemblyAlert(func(name string, err error) {
			logger.Warn("cognition adapter degraded at startup",
				"component", "cognition", "adapter", name, "error", err)
		}),
	)
}

// brokerSecrets 把 M4 vault Secret Broker 桥接为 adapters.SecretResolver
// 消费端口：明文只在出站调用构造瞬间经此返回，Broker 自动登记 Redactor
// 保证出口脱敏（I-5）。
type brokerSecrets struct{ broker *vault.Broker }

var _ adapters.SecretResolver = brokerSecrets{}

func (b brokerSecrets) Resolve(ref string) (string, error) {
	return b.broker.Resolve(context.Background(), ref)
}

// slogAudit 把认知审计条目落 daemon 结构化日志（I-4 计量可见的最低形态；
// 持久化落 Run Store 的观测面归 M4/后续治理演进）。条目内容按契约只含
// %vault:...% 占位，不经二次脱敏。
type slogAudit struct{ logger *slog.Logger }

var _ cognition.AuditRecorder = slogAudit{}

func (a slogAudit) Record(e cognition.AuditEntry) {
	a.logger.Info("cognition audit",
		"component", "cognition",
		"adapter", e.AdapterName,
		"model", e.Model,
		"request_type", string(e.RequestType),
		"run_id", e.RunID,
		"input_tokens", e.Usage.InputTokens,
		"output_tokens", e.Usage.OutputTokens,
		"elapsed", e.Elapsed,
		"schema_valid", e.SchemaValid,
		"needs_human", e.NeedsHuman,
		"error", e.Err,
	)
}
