## Context

蓝图 03 §1-3 是"高强度档"目标的技术核心，其决定性认知有三条：(1) 反机器人检测分三层且各自独立（①JS 指纹 / ②TLS 网络 / ③自动化协议），第③层是"悬崖"（Playwright 系补丁仍泄漏，唯裸 CDP 系 0 拦截）；(2) **没有一个万能隐身浏览器**——同一批工具在 25/31 目标上判定一致、信号只集中在少数目标，且 T2/T3 更贵、Firefox 系（camoufox）在个别 CDN 反被拦，"没有免费的最强"；(3) 最优策略是**按目标站点选最小够用档 + 被拦升档 + 记住每域最优档 + 定期重探针**（快照非永久，检测方持续进化）。这三条把 M3 的隐身完备落成三件事：一条可热切换的隐身阶梯（T0–T3）、一套确定性自动选档、一份升级记忆。

M1/M3 兄弟已把所有接缝冻结但整条阶梯与选档控制面无人编排：

- **传输契约与档位枚举**：`browsernode-contract`（M0，14 方法 `BrowserNode`、`Tier{T0..T3}`、`Caps{supported_tiers, js_execution, fetch, multimodal_*}`、`ProxySpec`）；`internal/transport/core/types.go` 领域镜像 `Tier`/`Caps`/`ProxySpec`/`Geo`，`Tier.Compatible(have)` 注释明写"更细的降档兼容留待 stealth-ladder-tiers"。
- **T2 参考实现**：`transport-driver-cdp-t2`（M1，已实现归档）——`driver-cdp` 实现 `BrowserNode` 全部原语、裸 CDP over pipe、无 `Runtime.enable`、`Capabilities` 声明 T2 能力、"诚实的已知边界与升级人工"（`onEscalation`），并沉淀 in-memory fake 驱动与契约测试骨架（守 I-1 可替换）。
- **会话池与身份库**：`session-pool`（M1）——暖复用"同身份且兼容档位"（键为身份、档位按 `Tier.Compatible` 过滤）、按域并发/速率护栏、可选代理出口编排（`EgressAllocator` 注入点、`runtime.proxy.enabled` 开关、出口地理交自检门）；`profile`（M1）——身份轮换阈值/候选集、地理一致选取、一身份一状态目录。
- **自检门**：`browser-lifecycle` + `stealth-selfcheck`（M1）——Warming 自检门消费 `CoherenceReport`，按 `CoherenceFail`/`GeoMismatch` 拒启。
- **记忆存储**：`skill-registry`（M0）——`SITE_MEMORY{domain, best_tier, best_identity}` 已持久化，requirement 明写"档位探测与更新策略由 M3 stealth-ladder-tiers 实现"。
- **M3 兄弟**：`fingerprint-coherence`（提供 `(profile, seed)`→`FingerprintSpec` 关系型派生 + 地理校正，并在 `LaunchSessionRequest` 追加可选 `FingerprintSpec` 字段）；`behavior-synthesis`（提供行为强度按 `Caps` 协商 OS 级 vs CDP 回退、行为一致性判据）。二者都把"整体选档、升级记忆、T3 代理轮换编排"显式留给本 change。
- **升级人工承载**：`cognition-port`（M0）——`EscalationEvent` 结构、`HumanEscalationAdapter`/Router human fallback；`orchestration-governance`（M4，已提案）——Run `NeedsHuman` 审批点、`SITE_MEMORY` 数据面治理。

约束（不可违背）：

- **I-1（本 change 核心）**：四档全部经统一 `BrowserNode` 契约作为受控子进程挂载，档位可热切换、上层不依赖任何具体驱动库（curl_cffi/Patchright/裸 CDP 的语言栈藏在契约之后，可随生态演进平替）。
- **I-6**：选档/探针/升档/升级人工全程确定性本地判定、零 LLM/Cognition，无 Agent 时照常选档、照常 0 Token 回放/批量。
- **I-4**：选档不使回放/批量路径 `token_cost` 偏离 0。
- **I-5**：代理/身份凭据只进 Vault、只经 `%vault:...%` 占位；记忆 `best_identity` 只存身份标签、不含明文。
- **I-3**：T3 代理轮换时出口地理与画像地理一致，冲突复用既有 `GeoMismatch` 拒启，绝不制造矛盾。

