# bootstrap-praxisd-skeleton · Design

## Context

仓库当前只有蓝图（`docs/blueprint/`）与路线图（`docs/roadmap/`），无任何 Go 代码。蓝图 01 §6 与 05 §1 把控制面定为 Go 单二进制守护进程 `praxisd`，路线图把本变更列为 M0 地基（依赖为空）。约束：

- AGENTS.md 架构不变量 I-1..I-6，其中 I-4/I-5/I-6 与本变更直接相关。
- 技术栈已冻结：Go 1.26+、单二进制、gRPC over UDS（后续变更）、MCP Server（后续变更）。
- 目录结构已由 AGENTS.md 冻结：`cmd/praxisd`、`internal/<component>`、`api/proto`、`drivers/`、`pkg/`、`test/`。
- 下游消费者：`browser-runtime-lifecycle`（M1）与 `orchestration-governance`（M4）直接依赖本骨架的组件装配点与配置骨架，因此 `Component` 接口与 config 结构是**隐性契约**，要保持最小 API 面。

## Goals / Non-Goals

**Goals:**

- 可启动、可优雅停止、可配置、可观测（健康/状态端点 + 结构化日志）的 `praxisd` 骨架。
- `Component` 生命周期接口与集中装配点，13 个控制面组件以空实现注册。
- `praxis.config` 加载/校验/默认值，含 `cognition`/`adapters`/`vault` 占位段。
- 顶层目录骨架与 `go test ./...` 基线；I-6 转为自动化测试。

**Non-Goals:**

- 任何业务逻辑：不实现 orchestrator 调度、技能注册表、回放、Vault 加密、MCP/gRPC 服务、传输驱动子进程管理。
- `api/proto` 契约内容（属 `browsernode-contract`/`cognition-port-contract`）。
- 配置热加载、守护进程化（daemonize/launchd）、多实例；本变更只支持前台运行。
- `%vault:...%` 占位符的解引用（属 `orchestration-governance` 的 Vault/Secret Broker）。

## Architecture Assessment

### Existing Design Reuse

- `openspec/specs/` 为空，无现有 capability 可复用；本变更创建首批 spec（`daemon-runtime`、`config`）。
- 复用蓝图既定决策而非另行发明：进程形态（01 §6）、控制面组件清单（01 §3 组件目录）、配置段命名对齐蓝图术语（cognition/adapters/vault）。
- 复用 Go 标准库能力：`log/slog`（结构化日志）、`net/http`（健康端点）、`os/signal` + `context`（生命周期）——不引入进程管理/DI/日志框架。

### Boundaries and Ownership

- `cmd/praxisd`：仅 main 装配——解析 flags、调 config 加载、构建 logger、注册组件、运行生命周期。不含可复用逻辑。
- `internal/daemon`（新增小包）：拥有 `Component` 接口、注册表、启动/停止编排、信号处理、健康/状态 HTTP server。它是 daemon-runtime capability 的实现宿主。
- `internal/config`：拥有配置结构体、定位/解析/校验/默认值。只读文件与环境变量，不持有运行态。
- `internal/<component>`（orchestrator、registry、recorder、crystallizer、interpreter、selfheal、batch、locator、cognition、transport、policy、vault、observability）：各自拥有未来实现；本变更中每个包只含实现 `Component` 的空类型。
- 失败/超时职责：daemon 拥有启动失败回滚（逆序 Stop）与 shutdown 超时强杀；组件自身负责在 `Stop(ctx)` 内尊重 ctx 取消。
- 端点默认仅 loopback，`allow_remote` 显式开关——安全边界归 config 校验拥有。

### Options and Rationale

- **组件装配**：选显式注册顺序的切片式 registry；替代方案是 DI 容器（fx/wire）或隐式 init 注册。显式切片最小、启动顺序可审计，13 个组件规模下 DI 是过度设计。
- **健康端点传输**：选 `net/http` + loopback TCP；替代方案是先上 gRPC 或 UDS。蓝图的 gRPC/REST 属适配面后续变更，健康检查用最朴素的 HTTP 即可，且 curl 可测。
- **配置格式**：选 YAML（`gopkg.in/yaml.v3`），与蓝图/AGENTS.md 的 JSON-YAML key 约定一致；替代方案 TOML/JSON——YAML 是 MCP/云原生生态默认，且该库无传递依赖、成熟稳定。

### Quality Attributes

