# Proposal: stealth-ladder-tiers

## Why

M3 里程碑「隐身阶梯完备」的验收主线是 SC3（多站自动选档）与 SC4（硬目标边界与升级人工）。蓝图 03 §1-3 给出的核心认知是：反机器人检测分三层且各自独立（①JS 指纹 / ②TLS 网络 / ③自动化协议），**没有一个万能隐身浏览器**，最优策略是"先判断目标 gate 在哪一层、按站点选最小够用档、被拦即升档、记住每域最优档"。当前这条能力的地基已在 M1/M3 兄弟备齐但整条阶梯与选档控制面无人编排：`transport-driver-cdp-t2` 已实现 T2（裸 CDP over pipe、无 `Runtime.enable`、`Capabilities` 声明 T2 能力、"诚实的已知边界与升级人工"含 `onEscalation` 钩子）并沉淀了 in-memory fake 驱动与契约测试骨架（守 I-1 可替换性）；`internal/transport/core/types.go` 冻结了 `Tier{T0,T1,T2,T3}` 领域枚举、`Caps{SupportedTiers, JSExecution}`、`ProxySpec{URL, CredentialSecretRef, Geo}` 与 `Geo` 一致性判定，并在 `Tier.Compatible(have)` 注释里明确"更细的降档兼容留待 stealth-ladder-tiers"；`session-pool` 已有暖复用（"同身份且兼容档位"）、按域并发/速率护栏、可选代理出口编排（本地优先、`EgressAllocator` 注入点）；`profile` 已有身份轮换阈值与地理一致选取；`browser-lifecycle` 的 Warming 自检门已按 `CoherenceFail`/`GeoMismatch` 拒启；`skill-registry` 已持久化 `SITE_MEMORY{domain, best_tier, best_identity}` 并**显式声明"档位探测与更新策略由 M3 stealth-ladder-tiers 实现"**；同期 M3 兄弟 `fingerprint-coherence`（提供 `(profile, seed)` 指纹派生 + 地理校正 + `LaunchSessionRequest.FingerprintSpec` 携带）与 `behavior-synthesis`（提供行为强度按 `Caps` 协商 OS 级 vs CDP 回退）明确把"整体选档、升级记忆、T3 代理轮换编排"留给本 change。

缺的正是把这些接缝编排为**一条完整、可热切换的隐身阶梯 + 确定性自动选档 + 升级记忆**：T0（curl_cffi/tls-client 无浏览器）、T1（Patchright `channel=chrome`）、T3（T2 + 住宅身份/代理轮换池 + 可选 patched 二进制 + CAPTCHA 升级钩子）三档补齐（T2 已实现），全部经 `BrowserNode` 契约作为受控子进程挂载；闸门探针低成本判定 gate 层、按站点策略选最小够用档、被拦即升档并换会话、硬挑战触发 `onEscalation` 升级人工；域→最优档位/身份的升级记忆复用 `SITE_MEMORY` 并定期重探针。没有它：多站抗检测只能靠人工挑档或无脑上最强档（T2/T3 峰值内存/成本远高于 T0，且 Firefox 系在个别 CDN 反被拦——"没有免费的最强"），SC3/SC4 无从验收；`Tier.Compatible` 的降档兼容承诺悬空；`skill-registry` 让渡的档位探测/更新策略无兑现方。

同时多条架构不变量必须由本组件**机器强制**而非靠约定：**I-1（本 change 核心）**——四档全部经统一 `BrowserNode` 契约作为受控子进程挂载，档位可热切换、上层不依赖任何具体驱动库（curl_cffi/Patchright/裸 CDP 的语言栈完全藏在契约之后，可随生态演进平替）；**I-6**——选档/探针/升档/升级人工全程是**确定性本地判定、零 LLM/Cognition 调用**（无 Agent 时照常选档、照常 0 Token 回放/批量）；**I-4**——选档不使回放/批量路径的 `token_cost` 偏离 0；**I-5**——代理/身份凭据只进 Vault、只经 `%vault:...%` 占位引用，记忆的 `best_identity` 只存身份标签不含明文；**I-3**——T3 代理轮换时出口地理与画像地理一致（复用既有 `GeoMismatch` 拒启，绝不制造矛盾）。此外蓝图风险 R1（军备竞赛：检测方持续进化、快照非永久）要求"升级记忆 + 定期重探针"在能力定义期即成为可验证约束。