stakeholders / 下游：M3 里程碑验收（SC3 多站选档、SC4 硬目标边界与升级）；`orchestration-governance`（M4，接管 `SITE_MEMORY` 数据面与 `onEscalation`→NeedsHuman 审批回环）；巩固 M1/M2/M3 的整站抗检测闭环。

## Goals / Non-Goals

**Goals:**

- 定义 T0/T1/T2/T3 四档的 `BrowserNode` 契约驱动规格（T2 已实现，补齐 T0/T1/T3），全部受控子进程经 gRPC over UDS 挂载、满足同套契约测试（守 I-1 热切换/可替换）。
- 定义各档 `Capabilities` 声明、档位与指纹/行为强度/地理代理的组合规则、`Tier.Compatible` 降档兼容细化（接口内）。
- 实现闸门探针（首次低成本确定性判定 gate 层）、按站点策略 + 探针选最小够用档、被拦升档状态机（升一档 + 换会话 + 写记忆）、硬挑战 `onEscalation` 升级人工——全程零 Token、无 Agent 照常（I-6/I-4）。
- 实现升级记忆（复用 `SITE_MEMORY`）与其更新/命中/定期重探针策略；记忆不含机密（I-5）。
- 整体选档消费 `fingerprint-coherence`（`FingerprintSpec` 携带）/`behavior-synthesis`（注入强度）/`session-pool`（代理轮换），档位决定强度。

**Non-Goals:**

- 不实现指纹派生本体（`(profile, seed)`→`FingerprintSpec` 关系型 DAG 属 `fingerprint-coherence`，本 change 只按档位消费其强度并经其 `FingerprintSpec` 携带）。
- 不实现行为合成本体（Bezier/Fitts/lognormal/OS 级注入属 `behavior-synthesis`，本 change 只按档位选注入强度/路径）。
- 不实现 Policy Engine 本体与审批流治理（属 `orchestration-governance`；本 change 的 `onEscalation` 落到其 NeedsHuman、记忆落库与其数据面协调）。
- 不实现驱动侧各语言具体实现（T0=curl_cffi / T1=Patchright 的语言栈属驱动子进程实施期；本 change 定义档位契约规格 + 选档/探针/记忆控制面并用 fake 驱动验证）。
- 不实现会话池调度/护栏/暖复用本体（复用 `session-pool`），不改任何 proto、不改 `BrowserNode` 14 方法、不新增持久化表、不新增 config 顶层段。
- 不做服务化多节点（M6）。

## Architecture Assessment

### Existing Design Reuse

- **`transport-driver-cdp-t2`（M1）**：T2 是四档中已实现的一档，其契约测试骨架、in-memory fake 驱动、`Capabilities` 声明、`onEscalation` 语义全部复用；T0/T1/T3 规格与 T2 并列、复用同套契约测试证明可替换。
- **`browsernode-contract`（M0）**：`BrowserNode` 14 方法、`Tier`/`Caps`/`ProxySpec`/`IdentitySpec`/`CoherenceReport` 消息全部复用；无需任何契约演进（`Caps.supported_tiers`+`js_execution` 已足以承载四档声明）。
- **`session-pool`（M1）**：`Acquire(ctx, req, tier)`/`Release` 是选档落地与"换会话"的既有入口；`EgressAllocator` 注入点承载 T3 代理轮换；暖复用消费 `Tier.Compatible`。本 change 只消费这些接口，不改其调度/护栏/暖复用逻辑。
- **`profile`（M1）**：T3 身份轮换复用其 `RotationThreshold`/`CandidateSeeds`/地理一致选取；`best_identity` 指向其身份标签。
- **`skill-registry`（M0）**：`SITE_MEMORY` 存取接口与 SQLite 库复用；本 change 兑现其显式让渡（探测/更新策略）。
- **`fingerprint-coherence`/`behavior-synthesis`（M3）**：整体选档按档位消费其派生强度/注入路径，经既有 `LaunchSession`（含 `FingerprintSpec`）与 `BehaviorParams` 携带；不实现其本体。
- **`cognition-port`（M0）**：`onEscalation` 复用其 `EscalationEvent` 结构与 `HumanEscalationAdapter`/human fallback 作为升级人工承载之一（但升级判定确定性、不吃 Token、无 Agent 照常）。
- **测试模式**：沿用 M0/M1 的纯逻辑单测、契约测试（in-memory fake 驱动同套套件）、不变量守护测试（静态 import 校验 + 运行时断言）。

