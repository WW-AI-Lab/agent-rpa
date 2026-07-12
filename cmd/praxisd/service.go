// service.go 是 service-mode-multinode（M6）的 daemon 装配层（tasks 5.2，
// design D10/Migration Plan）：按 `service` 配置段装配本地/服务化两形态——
// 缺省走本地 UDS/SQLite/本地文件（与引入前逐字一致，I-6/本地优先），提供
// service 段时装配 mTLS+TCP 承载、Postgres/对象存储后端与节点调度。
// Postgres/S3 依赖只在本装配路径被消费，本地默认路径零引用。
//
// 诚实边界（AGENTS.md）：节点侧运行时（真实驱动 + BrowserNode server）
// 尚属占位 gate——跨节点会话委派（NodeSessionDelegate）以结构化错误占位，
// 失联 Run 经安全收尾升级人工（失败诚实，I-6）；mTLS 节点 dialer 按静态
// 清单构造备用，消费点随真实回放装配落地。存储与承载装配本身是真实的。
package main

import (
	"context"
	"crypto/tls"
	"fmt"
	"log/slog"
	"strings"

	"github.com/WW-AI-Lab/Agent-RPA/internal/sensing"
	"github.com/WW-AI-Lab/Agent-RPA/internal/service"
	"github.com/WW-AI-Lab/Agent-RPA/internal/transport"
	"github.com/WW-AI-Lab/Agent-RPA/internal/vault"
)

// serviceAssembly 聚合服务化装配产物，供 main 注册组件与后续消费。
type serviceAssembly struct {
	// Component 始终非 nil：本地模式为空转组件（对齐 transport 空池形态）。
	Component *service.Service
	// Nodes 是节点注册表（本地模式 nil）；供观测/调度消费。
	Nodes service.NodeRegistry
	// NodeDialers 是静态节点清单的 mTLS+TCP 承载 dialer（守 I-1：与 UDS
	// 同一 DialFunc 契约）；消费点随节点侧真实驱动装配落地（gate）。
	NodeDialers map[service.NodeID]transport.DialFunc
	// Artifacts 非 nil = 对象存储后端（URI 契约不变）；消费点随真实
	// 回放/多模态装配落地，装配期先完成凭据解引用与客户端构造的快速失败。
	Artifacts sensing.ArtifactStore
	// InboundTLS 非 nil = 远程 inbound 需叠加的 mTLS 服务端配置。
	InboundTLS *tls.Config
}

// assembleServiceMode 按 service 段装配服务化形态。settings 未配置时
// 返回本地模式空转组件，其余产物为零值——回滚路径就是走这条分支
// （撤除 service 段后重启即回本地形态，spec「本地优先默认与整体回滚」）。
func assembleServiceMode(settings service.Settings, broker *vault.Broker, logger *slog.Logger) (*serviceAssembly, error) {
	if !settings.Configured() {
		return &serviceAssembly{Component: service.New(settings, logger)}, nil
	}

	asm := &serviceAssembly{}
	ctx := context.Background()

	// mTLS 承载装配（tasks 2.1/2.2）：证书占位在此解引用（明文仅驻进程
	// 内存并自动登记 Redactor 脱敏），装配失败即启动失败（配置可修）。
	// 服务化形态要求 Vault 主密钥在场是运行约束的一部分（I-5 的运行形态）。
	if settings.MTLS.Configured() {
		clientTLS, err := service.BuildClientTLS(ctx, settings.MTLS, broker)
		if err != nil {
			return nil, fmt.Errorf("mTLS 客户端装配失败: %w", err)
		}
		asm.NodeDialers = make(map[service.NodeID]transport.DialFunc, len(settings.Cluster.Nodes))
		for _, node := range settings.Cluster.Nodes {
			asm.NodeDialers[service.NodeID(node.ID)] = transport.NewMTLSDialer(node.Addr, clientTLS)
		}
		if settings.RemoteInbound {
			serverTLS, err := service.BuildServerTLS(ctx, settings.MTLS, broker)
			if err != nil {
				return nil, fmt.Errorf("远程 inbound mTLS 装配失败: %w", err)
			}
			asm.InboundTLS = serverTLS
		}
	}

	// artifacts 对象存储后端（tasks 4.2）：凭据占位解引用后交 SDK 客户端，
	// URI 契约与遮罩语义跨后端一致（D5）。
	if settings.Artifacts.Backend == service.ArtifactsS3 {
		store, err := buildObjectArtifactStore(ctx, settings.Artifacts, broker)
		if err != nil {
			return nil, fmt.Errorf("artifacts 对象存储装配失败: %w", err)
		}
		asm.Artifacts = store
	}

	// 多节点调度装配（tasks 3.1–3.3）：准入门→注册表→故障转移协调器。
	// 门禁复用 CoherenceReport 判定（D7），委派占位失败时协调器自动回落
	// 安全收尾（不静默丢失）。
	gate := service.NewShapeAdmissionGate()
	nodes := service.NewMemoryNodeRegistry(gate, nil)
	coordinator := service.NewFailoverCoordinator(nodes,
		unavailableNodeDelegate{}, &alertSafeFinisher{logger: logger}, logger)
	asm.Nodes = nodes
	asm.Component = service.New(settings, logger,
		service.WithNodes(nodes),
		service.WithAdmissionGate(gate),
		service.WithNodeLostHandler(coordinator),
	)
	return asm, nil
}

