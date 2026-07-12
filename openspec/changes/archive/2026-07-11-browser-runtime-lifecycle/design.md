## Context

蓝图 04 定义了 Agent-RPA 的浏览器运行时：**Profile → Session → Page** 三层资源模型 + 会话生命周期状态机 + 会话/Profile 池，对应传统 RPA 的 Robot 运行时，但把"浏览器如何被驱动"抽象到 `BrowserNode` 契约之后（I-1）。本 change 是 M1 首个垂直切片的执行地基：`replay-interpreter-zero-token` 需要向它申请/归还会话并依赖检查点续跑。

当前状态：`openspec/specs/` 为空（无已归档 spec）；`browsernode-contract`（`BrowserNode` gRPC 契约、`IdentitySpec/Tier/ProxySpec/SessionHandle`、`SelfCheck/SaveState/LaunchSession/CloseSession`）与 `daemon-runtime`（单二进制、`Component` 装配点、结构化日志、优雅停止）均为 M0 前置，视为**进行中的契约**。约束焦点：I-3——会话必须在指纹自洽、地理一致通过后才投用，不带矛盾上场；并经 Vault 占位守 I-5。

Stakeholders：回放解释器/Actor（会话消费者）、`transport-driver-cdp-t2`（首个真实驱动实现，本 change 不含）、`fingerprint-coherence`（后续在自检门内注入更完整一致性引擎）、Vault（身份机密拥有者）。

## Goals / Non-Goals

**Goals:**
- 定义并实现单会话生命周期状态机（`Idle/Launching/Warming/Ready/Busy/Recovering/Draining/Parked/LaunchFailed/Failed`），转移有明确触发条件、超时与结构化日志。
- Warming 一致性自检门：经 `SelfCheck` 校验指纹自洽 + 地理一致，区分 `CoherenceFail`/`GeoMismatch` 拒启（I-3）。
- 检查点驱动的崩溃恢复：从持久化 cookies/URL/回放进度续跑，恢复后重新自检。
- 会话池：暖复用（LRU + TTL 的 Parked 池）、冷启动、按域并发/速率护栏、可选代理出口，空闲回收不泄漏。
- Profile 库：`(profile, seed)` 稳定画像、一身份一持久化状态与隔离、身份轮换 + 地理一致约束、机密仅 Vault 占位。

**Non-Goals:**
- 不实现任何具体传输驱动（T0–T3）及其进程/CDP 细节（属 `transport-driver-cdp-t2` 等）。
- 不实现指纹派生 DAG 与行为合成算法（属 `fingerprint-coherence`/`behavior-synthesis`）；本 change 只**调用** `SelfCheck` 并消费其报告。
- 不实现 Vault 本体（属 `orchestration-governance`）；只约定 `%vault:...%` 占位引用的消费方式。
- 不实现站点选档记忆（属 `stealth-ladder-tiers`）与 Orchestrator 排程/工作队列（属 `orchestration-governance`）。

## Architecture Assessment

### Existing Design Reuse

- **复用 `browsernode-contract`**：全部与浏览器进程的交互经 `BrowserNode` gRPC 契约完成——`LaunchSession(IdentitySpec, Tier, ProxySpec)`、`SelfCheck() CoherenceReport`、`SaveState() StatePath`、`CloseSession()`、`Capabilities()`。本 change **不新增任何驱动侧接口**，仅作为契约消费者，保证 I-1（传输可替换）。
- **复用 `daemon-runtime`**：生命周期管理器与池调度器以 `Component`（`Name/Start/Stop`）接入 `transport` 装配位，替换其空实现占位；复用配置加载、`log/slog` 结构化日志、优雅停止（`Stop` 逆序、超时强退）。
- **无可复用运行时能力**：`openspec/specs/` 为空，无既有池/生命周期实现，故三个 capability 属 roadmap 明确规划的地基（非投机抽象）。

### Boundaries and Ownership

- `browser-lifecycle`：拥有**单会话**状态机与其转移、超时、自检门调用、崩溃恢复、状态持久化触发。不拥有"选哪个会话/身份"的决策。
- `session-pool`：拥有**跨会话**调度——复用/新建决策、Parked 池（LRU+TTL）、按域并发/速率护栏计数、代理出口分配。护栏计数与池容量是其独占状态。
- `profile`：拥有身份画像的登记/选取/轮换与**每身份持久化状态目录**的分配与隔离；机密引用委托 Vault。
- **调用关系**：解释器 → `session-pool` 申请会话 → `session-pool` 向 `profile` 取 `IdentitySpec`、按需取出口 → 驱动 `LaunchSession` → `browser-lifecycle` 走 `Launching→Warming(SelfCheck)→Ready` → 归还解释器。
- **失败/重试/超时/并发/资源释放职责**：自检拒启的重试（换身份/出口）由 `session-pool` 决策、`browser-lifecycle` 执行；崩溃恢复重试上限由 `browser-lifecycle` 拥有；并发/速率护栏由 `session-pool` 拥有；进程/句柄释放由 `browser-lifecycle`（Draining→Parked→Idle 关闭）执行，`session-pool` 触发回收。

### Options and Rationale