无法复用、需本变更新建的：闸门探针（gate 层确定性分类）、最小够用档选择、被拦升档状态机、`onEscalation` 升级编排、组合规则、升级记忆更新/重探针策略、T0/T1/T3 档位契约规格——这些是"隐身阶梯 + 选档 + 记忆"的本体，代码库中只有 T2 一档与空的选档控制面。

### Boundaries and Ownership

- **capability 归属**：三个 New capability——`stealth-ladder`（档位契约规格 + 组合规则 + `Tier.Compatible` 细化 + 诚实边界）、`tier-selection`（探针 + 选档 + 升档状态机 + `onEscalation`）、`site-memory`（记忆更新/命中/重探针，经 `skill-registry` 存取）。代码位置：`internal/stealth/`（选档编排/探针/升档/升级/组合规则）+ `internal/stealth/memory`（记忆策略）；`Tier.Compatible` 降档细化落 `internal/transport/core/types.go`（接口内）；T0/T1/T3 驱动契约与 fake 验证落 `drivers/`（实施期，gate）。
- **调用关系**：会话请求入口 →（`tier-selection` 选档）→ `session-pool.Acquire(ctx, req, tier)` →（`profile` 选身份 + `fingerprint-coherence` 派生 `FingerprintSpec` + `session-pool` 代理编排）→ `BrowserNode.LaunchSession` →（`stealth-selfcheck` Warming 自检门）→ Ready；运行中被拦 →（`tier-selection` 升档）→ `session-pool.Release`+`Acquire`（更高档）；硬挑战 →（`tier-selection` `onEscalation`）→ `EscalationEvent` → `orchestration-governance` NeedsHuman；成功/升档 →（`site-memory`）→ `skill-registry.SITE_MEMORY`。**无调用边**：`internal/stealth` → 具体驱动库（只经 `BrowserNode` 契约，I-1）；`internal/stealth` → LLM/Cognition（选档零 Token，I-6；升级人工经确定性事件而非 LLM 请求）。
- **数据/状态所有权**：升级记忆归 `skill-registry` `SITE_MEMORY`（本 change 是探测/更新策略的拥有者，存储归 registry）；探针结果与升档状态（当前档、已升档次数）为**请求内/Run 内进程结构**，请求结束即释放；代理/身份凭据归 Vault；`FingerprintSpec` 从 `(profile, seed)` 确定性派生无需存储；`token_cost` 归解释器 RunContext（本包不触碰）。
- **失败/超时/取消/并发/资源释放**：探针受时间预算（ctx deadline）；升档换会话经 `session-pool` 既有 `Release`（归还并发配额、Drain/Close 不泄漏）；升档严格单调、单请求内顺序推进（同一时刻至多一个会话在升档），达顶转升级人工止损；记忆写入失败降级为告警、不影响本次会话结果（幂等：下次同域会再次探测/记忆）；跨请求选档器实例互不共享升档状态。
- **档位与选档的职责切分（load-bearing）**：`stealth-ladder` 拥有"每一档是什么/能力/组合规则/降档兼容/诚实边界"（静态档位语义）；`tier-selection` 拥有"这次用哪档/被拦怎么办/硬挑战怎么办"（动态选档编排）；`site-memory` 拥有"这个域历史上哪档最优/何时该重探"（跨 Run 记忆策略）。三者经 `Tier` 枚举与 `SITE_MEMORY` 记录解耦。

### Options and Rationale

