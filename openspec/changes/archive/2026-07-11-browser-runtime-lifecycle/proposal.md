## Why

Agent-RPA 要"自动管浏览器"：Agent 只表达意图，底座负责按需拉起浏览器、在身份一致的前提下投入使用、空闲回收、崩溃续跑。蓝图 04 把这套运行时定义为 **Profile → Session → Page** 三层资源模型 + 生命周期状态机 + 会话/Profile 池，是 M1 首个垂直切片"探索→结晶→0 Token 影子回放"的执行地基：没有它，`replay-interpreter-zero-token` 无处申请会话（roadmap DAG：`browser-runtime-lifecycle → replay-interpreter-zero-token`）。

契约（`browsernode-contract`）已把"做什么"钉死，但"何时启动、如何自检、怎么复用、崩溃如何恢复、空闲如何不泄漏"属于**运行时治理**职责，必须单独成一个能力边界。本 change 只**消费** `BrowserNode` 契约与 `daemon-runtime` 组件装配点，**不实现任何具体驱动**（T0–T3 驱动由 `transport-driver-cdp-t2` 等提供）。核心不变量约束是 I-3：会话必须在**指纹自洽、地理一致**通过后才投用，绝不带矛盾上场。

## What Changes

- 新增**生命周期状态机**：`Idle → Launching → Warming（一致性自检）→ Ready → Busy → Ready`，并覆盖 `Recovering`（崩溃/断连）、`Draining → Parked`（空闲回收）、`Parked → Ready`（暖复用命中）、`Parked → Idle`（达 TTL 关闭）、`LaunchFailed/Failed → Idle` 等转移；每个转移有明确触发条件与超时。
- 新增**一致性自检门（Warming gate）**：会话进入 Ready 前，经 `BrowserNode.SelfCheck` 校验指纹面自洽 + 地理一致（时区/语言/`navigator` vs 出口 IP 地理），不通过则拒启并触发换身份/换出口重试（守 I-3）。
- 新增**崩溃恢复**：从持久化的 cookies/localStorage、当前 URL、回放进度检查点重建会话并续跑；重试超限进入 `Failed`。
- 新增**会话池**：暖启动优先复用同身份 `Parked` 会话（LRU + TTL 淘汰），冷启动按需新建；空闲超时进入 `Draining` 保存状态后 `Parked`，达 TTL 关闭进程——避免"用完不关"泄漏与"每次全新会话"的可疑感。
- 新增 **Profile 库**：`(profile, seed)` 身份画像的登记、选取与轮换（长跑高频时换身份防声誉累积），持久化路径由身份拥有、跨会话稳定；机密经 Vault，只见 `%vault:...%` 占位（守 I-5）。
- 新增**并发/速率护栏**：按域限制并发会话数与请求速率；可选**代理出口**（本地优先，默认不启用，仅策略要求或声誉风险时启用 T3 出口）。
- 将上述能力以 `daemon-runtime` 的 `Component`（`transport` 装配位）形态接入，替换其空实现占位。

## Capabilities

### New Capabilities
- `browser-lifecycle`: 单个会话的生命周期状态机与自动启停/恢复——`Launching/Warming/Ready/Busy/Recovering/Draining/Parked` 状态与转移、Warming 一致性自检门（I-3）、检查点驱动的崩溃恢复、空闲回收不泄漏。
- `session-pool`: 会话/资源池调度——暖启动复用（LRU + TTL 的 Parked 池）、冷启动新建、按域并发/速率护栏、可选代理出口编排、Draining/Parked 的资源生命周期管理。
- `profile`: Identity Profile 库——`(profile, seed)` 身份画像的登记/选取/轮换、持久化状态（cookies/localStorage/存储路径）的拥有与隔离、身份↔出口地理一致性约束、机密经 Vault 占位引用（I-5）。

### Modified Capabilities
<!-- 无：openspec/specs/ 当前为空（尚无已归档 spec），本 change 不修改既有 capability 的 requirements。对 daemon-runtime 组件装配点的接入属实现层替换，不改其 requirements。 -->

## Architecture Impact

- **对应蓝图**：04 §1（三层资源模型、一身份一进程）、§2（生命周期状态机、自动启停、崩溃恢复、检查点）、§3（会话池/Profile 池、暖复用、并发护栏、本地优先）、§5（会话创建时序：选档/选身份→取画像/出口→LaunchSession→注入→SelfCheck→Ready/拒启重试）；03 §4（一致性引擎、地理一致、持久化真实 Profile）、§7（形状一致性优先、本地优先、一致性校验器拒启）。
- **架构不变量**：I-3（启动自检指纹自洽、地理一致，不带矛盾上场）为本 change 首要守护项；同时经 Vault 占位守 I-5。
- **依赖复用（视为进行中的契约，本 change 不实现其内容）**：
  - `browsernode-contract`：消费 `LaunchSession(IdentitySpec, Tier, ProxySpec)`、`SelfCheck() CoherenceReport`、`SaveState() StatePath`、`CloseSession()`、`Capabilities()`；本 change 只调用契约，不含驱动实现。
  - `daemon-runtime`：以 `Component`（`Start/Stop`）接入 `transport` 装配位，复用其配置加载、结构化日志、优雅停止机制。
- **复用优先**：`openspec/specs/` 当前为空、无既有运行时/池能力可复用；三个 capability 属 roadmap 明确规划的地基能力（非投机抽象）。理由、替代方案、风险与回滚见 design.md。
- **下游依赖**：`replay-interpreter-zero-token`（申请/归还会话、消费检查点续跑）、`fingerprint-coherence`（在 Warming 自检门内注入更完整的一致性引擎）。
- **非目标**：不实现任何具体传输驱动（T0–T3）与其进程管理细节、不实现指纹派生 DAG 与行为合成算法、不实现 Vault 本体（仅约定 `%vault:...%` 引用形态）、不实现站点选档记忆（属 `stealth-ladder-tiers`）、不实现 Orchestrator 排程与工作队列（属 `orchestration-governance`）。

## Impact

- 新增代码：`internal/orchestrator`（池调度器/生命周期管理）、`internal/vault`（Profile 库的占位引用消费）相关运行时组件，落在 `daemon-runtime` 的组件装配点内。
- 依赖：消费 `api/proto/browsernode.proto` 生成的 Go stub；无新增第三方运行时依赖（驱动为独立子进程，经 gRPC/UDS 挂载，不在本 change 内引入）。
- 配置：新增会话池（`max_idle`、`ttl`、`warm_reuse`）、并发/速率护栏（按域）、可选代理出口的配置段，纳入 `praxis.config`。
- 无破坏性变更（首次为运行时引入生命周期/池能力，无既有消费者）。
- 依赖：`browsernode-contract`、`daemon-runtime`（roadmap M0 前置，均视为进行中的契约）。
