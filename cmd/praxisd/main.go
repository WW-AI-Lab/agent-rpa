// praxisd 是 Praxis 控制面的单二进制守护进程入口。
// main 只做装配：解析 flags → 加载配置 → 构建 logger → 注册组件 → 运行生命周期。
// 可复用逻辑一律下沉到 internal/（design.md 边界约定）。
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"net"
	"os"

	"github.com/WW-AI-Lab/Agent-RPA/internal/agenttools"
	"github.com/WW-AI-Lab/Agent-RPA/internal/batch"
	"github.com/WW-AI-Lab/Agent-RPA/internal/cognition"
	"github.com/WW-AI-Lab/Agent-RPA/internal/config"
	"github.com/WW-AI-Lab/Agent-RPA/internal/crystallizer"
	"github.com/WW-AI-Lab/Agent-RPA/internal/daemon"
	"github.com/WW-AI-Lab/Agent-RPA/internal/interpreter"
	"github.com/WW-AI-Lab/Agent-RPA/internal/locator"
	"github.com/WW-AI-Lab/Agent-RPA/internal/mcpserver"
	"github.com/WW-AI-Lab/Agent-RPA/internal/orchestrator"
	"github.com/WW-AI-Lab/Agent-RPA/internal/recorder"
	"github.com/WW-AI-Lab/Agent-RPA/internal/registry"
	"github.com/WW-AI-Lab/Agent-RPA/internal/selfheal"
	"github.com/WW-AI-Lab/Agent-RPA/internal/service"
	"github.com/WW-AI-Lab/Agent-RPA/internal/transport"
	"github.com/WW-AI-Lab/Agent-RPA/internal/transport/core"
	"github.com/WW-AI-Lab/Agent-RPA/internal/transport/driverproc"
	"github.com/WW-AI-Lab/Agent-RPA/internal/transport/profile"
)

// version 由构建注入（go build -ldflags "-X main.version=..."）；开发构建为 dev。
var version = "dev"

func main() {
	os.Exit(run())
}