- **选档落点：池之上的请求入口 vs 塞进 `session-pool` vs 塞进解释器**——选择**池之上的请求入口（`internal/stealth`）**。蓝图 04 §5 时序把"选档"画在池调度器旁，但选档是与"调度/护栏/暖复用"正交的关注点：把探针/升档状态机/`onEscalation` 塞进 `session-pool` 会把选档策略耦进池的调度骨架、模糊"池只管调度、不管选哪档"的边界，且 `session-pool` spec 已冻结（M1 归档）。选档器在请求入口决策，产出 `tier` 后经既有 `Acquire(ctx, req, tier)` 落地——池收到具体档位、不感知"为何选/为何换"，`session-pool`/`profile`/`lifecycle` 三切片零改动（与 `fingerprint-coherence` 在启动适配边界派生 `FingerprintSpec`、三切片零改动同构）。塞进解释器则破坏 I-4 编译期隔离（选档不该把传输策略耦进回放引擎）。
- **闸门探针的实现：新增探针 RPC vs 组合既有原语**——**组合既有原语**。探针只需"低成本判定 gate 在哪层"：一次轻量 T0 请求（curl 形状）+ 对响应的确定性分类（返回挑战页 / 要求 JS / 协议层拦截标志），必要时用 `Snapshot`/`Assert` 判定挑战页特征。全部经既有 `BrowserNode` 方法 + 确定性分类器达成，无需新增 RPC、不动 proto、天然 0 Token。新增探针 RPC 会扩大 `BrowserNode` 方法集（破坏"恰好 14 方法"约束）且把探测逻辑下沉到驱动、削弱控制面的确定性判定。
- **被拦升档=换会话 vs 原地升级会话**——**换会话**（`Release` 旧 + `Acquire` 新档）。档位在会话创建时绑定驱动子进程与指纹/行为组合（蓝图 04 §1"会话绑定档位与出口"），原地升级需要驱动进程热变形（跨语言子进程不可行且违背"一身份一进程"）；换会话经 `session-pool` 既有 `Release`/`Acquire` 干净完成、护栏计数不泄漏。这也让升档天然复用池的暖复用（高档会话经 `Tier.Compatible` 降档兼容可被后续低档请求复用）。
- **`Tier.Compatible` 降档细化落点：`stealth-ladder` spec + `core/types.go` 接口内 vs MODIFIED `session-pool`**——**落 `stealth-ladder` + 接口内细化，不 MODIFIED `session-pool`**。`session-pool` spec 的"同身份且兼容档位"里"兼容"始终委托 `Tier.Compatible`（spec 文本不含"档位相等"字样），细化该函数使"高档可服务低档请求"不改变 spec 文本——正是 `core/types.go` 注释预留的"接口内实现细化"。降档兼容的**语义**属于阶梯（哪档能覆盖哪档），故规格落 `stealth-ladder`；`session-pool` 消费它、行为契约不变。见 D6。
- **升级人工路径：确定性事件 vs 经 Cognition LLM 请求**——**确定性事件**。硬挑战升级人工是"放弃自动对抗、交人"，不是"请 Agent 想办法"（后者会烧 Token 且违背 SC4"不盲目对抗"）。故 `onEscalation` 产出结构化 `EscalationEvent`（复用 cognition 的结构语义）交 `orchestration-governance` NeedsHuman，无 Agent 时照常（I-6）。这与 `self-heal` 的 L2/L3 经 Router 发 LLM 请求**不同**：自愈是"请 Agent 重定位/重规划"（认知任务），选档升级人工是"确定性放弃 + 交人"（非认知任务）。
- **被拦/硬挑战判定：控制面确定性分类器 vs 驱动上报**——**控制面确定性分类器**（消费 `Snapshot`/`Assert`/`NetworkSignal` 挑战特征 + 驱动 `onEscalation` 诚实边界）。`driver-cdp` 已把 `onEscalation` 冻结为驱动侧诚实边界钩子（无 proto 方法），控制面据既有多模态/网络信号做确定性挑战页分类，区分"软拦截（可升档）vs 硬挑战（升级人工）"。这保持 0 proto 变更、0 Token，且判定逻辑集中在控制面可测。
- **记忆存储：复用 `SITE_MEMORY` vs 新建记忆表**——**复用**。`skill-registry` 已建 `SITE_MEMORY{domain, best_tier, best_identity}` 并显式让渡探测/更新策略；本 change 是兑现方，消费既有存取接口、定义策略（与 `locator-repository` 兑现 `Locator.strategy`、`self-heal` 定义 `HealRecord.level` 枚举同构）。新建记忆表会与 registry 数据面重复、增迁移负担。
- **配置化 vs 包内常量**——**包内保守常量**（探针预算、升档上限、重探针 TTL、选档阈值）。`openspec/specs/config/spec.md` 顶层段是冻结面（未知顶层 key 报错），为 M3 期无需用户调节的选档标定新增 `stealth` 顶层段需 MODIFIED config、不成比例；随 M4 `orchestration-governance` 配置治理统一开段。T3 代理启用复用既有 `runtime.proxy.enabled`。见 D10。