## What Changes

- **新增隐身阶梯完备（`stealth-ladder`）**：定义 T0/T1/T2/T3 四档各自的 `BrowserNode` 契约驱动规格——T0（curl_cffi/tls-client：Chrome 形状 TLS+H2、无浏览器进程、`Capabilities` 声明无 JS 执行）、T1（Patchright `channel=chrome` 驱动真实 Chrome、过①JS +部分②、声明 JS 与复杂交互）、T3（T2 + 住宅身份/代理轮换池 + 可选 patched 二进制 + CAPTCHA 升级钩子），T2 已由 `driver-cdp` 实现，本 change 补齐 T0/T1/T3 的档位契约规格；全部经 gRPC over UDS 作为受控子进程挂载、满足契约测试（守 I-1 热切换/可替换）；定义**档位与指纹/行为强度、地理/代理的组合规则**（档位决定用哪套 `FingerprintSpec` 强度与行为注入路径）与**档位降档兼容规则**（细化 `Tier.Compatible`，接口内实现细化，供 session-pool 暖复用消费）；诚实标注各档已知边界、不盲目对抗硬挑战（SC4）。
- **新增自动选档（`tier-selection`）**：**闸门探针（gate probe）**——首次访问无记忆时用低成本确定性探测判定目标 gate 在①/②/③哪一层（0 Token）；**选最小够用档**——按站点策略 + 探针结果选最小够用档，不无脑上最强档；**被拦升档状态机**——运行中被拦/软挑战即升一档并触发换会话（经 session-pool `Release`+`Acquire`）、写记忆，升档严格单调、至阶梯顶仍被拦则升级人工；**硬挑战 `onEscalation` 升级人工**——命中图形/音频验证码、风控人机等硬挑战 MUST NOT 盲目对抗，产出结构化升级事件交人（落到 M4 `orchestration-governance` 的 NeedsHuman，蓝图 03 §8 已知边界、N3 责任使用）；全程确定性、零 Token（I-6）。
- **新增升级记忆（`site-memory`）**：域→最优档位/最优身份的升级记忆，**复用 `skill-registry` 既有 `SITE_MEMORY{domain, best_tier, best_identity}` 实体与存取接口**（兑现其"档位探测与更新策略由本 change 实现"的显式让渡）；成功记忆最优档位与成功身份、被拦升档成功后上调 `best_tier`，后续命中记忆直接用档跳过探针；**定期重探针**（快照非永久，对齐 R1 军备竞赛：记忆过期重新验证，发现更低档够用可下调）；记忆不含机密明文（`best_identity` 只存身份标签，I-5），与 `orchestration-governance` 的 `SITE_MEMORY` 数据面协调。
- **明确不做（Non-Goals，边界见 design）**：指纹派生本体（`(profile, seed)` → `FingerprintSpec` 关系型 DAG 属 M3 `fingerprint-coherence`，本 change 只按档位消费其派生强度并经其 `FingerprintSpec` 携带）；行为合成本体（Bezier/Fitts/lognormal/OS 级注入属 M3 `behavior-synthesis`，本 change 只按档位选择注入强度/路径）；Policy Engine 本体与审批流治理（属 M4 `orchestration-governance`，本 change 的 `onEscalation` 落到其 NeedsHuman、记忆落库与其数据面协调）；驱动侧各语言具体实现细节（T0=curl_cffi / T1=Patchright 的语言栈实现属驱动子进程实施期，本 change 定义**档位契约规格 + 选档/探针/记忆控制面**并用 fake 驱动验证契约携带语义）；会话池调度/护栏/暖复用本体（复用 `session-pool`，本 change 只消费其 `Acquire`/`Release`/`EgressAllocator` 接口）；服务化多节点（M6）。
- 无破坏性变更（全新能力 + 兑现既有接口预留：T0/T1/T3 是既有 `BrowserNode` 契约的新驱动实现规格、`Tier.Compatible` 是接口内实现细化、`SITE_MEMORY` 是既有实体的兑现——不改任何 proto、不改 `BrowserNode` 14 方法、不新增持久化表）。