// buildObjectArtifactStore 解引用 S3 凭据占位并构造对象存储后端。
// endpoint 接受 http(s):// 前缀（决定 TLS）或裸 host:port（保守默认 TLS）。
func buildObjectArtifactStore(ctx context.Context, a service.ArtifactsSettings, broker *vault.Broker) (sensing.ArtifactStore, error) {
	resolve := func(ref string) (string, error) {
		if ref == "" {
			return "", nil
		}
		return broker.Resolve(ctx, ref)
	}
	accessKey, err := resolve(a.AccessKey)
	if err != nil {
		return nil, err
	}
	secretKey, err := resolve(a.SecretKey)
	if err != nil {
		return nil, err
	}
	endpoint, useSSL := a.Endpoint, true
	if rest, ok := strings.CutPrefix(endpoint, "http://"); ok {
		endpoint, useSSL = rest, false
	} else if rest, ok := strings.CutPrefix(endpoint, "https://"); ok {
		endpoint = rest
	}
	return sensing.NewObjectArtifactStore(endpoint, a.Region, a.Bucket, accessKey, secretKey, useSSL)
}

// unavailableNodeDelegate 是跨节点会话委派的占位（对齐 NoTransportDialer/
// noDriverReplay 先例）：节点侧运行时（真实驱动挂载 + 节点本地 session-pool）
// 就绪前，委派返回结构化错误，协调器据此把 Run 安全收尾——结构完整且
// 失败诚实（I-6），不伪装成真实跨节点执行。
type unavailableNodeDelegate struct{}

var _ service.NodeSessionDelegate = unavailableNodeDelegate{}

func (unavailableNodeDelegate) Delegate(_ context.Context, node service.NodeInfo, runID string) error {
	return fmt.Errorf("praxisd: 节点侧运行时尚未装配，无法把 run %s 委派到节点 %s（真实驱动 gate）", runID, node.ID)
}

// alertSafeFinisher 把不可重调度 Run 的安全收尾落为升级人工告警日志
// （orchestration 的 Run 终态状态机随崩溃恢复路径处置，此处不旁路写状态）。
type alertSafeFinisher struct{ logger *slog.Logger }

var _ service.SafeFinisher = (*alertSafeFinisher)(nil)

func (f *alertSafeFinisher) FinishSafely(_ context.Context, runID, reason string) {
	f.logger.Warn("节点故障转移安全收尾，升级人工处置",
		"component", "service", "run_id", runID, "reason", reason)
}
