## Context

蓝图目标：外部 Agent 探索一次，底座结晶为参数化技能，之后确定性 0 Token 回放。今天 `praxisd` 把这条链的每一段都实现了，唯独在 `cmd/praxisd` 装配层用三个占位把"浏览器传输"这一层短路了：

- `internal/orchestrator/explore_seams.go` 的 `NoTransportDialer` 被注入 `ExploreService`（`cmd/praxisd/main.go`）——探索/低层原语在 `CreateRun` 阶段即 `ErrNoTransport`。
- `cmd/praxisd/governance.go` 的 `noDriverReplay` 被注入 `RunManager`——回放返回"未装配传输驱动"。
- `transport.New(runtimeCfg, logger)`（`main.go`）未注入 `WithBrowser`，会话池 `launcher/profiles` 为 nil，空池 `Acquire` 命中 `ErrNoLauncher`。

已就绪、可直接复用的零件（均已归档并有测试）：`drivers/driver-cdp`（Python T2 驱动，`python -m driver_cdp --uds <path>`，实现 proto 全部 14 方法，headful 真实 Chrome、裸 CDP over pipe、无 TCP 调试端口、SIGTERM 连带清理 Chrome）、`internal/transport/dial_uds.go`（`NewUDSDialer` 与 `orchestrator.NodeDialer` 同签名）、`internal/transport/lifecycle`（消费 `core.BrowserNode` 的生命周期状态机）、`internal/transport/pool`（会话池 + 护栏）、`internal/transport/profile`（`core.ProfileStore`）、`internal/interpreter`（完整回放引擎，`Run(ctx, RunRequest{Doc, Inputs, Client, Session, Page})`）、`internal/registry`（`SkillRef@Version` 载入 `Doc`）、`internal/selfheal`、`internal/vault`（Secret Broker）。参考装配逻辑 `drivers/cdp/harness.go`（测试用，已能真实拉起驱动子进程、探活、SIGTERM 清理）。

约束：不得违背 I-1（上层不依赖具体驱动库）、I-3（指纹/护栏经会话池单点）、I-4（回放 0 LLM 调用）、I-5（机密只走 `%vault:%` 占位）、I-6（无 Agent/无驱动仍能启动、失败诚实）。控制面不得因驱动实现引入 Python/Node 依赖（驱动经子进程 + gRPC 契约隔离）。

## Goals / Non-Goals

**Goals:**
- daemon 在显式启用 `runtime.driver` 时，经真实 driver-cdp 子进程 + 真实 Chrome 跑通 探索→结晶→回放 全链。
- 探索链路（`open_session/observe/act/extract/close_session` 与 `explore_task` 的传输侧）与回放链路（`run_skill`/批量）都取得可用真实会话。
- 回放经会话池护栏取得会话并交解释器执行，`token_cost==0`（I-4）。
- 默认不启用驱动时，行为与今天完全一致（空池、失败诚实，I-6）；启用/禁用是纯配置切换（回滚 = 置空 `runtime.driver`）。
- 承载/驱动经 `BrowserNode` 契约替换，装配层不外泄具体驱动库类型（I-1）。

**Non-Goals:**
- 不实现 T0/T1/T3 真实驱动（仍缺，属后续 change）；本 change 首档只接 T2 driver-cdp，但适配/监督器/配置按"驱动种类可扩展"设计。
- 不做 `explore_task` 高层认知泵的 attached sampling 接线（依赖 Cursor client sampling 能力，属独立 change）；本 change 只保证低层原语路径与传输侧可用。
- 不新增 MCP 侧发布工具（结晶产物为 draft，回放经 `@version` 显式版本或 Web API transition 发布，属既有能力）。
- 不做真实站点抗检测/反爬成败保证（属驱动侧质量与 `live-site-e2e-acceptance` 验证范围）。
- 不实现 control-plane Vault → 外部 driver 的生产 Secret Broker provisioning 通道。driver 子进程只继承安全最小环境 allowlist，绝不隐式继承 `PRAXIS_VAULT_*`/云凭据/DSN；因此包含 `secret_ref` 的真实驱动动作在独立 driver Vault 未配置时结构化失败，保证 I-5 不泄漏但不宣称机密动作成功。
- 不实现 interpreter 完整状态快照的 checkpoint resume adapter。仅按 `NodeID` 跳转会丢失步输出、branch/loop 状态并可能重复副作用；真实 runner 在动作前落 `non-resumable` checkpoint，任何 `Resume` 安全拒绝，由 Run Manager 按“不可安全续跑”收尾失败。

## Architecture Assessment

### Existing Design Reuse