## Capabilities

### New Capabilities

- `stealth-ladder`: 隐身阶梯完备——T0/T1/T2/T3 四档各自的 `BrowserNode` 契约驱动规格（T0 curl_cffi/tls-client 无浏览器、T1 Patchright `channel=chrome`、T2 已实现的裸 CDP、T3 T2+住宅代理轮换+可选 patched+CAPTCHA 升级钩子），全部经 gRPC over UDS 受控子进程挂载、满足契约测试（守 I-1 热切换/可替换）；`Capabilities()` 各档能力声明（T0 无 JS 执行等，供选档/降档判定）；档位与指纹/行为强度、地理/代理的组合规则（档位决定 `FingerprintSpec` 强度与行为注入路径）；档位降档兼容规则（细化 `Tier.Compatible`，接口内，供暖复用）；诚实的各档已知边界与不盲目对抗硬挑战（SC4）；代理凭据只经 `%vault:...%`（I-5）、T3 出口地理与画像一致（I-3，复用 `GeoMismatch`）。机器强制 I-1 的档位热切换/可替换半边。落地 SC3 阶梯完备半边。
- `tier-selection`: 自动选档——闸门探针（首次低成本确定性判定 gate 在①/②/③哪层，0 Token）；按站点策略 + 探针选最小够用档（不无脑上最强档）；被拦升档状态机（升一档 + 换会话 + 写记忆，严格单调、至顶升级人工）；硬挑战 `onEscalation` 升级人工（不盲目对抗，结构化升级事件交 orchestration NeedsHuman）；命中记忆直接用档跳过探针；档位决定指纹/行为强度与 T3 代理（整体选档消费 `fingerprint-coherence`/`behavior-synthesis`/`session-pool`）；全程确定性、零 LLM/零 Token、无 Agent 照常（I-6/I-4）。落地 SC3 选档半边与 SC4 升级半边。
- `site-memory`: 升级记忆——域→最优档位/最优身份记忆，复用 `skill-registry` 既有 `SITE_MEMORY{domain, best_tier, best_identity}` 实体与存取接口（兑现其显式让渡，不改 schema）；升级记忆更新策略（成功记忆最优档位/身份、升档成功上调 `best_tier`）；定期重探针（快照非永久，R1 军备竞赛，发现更低档够用可下调）；记忆命中供 tier-selection 直接用档；记忆不含机密明文（`best_identity` 为身份标签，I-5）；与 `orchestration-governance` 的 `SITE_MEMORY` 数据面协调。落地 SC3 记忆半边。

### Modified Capabilities