### Quality Attributes

- **安全（I-5）**：代理/身份凭据只经 `%vault:...%`（复用 `ProxySpec.CredentialSecretRef` 与 Vault），记忆 `best_identity` 只存身份标签；探针/升档/升级事件日志脱敏，否定用例守护（发往升级事件与记忆的字段无明文）。
- **可靠性/可用性（I-6）**：选档/探针/升档/升级人工零外部依赖，无 Agent 照常；升档达顶止损升级人工、不无限硬闯；记忆写入失败降级告警、不影响本次会话；换会话经 `session-pool` 既有护栏不泄漏。
- **性能**：探针低成本（一次轻量 T0 请求 + 内存分类），命中记忆时跳过探针；选档为轻量确定性计算；不无脑上最强档避免 T2/T3 的高内存/时延（curl 58MB vs Patchright 13GB 级）。
- **可测试性**：探针 gate 分类、最小够用档选择、升档状态机、`Tier.Compatible` 降档、记忆更新/重探针、组合规则均为纯逻辑，可用 fake 驱动（各档 `Capabilities`）/fake 探针响应离线单测；契约测试复用 `browsernode-contract` 套件对 T0/T1/T3 fake 驱动运行；不变量转守护测试（见 tasks Architecture Verification）。
- **可观测性**：探针结果/选档决策/升档轨迹/升级事件产生结构化记录（进程内 + 供 M4 观测面采集"被拦升档告警"）；档位与记忆命中可查。
- **可维护性**：档位语义（stealth-ladder）、选档编排（tier-selection）、记忆策略（site-memory）三者经 `Tier` 枚举与 `SITE_MEMORY` 解耦，未来增档（如 T4）或换驱动（mochi 平替 T2）只加档位规格 + 契约测试，不动选档骨架。

### Complexity and Exceptions

- 新增 `internal/stealth/` 一个包（含 memory 子域）+ T0/T1/T3 档位契约规格属**当前真实复杂度**：SC3/SC4 是 M3 里程碑验收本体，roadmap DAG 中 `transport-driver-cdp-t2`+`behavior-synthesis`+`fingerprint-coherence` 的汇聚点，非投机设计。控制方式：本包只做选档编排 + 记忆策略 + 档位规格，不含指纹/行为/调度/存储本体（全部消费上游）；公开面限定为选档器构造器 + 记忆策略查询 + `Tier.Compatible` 细化。
- 新增依赖仅在**驱动侧**（T0 curl_cffi/tls-client、T1 Patchright、T3 camoufox/代理编排），经 `Caps` 协商、有降级路径、许可实施期评估（对齐 R2 nodriver AGPL、R9 多语言运维）；**控制面零新第三方依赖**（探针/选档/记忆纯 Go）。
- 不新增持久化表（复用 `SITE_MEMORY`）、不新增跨进程协议、不新增 config 顶层段、不改任何 proto、不改 `BrowserNode` 14 方法。回滚：撤选档装配即回落"显式档位"（调用方直接传 `tier`），T0/T1/T3 驱动不注入即回落 T2/空池，`Tier.Compatible` 细化可退回精确匹配——无 proto/持久化/配置变更。

## Decisions