- **状态机建模**：显式状态机（枚举 + 转移表）而非隐式布尔标志。理由：蓝图 04 §2 已给出完整状态图，显式转移表可直接映射为单测（非法转移可断言），比散落布尔更可测、更抗回归。
- **暖复用池结构**：按 `(identity, tier)` 键索引的 Parked 池 + 全局 LRU + 每项 TTL。理由：暖复用要求"同身份 + 兼容档位"命中；LRU 控总量、TTL 控单项新鲜度与"非全新会话"的拟人度平衡。替代：仅 TTL 无 LRU —— 无法约束峰值资源，弃用。
- **恢复来源**：优先"最近回放检查点 + 持久化 cookies/URL"，而非重放整段技能。理由：SC5 要求续跑而非从头；检查点由解释器落，运行时只消费其 `StatePath`/进度引用。
- **代理默认关闭**：本地直连为默认（03 §7 本地优先=形状最一致）；仅策略/声誉风险时启用。理由：代理只改第②层 IP，易与宿主指纹造矛盾，默认开反而降隐身。

### Quality Attributes

- **可靠性**：崩溃恢复 + 重试上限 + 恢复后重新自检，避免"复活即矛盾"。空闲回收保证无进程/句柄泄漏。
- **安全（I-5）**：机密只经 Vault 占位；恢复与持久化路径断言无明文落盘/入日志。
- **一致性（I-3）**：Warming 自检门是唯一进入 Ready 的关口，`CoherenceFail`/`GeoMismatch` 均拒启。
- **可观测性**：每次状态转移含 `session_id/from/to/reason` 结构化日志；池暴露空闲数/并发数/按域计数。
- **可测试性**：状态机、LRU+TTL、护栏计数为纯逻辑，单测覆盖；真实进程行为（启停/恢复/自检/不泄漏）用 integration 测试 + in-memory fake `BrowserNode` 隔离契约边界。
- **可部署性**：作为 `daemon-runtime` 组件随单二进制启停，无独立部署单元。

### Complexity and Exceptions

- **未新增跨模块基础设施**：无新服务、新存储、新协议；驱动子进程与 gRPC/UDS 由 `browsernode-contract` 已引入。新增的仅是控制面内的运行时状态管理，属 roadmap 规划范围，复杂度对应真实需求（自动启停/恢复/池化），非投机。
- **例外记录**：本 change 消费尚未冻结的 `browsernode-contract`/`daemon-runtime`——以 in-memory fake 驱动 + 组件接口双向解耦，契约变动仅影响适配层，回滚见下。

## Decisions

- **决策 1：生命周期与池分离为两个 capability（`browser-lifecycle` vs `session-pool`）。** 理由：单会话状态演进与跨会话调度是两类关注点，分离后各自可独立测试与演进（后续 `fingerprint-coherence` 只动自检门、`stealth-ladder-tiers` 只动选档，互不牵连）。替代：合成单一 runtime capability —— 边界模糊、测试耦合，弃用。
- **决策 2：自检门是进入 Ready 的唯一关口，且崩溃恢复后必须复检。** 理由：I-3 要求任何投用会话都自洽；"恢复"会重建进程，必须再次校验，否则恢复路径成为绕过 I-3 的后门。替代：恢复走快路径跳过自检 —— 违反 I-3，弃用。
- **决策 3：本 change 只依赖 `BrowserNode` 契约，不含任何驱动实现，并提供 in-memory fake 驱动用于测试。** 理由：守 I-1 且让本 change 可在真实驱动就绪前独立验证。替代：直接内联 CDP 驱动 —— 侵蚀 I-1，弃用。
- **决策 4：Profile 持久化目录一身份一份、由 `profile` 拥有并隔离。** 理由：一身份一进程需要状态隔离防串味（04 §1/03 §4）。替代：共享用户数据目录 —— 跨身份指纹串味，弃用。

## Risks / Trade-offs

- [依赖 `browsernode-contract`/`daemon-runtime` 尚未冻结，接口可能变动] -> 用 in-memory fake `BrowserNode` 与 `Component` 接口双向解耦，契约变动只需改适配层；契约测试守住行为约束。
- [暖复用会话可能持有过期/被站点失效的会话状态] -> Parked TTL + 复用后仍经 Warming 自检门复检；自检不过则丢弃冷启动。
- [崩溃恢复可能"复活"一个已不自洽的身份/出口] -> 恢复后强制重新自检，`GeoMismatch`/`CoherenceFail` 即判失败重建或换身份。
- [按域护栏在崩溃恢复/淘汰并发场景下计数漂移] -> 计数变更集中在池调度器单点、与生命周期事件绑定，单测覆盖"新建/复用/回收/恢复"四路径计数不重复不泄漏。
- [空闲回收与正在复用产生竞态导致进程泄漏或误杀] -> Draining/Parked/Idle 转移串行化到会话状态机单点，回收前检查复用占用标记。

## Migration Plan

- 首次为运行时引入生命周期/池能力，无既有消费者、无数据迁移。作为 `daemon-runtime` 的 `transport` 装配位组件上线：`Start` 时初始化空池、`Stop` 时 Drain 全部会话并关闭进程（复用 daemon 优雅停止）。
- **回滚**：将该组件退回空实现占位即可（daemon 装配点设计允许以替换实现方式接入/退出，不改生命周期机制），无残留状态需清理（Parked 会话在 `Stop` 时已关闭）。

## Open Questions

- 检查点的具体载体与粒度由 `replay-interpreter-zero-token` 定义；本 change 只消费其进度引用/`StatePath`，二者接口在该 change 提案时对齐（不阻塞本设计）。
- 代理出口池的来源与住宅出口供给策略属 T3/`stealth-ladder-tiers`；本 change 只定义"启用条件 + 地理一致约束 + 交自检"的消费契约。