（无。经逐一判定，本 change 全部经既有接口消费或兑现既有预留，无 spec 级行为变化，取舍论证见 design D6–D10：
- `session-pool` 不改——"会话请求调度"已接受"可选期望档位"，选档只是填入具体档位；"被拦升档=换会话"是**池之上**的编排（tier-selection 经既有 `Release`+`Acquire` 驱动，池不感知"为何换档"）；T3 代理轮换经既有"可选代理出口编排"requirement 的 `EgressAllocator` 注入点 + `profile` 既有身份轮换承载（"身份声誉风险触发"已在其 requirement 内）；暖复用"兼容档位"已委托 `Tier.Compatible`，降档兼容是接口内细化、不改 spec 文本。
- `driver-cdp` 不改——其"诚实的已知边界与升级人工"requirement 已冻结 `onEscalation` 钩子与"不盲目对抗硬挑战"语义，本 change 是其预期消费方（把 `onEscalation` 路由到升级人工），T0/T1/T3 是**并列的新档位驱动规格**（归 `stealth-ladder`）而非修改 T2 驱动契约。
- `skill-registry` 不改——`SITE_MEMORY` 实体与存取接口已就位并**显式让渡**"档位探测与更新策略由本 change 实现"，site-memory 是兑现方（消费既有存储、定义探测/更新/重探针策略），与 `locator-repository` 兑现 `Locator.strategy`、`self-heal` 定义 `HealRecord.level` 枚举同构。
- `browsernode-contract` 不改——`Tier` 枚举与 `Caps{supported_tiers, js_execution}` 已足以承载四档声明；`FingerprintSpec` 的 `LaunchSessionRequest` 携带由 `fingerprint-coherence` 追加，本 change 只消费不再演进；无新增 RPC、`BrowserNode` 保持 14 方法。
- `stealth-selfcheck`/`browser-lifecycle`/`profile` 不改——本 change 只消费其自检门/身份选取/`GeoMismatch` 既有行为。）

## Architecture Impact

- **依赖（按 capability 名引用）**：
  - `transport-driver-cdp-t2`（M1，已实现并归档）：T2 参考实现——"实现 `BrowserNode` 全部原语"、"作为受控子进程经 gRPC over UDS 挂载"、"诚实的已知边界与升级人工（`onEscalation`）"、in-memory fake 驱动与契约测试骨架；本 change 的 T0/T1/T3 档位契约规格与之并列，复用同套契约测试证明可替换（I-1）。
  - `browsernode-contract`（M0，已归档）：四档均经 `BrowserNode`（`Capabilities`/`LaunchSession`/`SelfCheck` 等 14 方法）表达，`Tier`/`Caps`/`ProxySpec` 消息复用；本 change 不演进契约。
  - `fingerprint-coherence`（M3，同期提案）：本 change 按档位消费其 `(profile, seed)` 指纹派生强度，并经其在 `LaunchSessionRequest` 追加的 `FingerprintSpec` 字段携带；地理校正/`GeoMismatch` 复用其判据。**实施 gate：整体选档的指纹半边依赖其派生落地**；选档/探针/记忆控制面纯逻辑可用 fake 指纹先行。
  - `behavior-synthesis`（M3，同期提案）：本 change 按档位选择其行为注入强度/路径（T2/T3 OS 级、T1 CDP 回退，经 `Caps` 协商）；消费其行为一致性判据供投用前核对。**实施 gate：整体选档的行为半边依赖其落地**；控制面选档纯逻辑可用 fake 先行。
  - `session-pool`（M1，已归档）：tier-selection 经其 `Acquire(ctx, req, tier)` 申请会话、`Release` 归还，被拦升档=`Release` 旧会话 + `Acquire` 新档会话；T3 经其 `EgressAllocator` 注入点分配住宅出口；暖复用消费细化后的 `Tier.Compatible`。接口不变。
  - `profile`（M1，已归档）：T3 身份轮换消费其既有轮换阈值/候选集与地理一致选取；`best_identity` 记忆指向其身份标签。接口不变。
  - `skill-registry`（M0，已归档）：site-memory 复用其 `SITE_MEMORY` 存取接口与 SQLite 库，兑现其显式让渡；不改 SKILL/SKILL_VERSION 表与 `Registry` 接口。
  - `stealth-selfcheck` / `browser-lifecycle`（M1，已归档）：选档结果经 `LaunchSession` 后仍过 Warming 自检门（`SelfCheck` 一致性/地理），本 change 不改自检门行为。
  - `cognition-port`（M0，已实现）：硬挑战 `onEscalation` 复用其 `EscalationEvent` 结构语义与 `HumanEscalationAdapter`/Router human fallback 作为升级人工承载之一；但升级判定本身确定性、不吃 Token、无 Agent 照常（I-6，不经 LLM）。
  - `orchestration-governance`（M4，已提案）：本 change 的 `onEscalation` 落到其 Run `NeedsHuman` 审批点、被拦升档告警落其观测面、`SITE_MEMORY` 与其数据面协调（本 change 现在经 skill-registry 存取，M4 接管数据面治理）。