func run() int {
	configPath := flag.String("config", "", "配置文件路径（优先级最高；缺省依次尝试 $PRAXIS_CONFIG、./praxis.config、~/.praxis/praxis.config）")
	showVersion := flag.Bool("version", false, "打印版本后退出")
	flag.Parse()

	if *showVersion {
		fmt.Println(version)
		return 0
	}

	cfg, src, err := config.Load(*configPath)
	if err != nil {
		fmt.Fprintf(os.Stderr, "praxisd: 配置加载失败: %v\n", err)
		return 1
	}

	// cognition 段启动校验（cognition-port-contract 任务 3.1/3.2）：
	// 悬空引用/非法 type/明文机密/未隔离 CLI 默认驱动在启动期报错，
	// 不留到运行期。段缺失是合法的无驱动模式（I-6），照常启动。
	cogSettings, err := cognition.ParseConfig(cfg.Cognition)
	if err == nil {
		err = cogSettings.Validate()
	}
	if err != nil {
		fmt.Fprintf(os.Stderr, "praxisd: cognition 配置校验失败: %v\n", err)
		return 1
	}

	// runtime 段启动期解析校验（browser-runtime-lifecycle 任务 1.3）：
	// 缺省是合法状态（全默认值）；非法值在启动期报错，不留到运行期。
	runtimeCfg, err := core.ParseRuntimeConfig(cfg.Runtime)
	if err != nil {
		fmt.Fprintf(os.Stderr, "praxisd: runtime 配置校验失败: %v\n", err)
		return 1
	}

	// service 段启动期解析校验（service-mode-multinode tasks 5.1/5.2）：
	// 段缺省是合法的本地模式（UDS/SQLite/本地文件，I-6/本地优先）；证书字段
	// 只接受 %vault:...% 占位、非法段值快速失败。远程 inbound 无 mTLS 时
	// 拒绝对非 loopback 暴露（spec「inbound 接口远程承载演进」）。
	svcSettings, err := service.ParseConfig(cfg.Service)
	if err != nil {
		fmt.Fprintf(os.Stderr, "praxisd: service 配置校验失败: %v\n", err)
		return 1
	}
	if err := service.ValidateInbound(cfg.Daemon.Listen, cfg.Daemon.AllowRemote, svcSettings); err != nil {
		fmt.Fprintf(os.Stderr, "praxisd: inbound 远程承载校验失败: %v\n", err)
		return 1
	}

	logger, err := daemon.NewLogger(os.Stdout, cfg.Daemon.Log.Format, cfg.Daemon.Log.Level)
	if err != nil {
		// config.Validate 已校验枚举，此处失败意味着 config 与 daemon 的枚举漂移。
		fmt.Fprintf(os.Stderr, "praxisd: 日志初始化失败: %v\n", err)
		return 1
	}
	if src.IsDefault() {
		logger.Warn("no config file found, using built-in defaults",
			"component", "daemon")
	} else {
		logger.Info("config loaded", "component", "daemon",
			"origin", string(src.Origin), "path", src.Path)
	}

	reg := daemon.NewRegistry(logger)

	// M4 治理面装配（orchestration-governance tasks 6.2，design D12/D13）：
	// registry/runmodel/policy/vault/observability 共库、Run Manager/
	// Scheduler/Work Queue 注入 orchestrator，占位组件替换为真实实现。
	// 生产治理数据持久到统一数据根；测试可直接调用 assembleGovernance
	// 显式传 :memory:，避免测试状态污染开发数据。
	// 真实驱动装配（browser-transport-runtime-wiring 2.4，design D3/D5）：
	// 启用 runtime.driver 时把进程监督器接为会话池 launcher（回放/低层原语经
	// 会话池护栏取真实会话）、并为探索链路构造经监督器的真实拨号器。禁用时
	// 保持空池 + NoTransportDialer 占位——今天的合法形态原样保留（I-6），
	// 启用与否是同一装配路径的配置分支（回滚 = 置空 runtime.driver）。
	var transportSvc *transport.Service
	exploreDialer := orchestrator.NodeDialer(orchestrator.NoTransportDialer)
	if runtimeCfg.Driver.Enabled {
		// 把完整 RuntimeConfig 交监督器，使 lifecycle.Recover 使用用户配置的
		// runtime.recovery，而非静默回落默认值；pool/guardrail 仍由 transport
		// Service 单点消费。
		launcher, derr := driverproc.NewWithRuntime(runtimeCfg.Driver, runtimeCfg, logger)
		if derr != nil {
			fmt.Fprintf(os.Stderr, "praxisd: 驱动进程监督器装配失败: %v\n", derr)
			return 1
		}
		dialer, derr := driverproc.NewDialer(runtimeCfg.Driver, logger)
		if derr != nil {
			fmt.Fprintf(os.Stderr, "praxisd: 探索链路驱动拨号器装配失败: %v\n", derr)
			return 1
		}
		exploreDialer = dialer
		// WithBrowser 注入 profile→lifecycle(监督器内)→pool；不注入 WithSelector：
		// 选档器需探针/记忆等 stealth 依赖装配（属独立接线），未装配时会话请求
		// 回落"调用方显式传 tier"，与引入前行为一致。
		transportSvc = transport.New(runtimeCfg, logger,
			transport.WithBrowser(launcher, profile.New(runtimeCfg, logger)))
		logger.Info("browser transport driver enabled", "component", "daemon",
			"kind", runtimeCfg.Driver.Kind)
	} else {
		transportSvc = transport.New(runtimeCfg, logger)
	}
	governanceDSN, err := prepareGovernanceDSN()
	if err != nil {
		fmt.Fprintf(os.Stderr, "praxisd: 治理数据根准备失败: %v\n", err)
		return 1
	}
	gov, err := assembleGovernance(cfg, governanceDSN, transportSvc, logger,
		withServiceStorage(svcSettings), withDriverReplay(runtimeCfg.Driver.Enabled))
	if err != nil {
		fmt.Fprintf(os.Stderr, "praxisd: 治理面装配失败: %v\n", err)
		return 1
	}

	// 服务化形态装配（service-mode-multinode tasks 5.2）：缺省本地模式为
	// 空转组件；提供 service 段时装配 mTLS+TCP 承载、对象存储后端与
	// 节点调度（Postgres 后端已在治理面装配内经 withServiceStorage 切换）。
	svcAsm, err := assembleServiceMode(svcSettings, gov.VaultSvc.Broker(), logger)
	if err != nil {
		fmt.Fprintf(os.Stderr, "praxisd: 服务化装配失败: %v\n", err)
		return 1
	}

	// 探索链路装配（explore-record-crystallize 任务 1.2/4.7）：探索 Run 作为
	// orchestrator 的一种 Run 类型挂载（design D1，不新建独立生命周期），
	// Recorder 提供录制上下文，Crystallizer 流水线 + 注册表入库拼成结晶接缝。
	// 传输经 exploreDialer：启用驱动时是经监督器拉起子进程的真实拨号器，
	// 禁用时是 NoTransportDialer 占位（browser-transport-runtime-wiring 2.4）。
	recorderSvc := recorder.New()
	crystSvc := crystallizer.NewComponent()
	exploreSvc := orchestrator.NewExploreService(
		exploreDialer,
		recorderSvc.Traces(),
		&draftCrystallizer{pipeline: crystSvc.Pipeline(), store: gov.Registry},
	)

	// inbound MCP server 装配（mcp-agent-interface tasks 5.2/5.4，占位替换：
	// cognition.NewMCPServerStub() → mcpserver 真实组件；mcpstub.go 零修改
	// 保留为 cognition 测试 fixture）。agenttools 注册表是工具语义单源，
	// run_skill/approve 经治理桥接接真实 Run Manager（gate 5.1a 已满足）；
	// batch 双工具接缝在 gate 5.1b（batch-parameter-template 实现落地）前
	// 缺席——工具返回结构化 UNAVAILABLE（失败诚实，I-6）。
	mcpCfg, err := mcpserver.ParseConfig(cfg.Adapters)
	if err != nil {
		fmt.Fprintf(os.Stderr, "praxisd: adapters.mcp 配置校验失败: %v\n", err)
		return 1
	}
	// batch 真实装配：簿记与 registry/run-model 共库；行经治理面 Work Queue
	// 消费并由 RunFinishedListener/NeedsHuman 对账回填，不直连解释器或驱动。
	batchQueue := newBatchQueueAdapter(gov.WorkQueue, gov.RunModel, gov.Registry, 3)
	batchSvc := batch.New(
		batch.WithRuntime(gov.BatchStore, gov.Registry, batchQueue, gov.RunModel, batchQueue),
		batch.WithAlert(func(msg string, err error) {
			logger.Warn(msg, "component", "batch", "error", err)
		}),
	)
	batchQueue.SetOutcomeSink(batchSvc.ApplyOutcome)
	gov.RunManager.AddRunFinishedListener(batchQueue.OnRunFinished)

	webHandler, err := assembleWebAPI(cfg, gov, batchSvc, reg, logger)
	if err != nil {
		fmt.Fprintf(os.Stderr, "praxisd: Web Management API 装配失败: %v\n", err)
		return 1
	}

	cognitionSvcHolder := &struct{ svc *cognition.Service }{}
	govBridge := agenttools.NewRunManagerBridge(gov.RunManager, gov.RunModel)
	toolset, err := agenttools.NewToolset(agenttools.Deps{
		Explore:   exploreSvc,
		Skills:    gov.Registry,
		Runs:      govBridge,
		Approvals: govBridge,
		// 批量双工具接真实 batch 能力面（tasks 5.5，gate 5.1b 已满足）；
		// 导出出口经 vault Redactor 脱敏（I-5）。
		Batch: agenttools.NewBatchBridge(batchSvc, gov.Registry, defaultBatchDir(),
			gov.VaultSvc.Broker().Redactor().Redact),
		Router: &lazyRouter{holder: cognitionSvcHolder},
	})
	if err != nil {
		fmt.Fprintf(os.Stderr, "praxisd: 工具注册表装配失败: %v\n", err)
		return 1
	}
	mcpSvc := mcpserver.New(mcpCfg, toolset,
		mcpserver.WithLogger(logger),
		mcpserver.WithRunCloser(func(ctx context.Context, runID string) {
			// 未关闭的低层会话按放弃语义收尾；非探索 Run 由 Abandon 拒绝，忽略。
			_ = exploreSvc.Abandon(ctx, runID)
		}))

	// cognition 装配（agent-driver-adapters tasks 6.1）：注册表/工厂/审计/
	// Probe 告警接线；SecretResolver 桥接 vault Secret Broker（I-5）。
	// attached 路由会话源指向 mcpserver 真实会话表（tasks 5.2）。
	cognitionSvc := assembleCognition(cogSettings, mcpSvc.Sessions(), gov.VaultSvc.Broker(), logger)
	cognitionSvcHolder.svc = cognitionSvc

	// 注册顺序对齐蓝图 01 §3 组件目录的控制面行序（cognition 属适配面在首）。
	// transport 先于 orchestrator：orchestrator.Start 执行崩溃恢复续跑（SC5），
	// 会话池须先就绪；逆序 Stop 时 orchestrator 先停、池后收，Run 不悬空。
	components := []daemon.Component{
		cognitionSvc,
		mcpSvc,
		recorderSvc,
		crystSvc,
		batchSvc,
		registry.NewWithStore(gov.Registry),
		interpreter.New(),
		selfheal.NewService(),
		locator.New(),
		gov.PolicySvc,
		gov.VaultSvc,
		gov.ObsSvc,
		// service 组件（M6）：本地模式空转；服务化形态拥有节点注册表的
		// 心跳巡检与失联故障转移（先于 transport/orchestrator 注册，
		// 逆序 Stop 时最后收——调度层停止不早于节点面）。
		svcAsm.Component,
		transportSvc,
		orchestrator.New(
			orchestrator.WithExplore(exploreSvc),
			orchestrator.WithRunManager(gov.RunManager),
			orchestrator.WithScheduler(gov.Scheduler),
			orchestrator.WithWorkQueue(gov.WorkQueue),
		),
	}
	for _, c := range components {
		if err := reg.Register(c); err != nil {
			logger.Error("component registration failed", "component", "daemon", "error", err)
			return 1
		}
	}

	// 远程 inbound 叠加 mTLS（service-mode tasks 2.3）：仅当 service 段显式
	// remote_inbound 且 mTLS 装配就绪时包装监听器；缺省 nil = loopback 明文，
	// 与引入前逐字一致（ValidateInbound 已在启动早期拦住不安全组合）。
	serverOpts := []daemon.ServerOption{daemon.WithHandler("/api/v1/", webHandler)}
	if svcAsm.InboundTLS != nil {
		serverOpts = append(serverOpts, daemon.WithListenerWrapper(func(ln net.Listener) net.Listener {
			return service.WrapInboundListener(ln, svcAsm.InboundTLS)
		}))
	}
	srv := daemon.NewServer(cfg.Daemon.Listen, daemon.StatusInfo{
		Version:             version,
		CognitionConfigured: cfg.CognitionConfigured(),
	}, reg, logger, serverOpts...)

	d := daemon.New(reg, srv, logger, cfg.Daemon.ShutdownTimeout.Duration())
	if err := d.Run(context.Background()); err != nil {
		if errors.Is(err, daemon.ErrShutdownTimeout) || errors.Is(err, daemon.ErrForceKilled) {
			return 2
		}
		return 1
	}
	return 0
}

// draftCrystallizer 把结晶流水线与注册表入库拼成 orchestrator 的结晶接缝
// （explore-record-crystallize 任务 4.7）：产物先经流水线内的 skill-package
// validator，再经注册表唯一写入口 RegisterVersion（强制 draft 行状态、二次
// 校验），非法包返回结构化错误、不产生任何入库记录。
type draftCrystallizer struct {
	pipeline *crystallizer.Pipeline
	store    registry.Registry
}

var _ orchestrator.Crystallizer = (*draftCrystallizer)(nil)

func (d *draftCrystallizer) Crystallize(ctx context.Context, meta recorder.TraceMeta, entries []recorder.Entry) (*orchestrator.CrystallizeOutcome, error) {
	res, err := d.pipeline.Crystallize(ctx, meta, entries)
	if err != nil {
		return nil, err
	}
	if _, err := d.store.RegisterVersion(ctx, res.Doc); err != nil {
		return nil, err
	}
	return &orchestrator.CrystallizeOutcome{
		SkillRef: res.SkillRef,
		Version:  res.Version,
		Doc:      res.Doc,
	}, nil
}