| 复用项 | 位置 | 复用方式 |
|---|---|---|
| T2 驱动子进程 | `drivers/driver-cdp` | 由新进程监督器以子进程拉起，经 UDS 暴露 BrowserNode |
| UDS 拨号器 | `internal/transport/dial_uds.go` `NewUDSDialer` | 探索链路真实 dialer 直接复用 |
| 生命周期状态机 | `internal/transport/lifecycle` | 消费 `core.BrowserNode`，注入适配器即用 |
| 会话池 + 护栏 | `internal/transport/pool` | 经 `transport.WithBrowser(launcher, profiles)` 注入即用 |
| 身份库 | `internal/transport/profile` `profile.New` | 已是完整 `core.ProfileStore` |
| 回放引擎 | `internal/interpreter` | 真实 runner 组合，模式照 `internal/interpreter/shadow/gate.go` |
| 技能包载入 | `internal/registry` | runner 按 `SkillRef@Version` 取 `Doc` |
| 进程管理参考 | `drivers/cdp/harness.go` | 生产监督器从测试 harness 提炼（探活/SIGTERM/UDS 短路径） |

结论：无需重写任一子系统；本 change 是"装配 + 两个小适配件（进程监督器、client→core 适配）+ 一个契约扩展（租约携带句柄）"。

### Boundaries and Ownership

- **`driver-runtime-assembly`（新 capability）** 拥有：进程监督器、client→core 适配、`runtime.driver` 配置子段 schema、探索/回放接线、真实 Chrome 全链 gate。归属包：`internal/transport/driverproc`（监督器）、`internal/transport/nodeadapter`（适配）、`cmd/praxisd`（装配 + 真实 runner）。
- **`session-pool`（modified）** 拥有：租约向回放消费方暴露底层会话句柄的契约。会话生命周期/护栏/暖复用仍归会话池单点，回放只"借用"句柄，租约释放仍经会话池回收（配额不旁路，守 I-3）。
- 失败/重试/取消/超时/资源释放职责：进程监督器负责子进程生命周期与探活超时、SIGTERM 后强杀兜底、无孤儿；会话池负责会话获取失败/护栏拒绝/暖复用；真实 runner 负责回放业务失败经 `ReplayResult` 表达、基础设施失败返回 error；vault 解引用失败在解释器边界内处置。
- 无驱动（默认）时：监督器不拉起任何进程，`transport.New` 不注入 `WithBrowser`，探索用 `NoTransportDialer`、回放用 `noDriverReplay`——今天的合法空池形态原样保留（I-6），启用与否是同一装配路径的配置分支。

### Options and Rationale

**接缝 A：回放如何把浏览器客户端交给解释器。** 这是唯一需要架构决策的点，因为 `interpreter.Run` 要 `browsernode.BrowserNodeClient + *SessionHandle`，而 `orchestrator.SessionLease` 只暴露 `ID()/Release()`，`core.Session` 也不暴露底层 gRPC 客户端。
- 选项 1（选定）：**扩展租约携带句柄**。`core.Session` 增加只读访问器暴露其底层 `BrowserNode`/`SessionHandle`/`PageRef`；`orchestrator.SessionLease` 增加对应访问器；daemon 的 `transportLease` 透传。`nodeadapter` 透明跟踪 `Navigate` 返回的当前页，并在 `CloseSession` 清除映射。回放经会话池正常 `Acquire` 拿租约，从租约取客户端、句柄与当前页喂解释器，回放后 `Release` 归还池。护栏/暖复用/计数全程经会话池单点，不旁路（守 I-3/I-4）。
- 选项 2（否决）：**runner 自持 `DialFunc` 另开连接**。绕过会话池 → 护栏与暖复用失效、并发计数错乱、与 I-3 冲突；且需要重复实现 LaunchSession/自检门。
- 选项 3（否决）：**把解释器塞进会话池内部执行**。层次颠倒，会话池将依赖 interpreter/registry，破坏模块边界与可测试性。

**接缝 B：client→core 适配放在哪。** 选定新增 `internal/transport/nodeadapter`：把 `browsernode.BrowserNodeClient`（14 方法）适配为 `core.BrowserNode`（5 方法子集），proto↔`core` 领域类型互转参考 `internal/transport/fingerprint_adapter.go` 既有转换先例。理由：适配是 I-1 的落点——具体驱动库只经 `BrowserNode` 契约进入，`core.BrowserNode` 是运行时唯一抽象；把适配独立成包便于 T0/T1/T3 未来复用同一适配。

生产装配向 adapter 注入 `LaunchRequestBuilder`：`core.BrowserNode.LaunchSession` 接收完整 `core.Identity`，builder 以 `fingerprint.Engine + BuildLaunchRequestForTier` 单源生成启动请求；adapter 的缺省 builder 只供 fake/回滚兼容。这样真实 T1–T3 会话不会在 proto 转换处丢失 I-3 指纹自洽信息。