- **D1：选档编排落 `internal/stealth/` 新包、在会话请求入口决策，产出 `tier` 经 `session-pool.Acquire` 落地；`session-pool`/`profile`/`lifecycle` 三切片零改动。** 替代：塞进 `session-pool`——否决，耦合选档策略进池调度骨架、动 M1 归档 spec；塞进解释器——否决，破坏 I-4 编译期隔离。
- **D2：闸门探针由既有 `BrowserNode` 原语组合（轻量 T0 请求 + 确定性响应分类），不新增探针 RPC、不动 proto。** 替代：新增探针 RPC——否决，破坏"恰好 14 方法"约束且把探测下沉驱动、削弱控制面确定性判定。
- **D3：被拦升档 = 换会话（`Release` 旧 + `Acquire` 新档），不原地热变形会话。** 替代：原地升级——否决，档位绑定驱动子进程与组合，跨语言进程不可热变形且违"一身份一进程"。
- **D4：硬挑战 `onEscalation` 产出确定性 `EscalationEvent` 交 orchestration NeedsHuman，不经 Cognition LLM 请求。** 替代：请 Agent 破解——否决，违 SC4"不盲目对抗"、烧 Token、破 I-6。
- **D5：被拦/硬挑战判定为控制面确定性分类器（`Snapshot`/`Assert`/`NetworkSignal` + 驱动 `onEscalation` 诚实边界），区分软拦截（升档）vs 硬挑战（升级人工）。** 替代：新增驱动上报字段——否决，需动 proto 且 `driver-cdp` 已把 `onEscalation` 冻结为无 proto 方法的诚实边界钩子。
- **D6：`session-pool` 为 New-only、零 MODIFIED。** "会话请求调度"已接受"可选期望档位"（选档只填入具体档位）；"被拦升档=换会话"是池之上编排（经既有 `Release`/`Acquire`，池不感知"为何换"）；T3 代理轮换经既有"可选代理出口编排"的 `EgressAllocator` 注入点 + `profile` 既有身份轮换（"身份声誉风险触发"已在其 requirement）；暖复用"兼容档位"始终委托 `Tier.Compatible`、降档兼容是接口内细化不改 spec 文本。替代：MODIFIED `session-pool` 四条 requirement——否决，无 spec 级行为变化，牵动 M1 归档 spec 且收益为零（与 `behavior-synthesis`/`self-heal` 均落 0 MODIFIED 同构）。
- **D7：`driver-cdp` 为零 MODIFIED。** 其"诚实的已知边界与升级人工"requirement 已冻结 `onEscalation` 与"不盲目对抗硬挑战"，本 change 是其预期消费方（路由到升级人工）；T0/T1/T3 是**并列的新档位驱动规格**（归 `stealth-ladder`）而非修改 T2 契约。替代：MODIFIED `driver-cdp` 细化边界——否决，其 requirement 已足以支撑消费，细化无 spec 级增益。
- **D8：`skill-registry` 为零 MODIFIED，`site-memory` 兑现其显式让渡。** `SITE_MEMORY` 实体与存取接口已就位且 requirement 明写"档位探测与更新策略由本 change 实现"；site-memory 消费既有存储、定义探测/更新/重探针策略（生产者侧策略细化，与 `locator-repository` 兑现 `Locator.strategy` 同构）。替代：MODIFIED `skill-registry` 加策略字段——否决，牵动 M0 归档契约、收益为零（本 change 是唯一策略拥有者）。
- **D9：`browsernode-contract` 为零 MODIFIED。** `Caps{supported_tiers, js_execution, fetch}` 已足以承载四档声明；`FingerprintSpec` 的 `LaunchSession` 携带由 `fingerprint-coherence` 追加，本 change 只消费；无新增 RPC、`BrowserNode` 保持 14 方法。替代：本 change 追加档位/探针字段——否决，与 `fingerprint-coherence` 的契约演进重复且无必要。
- **D10：选档标定（探针预算、升档上限、重探针 TTL、选档阈值）以包内保守常量冻结，配置化留 M4；T3 代理启用复用既有 `runtime.proxy.enabled`。** 替代：立即开 `stealth` config 顶层段——否决，config 顶层段是冻结面（未知 key 报错），为 M3 期无需用户调节的标定动配置契约不成比例，随 M4 治理统一开段。
- **D11：整体选档由档位确定性决定指纹/行为/代理强度——本 change 只选强度并经既有契约携带，本体归 `fingerprint-coherence`/`behavior-synthesis`。** 替代：本 change 自持指纹/行为派生——否决，重复兄弟 change 本体、越界；共享 `(profile, seed)` 单源，本 change 按档位选强度即可（与 `behavior-synthesis`/`fingerprint-coherence` 共享 seed 派生不同面同构）。

## Risks / Trade-offs

