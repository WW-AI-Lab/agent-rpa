# bootstrap-praxisd-skeleton · Proposal

## Why

Agent-RPA 蓝图（[`docs/blueprint/01-architecture.md`](../../../docs/blueprint/01-architecture.md) §6、[`docs/blueprint/05-orchestration-and-data.md`](../../../docs/blueprint/05-orchestration-and-data.md) §1）确定控制面为 **Go 单二进制守护进程 `praxisd`**：它是 Orchestrator、Skill Registry、Replay Interpreter、Vault、MCP Server、Cognition Port 等全部控制面组件的宿主进程。路线图（[`docs/roadmap/README.md`](../../../docs/roadmap/README.md)）把它列为 M0 地基变更之一（依赖为空），M1 的 `browser-runtime-lifecycle` 与 M4 的 `orchestration-governance` 都直接依赖它。

当前仓库只有蓝图与 SDD 文档，没有任何 Go 代码。在契约与业务能力落地之前，必须先有一个**可启动、可优雅停止、可配置、可观测**的守护进程骨架，并预置组件/适配器的注册装配点，否则后续每个 change 都要自行发明进程生命周期、配置与日志约定，造成漂移。骨架本身不含任何业务逻辑，但必须从第一天就守住不变量 **I-6**：未配置任何 Agent 驱动或 LLM 密钥时，`praxisd` 依然能正常启动并对外提供确定性能力（健康/状态端点可用）。

## What Changes

- 新增 `cmd/praxisd/` 入口：单二进制守护进程，支持前台运行、`SIGINT`/`SIGTERM` 优雅停止、组件按注册顺序启动/逆序关闭。
- 新增配置加载能力：加载 `praxis.config`（YAML），包含 `daemon`（监听地址、日志）、`cognition`（Agent 驱动占位，**允许为空**）、`adapters`、`vault` 等占位段；配置缺省时使用内置默认值仍可启动。
- 新增结构化日志：基于 Go 标准库 `log/slog`，统一 JSON/text 输出，日志级别可配置。
- 新增健康/状态端点：本地 HTTP `GET /healthz`（存活）与 `GET /statusz`（版本、启动时间、已注册组件及其状态、cognition 配置状态）。
- 新增组件注册装配点：`Component` 生命周期接口（`Start`/`Stop`）与 registry 装配机制；控制面组件（orchestrator、registry、recorder、crystallizer、interpreter、selfheal、batch、locator、cognition、transport、policy、vault、observability）以**空实现/接口占位**注册，不含业务逻辑。
- 新增顶层模块目录骨架：对齐 AGENTS.md 仓库结构建立 `cmd/praxisd/`、`internal/<component>/`、`pkg/`、`api/proto/`（目录占位）、`drivers/`（目录占位）、`test/`；初始化 `go.mod`（Go 1.26+）。
- 无破坏性变更（**BREAKING** 无；仓库尚无代码）。

## Capabilities

### New Capabilities

- `daemon-runtime`: `praxisd` 守护进程的生命周期（启动、优雅停止、信号处理）、组件注册装配点、健康/状态端点、结构化日志；无 Agent/LLM 配置时仍可正常启动（I-6）。
- `config`: `praxis.config` 的定位、解析、校验与默认值；含 `cognition`/`adapters`/`vault` 占位段；机密只允许以 `%vault:...%` 占位引用，不允许明文出现在配置日志中（I-5 的入口约束）。

### Modified Capabilities

（无。`openspec/specs/` 当前为空，本变更是第一个 capability。）

## Architecture Impact

- **部署视图**：落实蓝图 01 §6 的 `praxisd` 单二进制形态；Transport Drivers 是受控子进程但**不在本变更范围**（属于 `transport-driver-*` 变更），本变更只留 `internal/transport` 装配点与 `drivers/` 目录占位。
- **控制面全景**：落实蓝图 05 §1 的进程宿主与装配骨架；Run 模型、队列、Vault 实现等均为后续变更（`orchestration-governance` 等），此处只注册空组件。
- **不变量**：I-6（无 Agent 可启动）与 I-4（底座自身 0 Token——骨架不引入任何 LLM 客户端依赖）由本变更直接守护；I-5 在配置层做入口约束；I-1/I-2/I-3 不受影响但目录边界为其预留位置。
- **依赖**：路线图上本变更依赖为空；`browser-runtime-lifecycle`、`orchestration-governance` 依赖本变更的 Component 接口与配置骨架，因此 Component/config 的最小 API 面是后续变更的隐性契约，需在 design.md 明确。
- **测试模式**：建立 `go test ./...` 单测基线与 `test/` 目录；I-6 转化为"空配置启动"自动化测试。

## Impact

- 新增代码：`cmd/praxisd/`、`internal/`（约 13 个组件包的占位）、`go.mod`/`go.sum`。
- 新增配置样例：`praxis.config`（示例/默认路径约定）。
- 依赖：Go 标准库为主；YAML 解析引入 `gopkg.in/yaml.v3`（或等价最小依赖，design.md 论证）；**不引入**任何 LLM SDK、浏览器驱动库。
- 不影响任何现有 API/系统（仓库尚无实现代码）。