**接缝 C：进程监督器 per-session 还是 shared。** 选定：**每个会话一个驱动子进程 + 一个 Chrome**（与 `drivers/cdp/harness.go` 一致，driver-cdp 当前单会话干净启停语义）。理由：driver-cdp 的会话/进程模型是 1:1，暖复用在会话池层做（Parked 会话保留其子进程）；shared 多会话复用属驱动侧后续能力，不在本 change。监督器把"启动子进程 + `NewUDSDialer` 拿客户端 + 适配为 `core.BrowserNode`"封装为 `core.Launcher.Launch` 的实现。监督器以 POSIX 进程组管理 driver 与 Chrome 后代，先整组 `SIGTERM`、超时后整组 `SIGKILL`；驱动输出只保留最近 1 MiB，避免长期运行无界占用内存。`New` 保留冻结的兼容签名，production composition root 使用 `NewWithRuntime` 传入真实 recovery 配置。

**接缝 D：驱动配置形态。** 选定 `runtime.driver` 子段（`runtime` 已由 config 注册为合法顶层 key，子 schema 由 transport/本 capability 拥有），字段：`enabled`（默认 false）、`kind`（默认 `cdp`）、`command`/`args` 或 `venv_python`（定位驱动子进程）、`chrome_path`（透传 `PRAXIS_CHROME_PATH`）、可选 `tier_map`。理由：与既有 `runtime.pool/recovery/guardrail/proxy` 同层，`ParseRuntimeConfig` 已是强类型解析先例；避免新增顶层 key 触发 config spec 变更。

### Quality Attributes

- **安全/责任使用**：headful 真实 Chrome、无 TCP 调试端口由驱动保证；硬挑战经驱动 `onEscalation` 升级人工（既有）。启用驱动是显式配置，默认关闭。监督器以明确 allowlist 构造子进程环境，不把 daemon 的 Vault master key、`PRAXIS_VAULT_*`、云凭据、DSN/token 或代理变量交给外部驱动。
- **可靠性**：监督器探活超时即判失败并携子进程输出；SIGTERM 优雅 + 强杀兜底，无孤儿；会话获取失败 Run 安全失败（I-6）。
- **可观测性**：真实 runner 实现 `ReplayTelemetry(runID)` 即自动接上既有 `observedReplayRunner` 的 Trace/网络留痕，`/system` 的 replay telemetry 由 unavailable 转可用。
- **可测试性**：适配器/监督器可单测（监督器对空实现/fake 二进制探活）；真实 Chrome e2e 由 `PRAXIS_DRIVER_E2E=1` 门控，无驱动 daemon e2e 由 `PRAXIS_DAEMON_E2E=1` 门控，默认 `go test ./...` 不拉起 daemon 或浏览器。
- **可部署性**：启用驱动需本机 driver-cdp `.venv` + 真实 Chrome；无这些时保持空池、诚实失败。

### Complexity and Exceptions

- 新增两个小包（`driverproc`、`nodeadapter`）与一个真实 runner：都解决当前真实复杂度（把已实现零件接起来），非 speculative。监督器逻辑绝大部分来自现有 `drivers/cdp/harness.go`。
- 契约扩展（租约携带句柄）是最小 API 面：只增只读访问器，不改会话池调度与护栏语义；回滚方式为置空 `runtime.driver`（装配回到空池，访问器无消费方即无影响）。
- 不引入新第三方 Go 依赖；不引入控制面 Python/Node 依赖（驱动经子进程隔离）。

## Decisions