- [军备竞赛（R1）：检测方进化使某域记忆档位过期，盲信旧档位导致被拦或过度用高档] -> 记忆按快照对待、定期重探针复核（`site-memory` requirement），发现更低档够用则下调；重探针周期以保守常量冻结、M4 配置化。
- [探针误判 gate 层：探针判低了导致首次即被拦、判高了浪费高档成本] -> 探针误判由被拦升档状态机兜底（判低→被拦→升档→记忆纠正），判高由重探针下调纠正；探针分类阈值保守取值 + 单测覆盖 gate 分类用例。
- [被拦/硬挑战判定不准：软拦截误判为硬挑战（过早升级人工）或反之（硬挑战硬闯烧资源）] -> 判定为控制面确定性分类器、集中可测；保守取"疑似硬挑战即升级人工"（不盲闯，符合 SC4/N3）；分类特征以基准站点样本校准。
- [升档换会话的时延/成本：每次升档重启更高档进程（T2/T3 重）] -> 升档严格单调单请求内有限次（至顶止损）；高档会话经 `Tier.Compatible` 降档兼容被后续复用摊薄成本；不无脑上最强档（选最小够用档）从源头减少高档启动。
- [T3 代理/身份轮换与 `fingerprint-coherence` 地理校正落地前不一致] -> T3 出口地理经既有 `GeoMismatch` 拒启兜底（不制造矛盾）；`fingerprint-coherence` 落地前用 fake 指纹先行，落地后以其地理校正为准、选档契约不变。
- [多语言驱动运维复杂度（R9）：T0 curl_cffi / T1 Patchright / T3 camoufox 分属不同语言栈] -> 全部经 `BrowserNode` gRPC 子进程隔离（I-1），控制面零新依赖；驱动打包为受控子进程、经 `Caps` 协商与降级；许可（nodriver AGPL 等，R2）实施期评估。
- [跨 change 实现未落地（`fingerprint-coherence`/`behavior-synthesis`/T0/T1/T3 驱动），接口衔接漂移] -> 控制面选档/探针/记忆纯逻辑以 fake 驱动/fake 指纹先行（tasks 明确 gate）；契约测试复用 `browsernode-contract` 套件锁定档位可替换语义；整体选档的指纹/行为半边按 gate 解锁。

## Migration Plan

全新能力 + 兑现既有接口预留，无存量迁移。随 `praxisd` 二进制包含 `internal/stealth/`；选档接入会话请求入口装配层（不接入即回落"调用方显式传 `tier`"的既有行为）。`Tier.Compatible` 降档细化落 `core/types.go`（接口内，注释已预告）。T0/T1/T3 驱动随各自子进程实施期落地（先 fake 驱动过契约测试，真实驱动就绪后经 `BrowserNode` 注入、控制面零改动）。升级记忆经 `skill-registry` 既有 `SITE_MEMORY` 存取，无新表。

回滚：撤选档装配 → 回落显式档位；T0/T1/T3 驱动不注入 → 回落 T2/空池；`Tier.Compatible` 退回精确匹配 → 回落 M1 暖复用语义；记忆策略停用 → `SITE_MEMORY` 保留可查、不再更新。无 proto / 持久化 schema / 配置顶层段变更，旧调用方不受影响（I-6 空池形态仍合法）。

## Open Questions

- 闸门探针的 gate 分类特征集合（挑战页签名、协议层拦截标志、"需 JS"判据）与各 gate 的置信阈值，实施期以基准站点样本（蓝图 09 参考的 31 目标类）校准后冻结为常量。
- 被拦 vs 硬挑战的判定特征（哪些信号归"软拦截可升档"、哪些归"硬挑战升级人工"），实施首任务与 `multimodal-sensing` 的 `NetworkSignal`/挑战页采集能力对齐。
- 重探针周期、每 Run 升档次数上限、探针时间预算的保守初值，实施期校准后冻结常量，M4 配置化时复核。
- T3 代理轮换池的编排细节（`EgressAllocator` 是否需要档位上下文以做 T3 专属轮换，还是经 `runtime.proxy.enabled` + 选档层判定即可），与 `session-pool` 既有 `EgressAllocator` 接口对齐；若需接口微调，回 `session-pool` change 流程评估（当前设计不需要）。
- `SITE_MEMORY` 数据面在 M4 `orchestration-governance` 接管后的读写单源与并发一致性约定，提案期与其对齐（本 change 先经 `skill-registry` 存取兜底）。
- 整体选档中"档位→指纹/行为强度"的具体映射档次（如 T1 的 JS 指纹强度、T2/T3 的完整指纹是否有档内差异），与 `fingerprint-coherence`/`behavior-synthesis` 提案期对齐 `Caps` 协商位。
