// praxisd 是 Praxis 控制面的单二进制守护进程入口。
// main 只做装配：解析 flags → 加载配置 → 构建 logger → 注册组件 → 运行生命周期。
// 可复用逻辑一律下沉到 internal/（design.md 边界约定）。
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"os"

	"github.com/WW-AI-Lab/Agent-RPA/internal/batch"
	"github.com/WW-AI-Lab/Agent-RPA/internal/cognition"
	"github.com/WW-AI-Lab/Agent-RPA/internal/config"
	"github.com/WW-AI-Lab/Agent-RPA/internal/crystallizer"
	"github.com/WW-AI-Lab/Agent-RPA/internal/daemon"
	"github.com/WW-AI-Lab/Agent-RPA/internal/interpreter"
	"github.com/WW-AI-Lab/Agent-RPA/internal/locator"
	"github.com/WW-AI-Lab/Agent-RPA/internal/orchestrator"
	"github.com/WW-AI-Lab/Agent-RPA/internal/recorder"
	"github.com/WW-AI-Lab/Agent-RPA/internal/registry"
	"github.com/WW-AI-Lab/Agent-RPA/internal/selfheal"
	"github.com/WW-AI-Lab/Agent-RPA/internal/transport"
	"github.com/WW-AI-Lab/Agent-RPA/internal/transport/core"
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
	transportSvc := transport.New(runtimeCfg, logger)
	governanceDSN, err := prepareGovernanceDSN()
	if err != nil {
		fmt.Fprintf(os.Stderr, "praxisd: 治理数据根准备失败: %v\n", err)
		return 1
	}
	gov, err := assembleGovernance(cfg, governanceDSN, transportSvc, logger)
	if err != nil {
		fmt.Fprintf(os.Stderr, "praxisd: 治理面装配失败: %v\n", err)
		return 1
	}

	// 探索链路装配（explore-record-crystallize 任务 1.2/4.7）：探索 Run 作为
	// orchestrator 的一种 Run 类型挂载（design D1，不新建独立生命周期），
	// Recorder 提供录制上下文，Crystallizer 流水线 + 注册表入库拼成结晶接缝。
	// 传输经 NoTransportDialer 占位——真实驱动待 browser-runtime-lifecycle +
	// transport-driver-cdp-t2 就绪（tasks 7.6 gate）。
	recorderSvc := recorder.New()
	crystSvc := crystallizer.NewComponent()
	exploreSvc := orchestrator.NewExploreService(
		orchestrator.NoTransportDialer,
		recorderSvc.Traces(),
		&draftCrystallizer{pipeline: crystSvc.Pipeline(), store: gov.Registry},
	)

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

	// 注册顺序对齐蓝图 01 §3 组件目录的控制面行序（cognition 属适配面在首）。
	// transport 先于 orchestrator：orchestrator.Start 执行崩溃恢复续跑（SC5），
	// 会话池须先就绪；逆序 Stop 时 orchestrator 先停、池后收，Run 不悬空。
	components := []daemon.Component{
		cognition.New(),
		// inbound MCP server 骨架桩：只占组件位置与会话查询面，
		// 无任何 MCP 工具实现（工具面属 M5 mcp-agent-interface）。
		cognition.NewMCPServerStub(),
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

	srv := daemon.NewServer(cfg.Daemon.Listen, daemon.StatusInfo{
		Version:             version,
		CognitionConfigured: cfg.CognitionConfigured(),
	}, reg, logger, daemon.WithHandler("/api/v1/", webHandler))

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