- **接口边界**：选档在**会话请求入口**（池之上/请求外观层）决策，产出 `tier` 后经 `session-pool.Acquire` 落地——`session-pool`/`profile`/`lifecycle` 三切片操作既有领域类型、零改动；闸门探针经既有传输原语（轻量 T0 请求 + 响应分类）组合，被拦/硬挑战判定为确定性控制面分类器（消费 `Snapshot`/`Assert`/`NetworkSignal` 挑战特征 + 驱动 `onEscalation` 诚实边界）。
- **数据模型**：不新增持久化实体——升级记忆复用 `skill-registry` 既有 `SITE_MEMORY`；探针结果/升档状态为 Run 内/请求内进程结构，请求结束即释放；代理/身份凭据只进 Vault，`FingerprintSpec` 从 `(profile, seed)` 确定性派生无需存储。
- **配置**：不新增 config 顶层段——选档阈值/探针预算/重探针 TTL 以包内保守常量冻结（配置化随 M4 治理统一开段，论证见 design）；T3 代理启用复用 `runtime.proxy` 既有段。
- **代码位置**：`internal/stealth/`（选档编排、闸门探针、升档状态机、`onEscalation` 升级、组合规则；或 `internal/transport` 请求外观层）；`internal/stealth/memory`（升级记忆策略，经 `skill-registry` 存取）；T0/T1/T3 驱动契约与 fake 验证在 `drivers/`（实施期，gate）；`Tier.Compatible` 降档细化落 `internal/transport/core/types.go`（接口内）。
- **测试模式**：纯逻辑单测（探针 gate 分类、最小够用档选择、升档状态机单调/边界、`Tier.Compatible` 降档、记忆更新/重探针判定、组合规则确定性）+ 不变量守护测试（I-1 四档静态经契约调用/契约测试可替换、I-6 选档零 Cognition/零 Token、I-5 记忆/日志无明文否定用例、I-3 T3 地理一致/`GeoMismatch`）+ 契约测试（T0/T1/T3 fake 驱动经 `browsernode-contract` 契约套件、`Capabilities` 声明）+ 集成/e2e（多站选档 + 硬目标升级人工，对齐 SC3/SC4）。

## Impact

- 新增代码：`internal/stealth/`（选档编排、闸门探针、升档状态机、`onEscalation` 升级、组合规则及单测）、升级记忆策略（经 `skill-registry` 存取）；T0/T1/T3 fake 驱动与契约验证（实施期 gate）。
- 修改代码：`internal/transport/core/types.go` 的 `Tier.Compatible` 降档兼容细化（接口内实现，注释已预告）；会话请求入口装配层接入选档（`internal/transport` / daemon 装配）。
- 依赖：控制面选档/探针/记忆为纯 Go 逻辑，不新增控制面第三方依赖；T0（curl_cffi/tls-client）/T1（Patchright）/T3（camoufox/代理编排）的驱动侧语言栈依赖属驱动子进程实施期，经 `Caps` 协商与许可评估（R2/R9，选型在 design 论证）。
- 下游解锁：M3 里程碑验收（SC3 多站选档 + SC4 硬目标边界与升级）；`orchestration-governance`（M4，接管 `SITE_MEMORY` 数据面治理与 `onEscalation`→NeedsHuman 审批回环）；巩固 M1/M2/M3 的整站抗检测闭环。
- 无破坏性变更：全新能力 + 兑现既有接口预留，不改任何 proto、不改 `BrowserNode` 14 方法、不新增持久化表；回滚只需撤选档装配（回落显式档位）、T0/T1/T3 驱动不注入（回落 T2/空池），旧调用方不受影响。
