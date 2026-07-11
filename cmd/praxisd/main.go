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

	"Agent-RPA/internal/batch"
	"Agent-RPA/internal/cognition"
	"Agent-RPA/internal/config"
	"Agent-RPA/internal/crystallizer"
	"Agent-RPA/internal/daemon"
	"Agent-RPA/internal/interpreter"
	"Agent-RPA/internal/locator"
	"Agent-RPA/internal/observability"
	"Agent-RPA/internal/orchestrator"
	"Agent-RPA/internal/policy"
	"Agent-RPA/internal/recorder"
	"Agent-RPA/internal/registry"
	"Agent-RPA/internal/selfheal"
	"Agent-RPA/internal/transport"
	"Agent-RPA/internal/transport/core"
	"Agent-RPA/internal/vault"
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
	// 注册顺序对齐蓝图 01 §3 组件目录的控制面行序（cognition 属适配面、
	// transport 属执行面装配点，分列首尾；policy 是护栏，紧邻 vault）。
	// 全部为占位组件，顺序在后续变更接入真实实现时才产生语义。
	components := []daemon.Component{
		cognition.New(),
		// inbound MCP server 骨架桩：只占组件位置与会话查询面，
		// 无任何 MCP 工具实现（工具面属 M5 mcp-agent-interface）。
		cognition.NewMCPServerStub(),
		recorder.New(),
		crystallizer.New(),
		orchestrator.New(),
		batch.New(),
		registry.New(),
		interpreter.New(),
		selfheal.New(),
		locator.New(),
		policy.New(),
		vault.New(),
		observability.New(),
		transport.New(runtimeCfg, logger),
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
	}, reg, logger)

	d := daemon.New(reg, srv, logger, cfg.Daemon.ShutdownTimeout.Duration())
	if err := d.Run(context.Background()); err != nil {
		if errors.Is(err, daemon.ErrShutdownTimeout) || errors.Is(err, daemon.ErrForceKilled) {
			return 2
		}
		return 1
	}
	return 0
}