- **D1**：回放经**扩展后的会话租约**取得 `BrowserNodeClient + SessionHandle + PageRef`，在会话池护栏内借用、回放后归还；当前页由 adapter 透明跟踪（选项 A-1）。替代：runner 自持 dialer 另开连接（否决，旁路护栏、违 I-3）。
- **D2**：新增 `internal/transport/nodeadapter` 承载 `BrowserNodeClient → core.BrowserNode` 适配，作为 I-1 落点；生产 `LaunchRequestBuilder` 接收完整 `core.Identity` 并单源派生指纹；T0/T1/T3 未来复用同一适配。替代：把适配内联进监督器（否决，复用性差、边界糊）。
- **D3**：进程监督器实现 `core.Launcher`，会话/进程/Chrome 为 1:1，暖复用在会话池层；驱动及其后代用进程组整体回收，production 使用真实 `RuntimeConfig.Recovery`。替代：shared 多会话驱动（否决，属驱动侧后续能力）。
- **D4**：驱动配置落 `runtime.driver` 子段，`enabled` 默认 false。替代：新增顶层 `driver` 段（否决，触发 config spec 变更且与 runtime 语义重叠）。
- **D5**：探索链路真实 dialer = 监督器拉起子进程 + `NewUDSDialer`；`NodeDialer` 签名不变，装配点分支注入。替代：给 `ExploreService` 传监督器（否决，探索只需 `DialFunc`，保持接缝最小）。
- **D6**：真实 replay runner 注入 Vault resolver 与 deterministic self-heal hook。Vault resolver 仅用于 interpreter 内存解引用与出口脱敏；driver-side Secret Broker provisioning 不在本 change，未配置时 `secret_ref` 动作结构化失败且明文不过 gRPC/环境边界。daemon 内只装配 L1 本地重定位；需要认知的 L2/L3 在未配置 Cognition Router 时按 I-6 升级人工，不在底座内嵌 Agent。
- **D7**：完整 checkpoint state 尚无 interpreter 契约时，runner 不以 `NodeID` 猜测续跑：首个浏览器动作前同步持久 `replayrun:non-resumable:v1`，任何 `Resume` 在借浏览器前拒绝，满足“不可安全续跑者安全收尾”并避免重复副作用。

## Risks / Trade-offs

- [监督器/Chrome 生命周期泄漏（孤儿进程）] -> 复用 harness 的 SIGTERM + `WaitDelay` 强杀 + 残留守卫；e2e 断言 CloseSession 后 Chrome 退出。
- [租约句柄暴露被误用绕过护栏] -> 访问器只读、仅回放消费；租约释放仍经会话池；加静态/运行时守护测试断言回放取会话必经 `Acquire`。
- [真实站点/反爬导致 e2e 偶发失败] -> 全链 gate 只断言"传输+结晶+回放"结构闭环与 `token_cost==0`，用稳定的免登录页面；抗检测成败留 `live-site-e2e-acceptance` 与驱动基准。
- [控制面误引入 Python 依赖] -> 驱动经子进程 + gRPC 契约隔离，监督器只 `exec` 外部进程，Go 侧零 Python import；加依赖边界静态检查。
- [启用驱动后本机缺 venv/Chrome] -> 监督器启动即探活失败并结构化报错；建议启用前跑 `make driver-cdp-venv`。
- [daemon 环境机密泄漏给外部 driver] -> 子进程环境使用显式最小 allowlist；机器测试否定 `PRAXIS_VAULT_*`、Vault master key、云凭据、DSN/token/secret/key 与代理变量继承。
- [driver 无生产 Secret Broker 时机密动作不可执行] -> 保持 `%vault:%` 引用在线格式并结构化失败，不降级传明文；在独立 change 中设计最小授权、可撤销的 driver-side provisioning 通道后再开放成功 gate。
- [不完整 checkpoint 导致恢复重复副作用] -> 动作前写 non-resumable marker，`Resume` 早拒绝；完整状态快照需覆盖步输出、branch/loop 与当前页，未实现前不伪装续跑。

## Migration Plan

- 部署：默认配置不变（`runtime.driver` 缺省 = 空池，I-6），现网/CI 行为零变化。启用真实驱动需：`make driver-cdp-venv` 备好 `.venv`、本机装 `channel=chrome` 的真实 Chrome、配置 `runtime.driver.enabled: true` 并给出 `venv_python`/`chrome_path`。
- 回滚：置空或删除 `runtime.driver`（或 `enabled: false`），装配回到 `NoTransportDialer`/`noDriverReplay`/空池——与本 change 之前逐字一致。租约访问器无消费方即无副作用。
- 兼容：`BrowserNode` proto 14 方法零改动（守 I-1）；`core.Session`/`SessionLease` 只增只读访问器，FakeNode 与测试实现已机械补齐，不改变会话池调度语义。
- 机密动作：driver 进程不继承 daemon Vault 环境；未配置独立 driver Vault 时，`secret_ref` 真实回放安全失败。该限制不影响无机密的探索/结晶/回放闭环。
- 崩溃恢复：本 runner 产生的 checkpoint 明确标记不可续跑；恢复请求安全失败，不从技能起点重放。完整 checkpoint adapter 落地后方可迁移为可续跑标记。

## Open Questions

- driver-cdp 暖复用（Parked 会话保留子进程）与监督器的空闲回收如何协调 TTL：本 change 先按会话池既有 TTL/LRU 关闭子进程；若发现真实 Chrome 冷启动成本过高，再评估进程级预热池（记为后续）。
- `tier_map`（T0/T1/T3→driver 二进制）在只有 T2 驱动时保持单档；多档接入随各档真实驱动 change 落地。