- **安全**：默认 loopback 监听；机密只见 `%vault:...%` 占位（I-5）；无网络出站行为。
- **可靠性**：启动失败快速失败并逆序清理；shutdown 双信号强杀兜底。
- **可观测性**：结构化日志 + `/statusz` 逐组件状态；为后续 observability 组件留位。
- **可测试性**：`Component` 为接口，daemon 编排可用假组件单测；config 为纯函数式解析，表驱动单测。
- **可部署性**：单二进制，`go build ./cmd/praxisd` 即产物。

### Complexity and Exceptions

新增抽象/依赖仅两项，均论证如下：

1. **`Component` 接口（新增抽象）**——理由：13 个控制面组件需要统一生命周期，且是 M1/M4 变更的接入点，属当前真实复杂度而非投机设计。控制方式：API 面锁定为 `Name/Start/Stop` 三方法，不加 Health/Reload 等投机方法。验证：daemon 编排单测覆盖顺序启动、逆序停止、启动失败回滚、Stop 超时。回滚：接口仅被 `internal/` 消费，未导出到 `pkg/`，后续可低成本演进。
2. **`gopkg.in/yaml.v3`（新增依赖）**——理由：标准库无 YAML；替代：TOML（生态不匹配）、JSON（无注释、对人不友好）。风险：极低，无传递依赖。验证：解析/校验单测。回滚：config 包内封装解析入口，换库只改一个文件。

明确拒绝的复杂度：DI 框架、日志框架（zap/zerolog）、viper 式配置栈、健康检查框架、进程守护化。

### 不变量映射（I-1..I-6）

| 不变量 | 本变更的落点 |
|---|---|
| I-1 传输是接口 | 不实现传输；`internal/transport` 只放 `Component` 占位，`drivers/` 仅目录占位，不引入任何驱动库依赖 |
| I-2 技能包只存"做什么" | 不涉及；`internal/recorder`/`crystallizer`/`interpreter` 仅占位，未定义任何轨迹/时序存储 |
| I-3 指纹单一 `(profile,seed)` 派生 | 不涉及；骨架不含指纹逻辑，目录为 M3 预留 |
| I-4 回放/批量 0 Token | `go.mod` 不含任何 LLM SDK；tasks 中固化依赖清单检查 |
| I-5 机密只进 Vault | config 层入口约束：机密字段仅接受 `%vault:...%` 占位，日志/statusz 不出现明文（spec 已定义 scenario） |
| I-6 无内置 Agent | `cognition` 配置为空是合法状态；"空 cognition + 无 LLM 环境变量"启动成功是自动化测试（spec 已定义 scenario） |

## Decisions

- **D1 生命周期编排自研 ~100 行而非引依赖**：顺序 Start、逆序 Stop、ctx 超时——标准库足够。替代（oklog/run、fx）带来学习与升级成本，收益为零。
- **D2 `/statusz` 返回 `cognition.configured` 布尔而非驱动详情**：骨架阶段只需证明 I-6 可观测；驱动详情属 `agent-driver-adapters`。替代（完整 cognition 状态结构）会提前冻结未定契约。
- **D3 组件占位包从第一天建满 13 个目录**：让 AGENTS.md 目录结构立即成立，后续变更只"填包"不"建骨"；替代（按需建包）会使每个后续 change 重复讨论目录归属。
- **D4 配置文件名定为 `praxis.config`（YAML 内容）**：遵循任务书与蓝图术语；替代（`praxis.yaml`）更常规，但蓝图/路线图均使用 `praxis.config` 措辞，保持一致。

## Risks / Trade-offs

- [`Component` 接口一旦被 M1/M4 消费即难改] -> API 面压到最小三方法；tasks 中加"接口评审"验证项；接口留在 `internal/`，不进 `pkg/`。
- [占位段（cognition/adapters/vault）结构可能与未来契约冲突] -> 占位段解析为宽松结构（保留原始映射），不定义强类型字段，后续变更再收紧。
- [Go 1.26 尚需本机工具链确认] -> tasks 首项验证 `go version`；若本机低于 1.26，按 AGENTS.md 以 1.26+ 为准安装后再实现。
- [13 个空包可能诱发"顺手实现业务"] -> tasks 明确空实现验收标准：占位组件除 `Name/Start/Stop` 外不得有导出符号。

## Migration Plan

全新代码，无迁移。回滚 = 删除本变更引入的目录与 `go.mod`（`git revert` 即可），不影响文档与其他变更。

## Open Questions

- `praxis.config` 的用户级默认路径 `~/.praxis/` 是否同时作为未来数据目录（SQLite/artifacts）根：倾向是，待 `orchestration-governance` 提案定夺。
- 健康端点默认端口 `7420` 为占位选择，若与 MCP/gRPC 端口规划冲突，在 `mcp-agent-interface` 提案时统一端口表。
