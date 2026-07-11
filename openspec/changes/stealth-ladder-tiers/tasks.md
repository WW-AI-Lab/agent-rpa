## 1. 包骨架、共享契约与 Tier 降档细化（纯逻辑，包内并发 gate，主 agent 顺序完成）

- [ ] 1.1 建 `internal/stealth/` 包骨架：选档器构造器（依赖全部经接口注入——`BrowserNode` 契约客户端、`session-pool` `Acquire`/`Release`、`site-memory` 读写、探针分类器、`onEscalation` 回调，便于 fake 先行）、结构化错误类型、请求内升档状态类型；上下文输入：design D1、proposal「代码位置」；完成标准：`go build ./internal/stealth/...` 通过，包不 import 任何具体驱动库与 LLM/Cognition SDK（I-1/I-6 编译期隔离）。主 agent 顺序完成（是全部切片的共享契约面），不并发。
- [ ] 1.2 细化 `Tier.Compatible(have)` 降档兼容（`internal/transport/core/types.go`）：未指定=任意兼容；更高/同档会话可服务更低/同档请求（降档兼容）；更低档 MUST NOT 服务更高档；上下文输入：spec `stealth-ladder`「档位降档兼容规则」、design D6、`core/types.go` 既有注释；完成标准：降档兼容/低档拒复用/未指定任意兼容三组单测通过，`session-pool` 既有暖复用测试不回归。主 agent 顺序完成（跨切片共享的接口内细化），不并发。
- [ ] 1.3 钉定跨切片交接契约：档位组合规则接口（`Tier`→指纹/行为/代理强度选择器）、探针分类器接口（响应→gate 层判定）、升级事件形状（复用 `cognition.EscalationEvent` 结构语义）、记忆读写接口（经 `skill-registry` `SITE_MEMORY` 存取）；上下文输入：design「Boundaries and Ownership」、proposal Capabilities；完成标准：三切片可各自依赖这些接口独立编译，接口冻结后需改回主 agent 决策。主 agent 顺序完成，不并发。

## 2. stealth-ladder 档位契约规格与组合规则（纯逻辑 + 驱动 fake，T2 已实现）

- [ ] 2.1 实现各档 `Capabilities` 声明规格与校验：T0（`js_execution=false`、`fetch=true`、无复杂交互）、T1/T2/T3（`js_execution=true` + 复杂交互，T2/T3 `fetch=true`），`supported_tiers` 覆盖各档；上下文输入：spec `stealth-ladder`「各档能力声明」、`browsernode-contract`「Capabilities 能力协商」；完成标准：四档 `Caps` 声明用例单测通过、上层据 `Caps` 裁剪不可行档位断言通过。可由 sub-agent 独立完成。
- [ ] 2.2 实现档位与指纹/行为/地理代理组合规则：`Tier`→（`FingerprintSpec` 强度 / 行为注入路径按 `Caps` 协商 / T3 代理形态）的确定性映射；本 change 只选强度经既有契约携带（本体归 `fingerprint-coherence`/`behavior-synthesis`）；上下文输入：spec `stealth-ladder`「档位与指纹/行为强度、地理/代理的组合规则」、design D11；完成标准：T2 完整指纹+OS 级、T1 JS 指纹+CDP 路径、组合确定性零 Token 三组单测通过（fake 指纹/行为）。可由 sub-agent 独立完成。
- [ ] 2.3 实现诚实边界规格：反调试陷阱标为已知限制、不默认最强档、命中硬挑战经 `onEscalation` 不盲目对抗；上下文输入：spec `stealth-ladder`「诚实的各档已知边界与不盲目对抗」、`driver-cdp`「诚实的已知边界与升级人工」；完成标准：三条诚实边界 scenario 单测通过（消费 `driver-cdp` 既有 `onEscalation` 语义）。可由 sub-agent 独立完成。
- [ ] 2.4 T0 档契约规格与 fake 驱动：定义 T0（curl_cffi/tls-client 形状 TLS+H2、无浏览器进程、无 JS 执行）契约规格 + in-memory fake 驱动，过 `browsernode-contract` 契约测试（按 T0 `Caps` 裁剪）；上下文输入：spec `stealth-ladder`「T0 无浏览器 TLS-HTTP 档」、`transport-driver-cdp-t2` fake 驱动骨架；完成标准：T0 fake 驱动契约测试通过、`Capabilities` 声明无 JS。可由 sub-agent 独立完成（驱动侧真实实现属实施 gate 5.x）。
- [ ] 2.5 T1 档契约规格与 fake 驱动：定义 T1（Patchright `channel=chrome`、过①+部分②、支持 JS 与复杂交互、行为经 CDP 路径注入）契约规格 + fake 驱动，过契约测试；上下文输入：spec `stealth-ladder`「T1 Patchright 均衡档」、`behavior-synthesis` 注入路径协商；完成标准：T1 fake 驱动契约测试通过、`Capabilities` 声明 JS+复杂交互。可由 sub-agent 独立完成。
- [ ] 2.6 T3 档契约规格与 fake 驱动：定义 T3（T2+住宅代理轮换池+可选 patched+CAPTCHA 升级钩子、代理凭据只经 `%vault`、出口地理一致否则 `GeoMismatch`）契约规格 + fake 驱动，过契约测试；上下文输入：spec `stealth-ladder`「T3 极限档」、`session-pool`「可选代理出口编排」、`profile` 轮换、`fingerprint-coherence` 地理校正；完成标准：T3 fake 驱动契约测试通过、代理凭据占位/`GeoMismatch` 拒启单测通过。可由 sub-agent 独立完成。

## 3. tier-selection 探针、选档与升档状态机（纯逻辑，可用 fake 驱动先行）

- [ ] 3.1 实现闸门探针：由既有 `BrowserNode` 原语组合（轻量 T0 请求 + 确定性响应分类判定 gate 在①/②/③层），ctx 时间预算，零 Token；上下文输入：spec `tier-selection`「闸门探针」、design D2；完成标准：fake 驱动下 gate 层分类/零 Token 确定性/时间预算 单测通过。可由 sub-agent 独立完成。
- [ ] 3.2 实现最小够用档选择：站点策略 + 探针结果 → 最小够用档（无 JS→T0、JS gate→T1、协议层→T2、声誉风险→T3），不默认最强档；上下文输入：spec `tier-selection`「按站点策略与探针选最小够用档」；完成标准：四类 gate → 期望档位映射单测通过、不上最强档断言通过。可由 sub-agent 独立完成。依赖 3.1 的 gate 判定类型。
- [ ] 3.3 实现被拦升档状态机：升一档（严格单调、不跳级、被拦不降档）+ 换会话（经 `session-pool.Release`+`Acquire`）+ 写记忆，达顶（T3）仍被拦转升级人工，被拦判定为确定性分类器；上下文输入：spec `tier-selection`「被拦升档状态机」、design D3/D5；完成标准：被拦升一档换会话/严格单调不跳级/达顶转升级人工/升档零 Token 四组单测通过（fake 池 + fake 判定）。可由 sub-agent 独立完成。依赖 1.3 的记忆接口。
- [ ] 3.4 实现硬挑战 `onEscalation` 升级人工：命中硬挑战产出结构化 `EscalationEvent`（含域/档/原因）交 orchestration NeedsHuman、不盲目对抗、不靠升档硬闯、确定性零 Token 无 Agent 照常；上下文输入：spec `tier-selection`「硬挑战 onEscalation 升级人工」、design D4、`cognition.EscalationEvent`/`HumanEscalationAdapter`；完成标准：硬挑战触发升级/无 Agent 照常零 LLM/不靠升档硬闯 三组单测通过。可由 sub-agent 独立完成。
- [ ] 3.5 实现整体选档消费与命中记忆：命中记忆直接用档跳过探针、记忆过期则重探针复核；选定档位驱动指纹/行为/代理强度经既有契约携带、据 `Caps` 不向不支持档位派发动作；上下文输入：spec `tier-selection`「命中记忆直接用档」「整体选档消费指纹/行为/代理」、design D11；完成标准：有记忆直接启动/过期重探针/T0 不派发 JS 动作 单测通过（fake 记忆 + fake 指纹/行为）。依赖 3.1、3.2、第 4 节记忆接口。

## 4. site-memory 记忆策略（经 skill-registry 存取，M0 已实现）

- [ ] 4.1 实现记忆读写：经 `skill-registry` 既有 `SITE_MEMORY{domain, best_tier, best_identity}` 存取接口按域读写，不新建表、不改 schema、不改 `Registry` 接口；上下文输入：spec `site-memory`「域→最优档位/身份记忆」、`skill-registry`「SiteMemory 关联」、design D8；完成标准：写入/按域读取/复用既有实体不改 schema 单测通过（内存 registry）。可由 sub-agent 独立完成。
- [ ] 4.2 实现升级记忆更新策略：成功记忆最小够用 `best_tier`+成功 `best_identity`、升档成功上调 `best_tier`、确定性零 Token、`best_identity` 只记身份标签无明文；上下文输入：spec `site-memory`「升级记忆更新策略」、design D8；完成标准：成功记忆最优/升档上调/更新零 Token/无明文 单测通过。依赖 4.1。
- [ ] 4.3 实现定期重探针判定与下调：记忆新鲜度/TTL 过期判定、重探针发现更低档够用则下调 `best_tier`；上下文输入：spec `site-memory`「定期重探针」、design「Risks」R1；完成标准：记忆过期触发重探针/发现更低档下调 单测通过。可由 sub-agent 独立完成。依赖 4.1。
- [ ] 4.4 实现记忆命中供 tier-selection 与 I-5 边界：记忆供 3.5 命中消费、与 `orchestration-governance` `SITE_MEMORY` 数据面协调、记录无机密明文否定用例；上下文输入：spec `site-memory`「记忆命中供 tier-selection 且不含机密」；完成标准：命中读取/无机密否定用例 单测通过。依赖 4.1，衔接 3.5。

## 5. 跨 change 实施 gate、驱动接线与集成/e2e（受实施 gate 约束）

- [ ] 5.1 【跨 change 实施 gate 清单】逐项确认并记录：(a) `fingerprint-coherence`（M3）落地——`(profile, seed)`→`FingerprintSpec` 派生与 `LaunchSessionRequest.FingerprintSpec` 字段可用（当前提案态）；(b) `behavior-synthesis`（M3）落地——行为注入强度/路径按 `Caps` 协商可用；(c) T0/T1/T3 驱动子进程真实实现落地（curl_cffi/Patchright/camoufox+代理编排，当前仅 fake）；(d) `orchestration-governance`（M4）落地——Run `NeedsHuman` 与 `SITE_MEMORY` 数据面（当前提案态，升级事件先经 `cognition.EscalationEvent`/human fallback 兜底）。gate 满足前，第 1–4 节全部以 fake 驱动/fake 指纹/fake 行为/内存 registry 先行；5.2–5.6 按各自 gate 解锁。主 agent 维护，不并发。
- [ ] 5.2 （gate: 5.1a+b）整体选档真实接线：档位组合规则接真实 `fingerprint-coherence` 派生（经 `FingerprintSpec` 携带）与 `behavior-synthesis` 注入强度，替换 fake；完成标准：T2/T3 会话携带真实 `FingerprintSpec`、行为按 `Caps` 协商注入路径的集成测试通过。主 agent 顺序完成（涉及启动适配边界）。
- [ ] 5.3 （gate: 5.1c）T0/T1/T3 真实驱动接线：以真实驱动替换 fake，过 `browsernode-contract` 契约测试证明四档可替换（I-1）；完成标准：T0/T1/T3 真实驱动契约测试通过、`Capabilities` 声明与实际能力一致。可按驱动分 sub-agent 并发（各驱动独立）。
- [ ] 5.4 （gate: 5.1d）升级人工落 orchestration NeedsHuman：`onEscalation` 结构化事件接 `orchestration-governance` Run `NeedsHuman` 审批点、被拦升档告警接其观测面；gate 前经 `cognition.EscalationEvent`/human fallback 兜底；完成标准：硬挑战 → NeedsHuman 审批回环集成测试通过。主 agent 顺序完成。
- [ ] 5.5 （gate: 5.1d）记忆数据面协调：`SITE_MEMORY` 读写与 `orchestration-governance` 数据面单源协调（本 change 经 `skill-registry` 存取，M4 接管治理）；完成标准：记忆读写与数据面一致性集成测试通过。主 agent 顺序完成。
- [ ] 5.6 选档接入会话请求入口装配：在 daemon/`internal/transport` 请求入口装配选档器（不接入即回落"调用方显式传 `tier`"）；完成标准：接入后请求经选档 → `Acquire`、未接入回落显式档位的集成测试通过。主 agent 顺序完成（涉及装配层）。

## 6. Parallelization Plan

- [ ] 6.1 主 agent 顺序完成第 1 节（1.1 包骨架 + 1.2 `Tier.Compatible` 细化 + 1.3 跨切片交接契约）作为包内并发 gate——它们是三切片与驱动 fake 的共享契约面；不并发。
- [ ] 6.2 gate 通过后并发派发四个独立切片：sub-agent A = 第 2 节（stealth-ladder 档位规格/组合/边界 + T0/T1/T3 fake 驱动，内部 2.1→2.2/2.3、2.4/2.5/2.6 可再并发）、sub-agent B = 第 3 节（tier-selection 探针/选档/升档/升级，内部 3.1→3.2→3.3/3.4，3.5 收尾）、sub-agent C = 第 4 节（site-memory 记忆策略，内部 4.1→4.2/4.3→4.4）、sub-agent D = 第 7 节验证用例矩阵起草（漂移/被拦/硬挑战用例 × 期望档位/升档/升级）；共享上下文文件：`proposal.md`、`design.md`、`specs/{stealth-ladder,tier-selection,site-memory}/spec.md`、`internal/transport/core/types.go`+`port.go`、`internal/transport/pool/pool.go`、`openspec/specs/{driver-cdp,session-pool,skill-registry,browsernode-contract,stealth-selfcheck}/spec.md`、兄弟 change `fingerprint-coherence`/`behavior-synthesis`/`orchestration-governance` 的 specs；允许编辑范围：A 限 `internal/stealth/ladder*` + `drivers/` fake、B 限 `internal/stealth/select*`/`probe*`/`escalate*`、C 限 `internal/stealth/memory*`、D 限测试矩阵草稿，均禁止改 1.1–1.3 冻结的共享契约（需改先回主 agent）；预期产出：实现 + 对应 scenario 单测（fake/内存依赖）；主 agent 汇总方式：合并后统一 `go build ./... && go test ./internal/stealth/... ./internal/transport/...` 解决冲突。
- [ ] 6.3 跨 change 实施 gate（如实标注，与 5.1 对应）：第 1–4 节纯逻辑切片**无 M3 兄弟/驱动实现依赖，可立即动工**（选档/探针/升档/记忆/档位规格全部基于 M0/M1 已实现契约 + fake）；第 5 节按 gate 解锁——5.2 依赖 `fingerprint-coherence`+`behavior-synthesis`、5.3 依赖 T0/T1/T3 驱动、5.4/5.5 依赖 `orchestration-governance`、5.6 由主 agent 顺序完成（涉及装配）；gate 满足顺序不确定时按 5.3（各驱动）先到先接、5.2/5.4/5.5/5.6 由主 agent 顺序完成（涉及适配边界/装配/e2e，不并发）。
- [ ] 6.4 e2e 用例矩阵（多站选档 × gate 层、被拦升档路径、硬挑战升级、记忆命中/重探针）可由 sub-agent 先行起草，主 agent 审核后纳入各切片与第 7 节；不阻塞纯逻辑切片。

## 7. Architecture Verification

- [ ] 7.1 不变量 I-1 静态校验：lint/static check 断言 `internal/stealth/**` 不 import 任何具体驱动库（curl_cffi/Patchright/裸 CDP 客户端）、只经 `BrowserNode` 契约与 `session-pool` 接口调用；对应 spec `stealth-ladder`「隐身阶梯 T0–T3 完备且经统一契约热切换」。可由 sub-agent 并发实现。
- [ ] 7.2 不变量 I-1 契约测试（四档可替换/热切换）：以 `browsernode-contract` 契约测试套件对 T0/T1/T2/T3 各驱动（含 fake）运行、无需为某档放宽契约结构即通过（按 `Caps` 裁剪）；换档只经契约启动另一档、`session-pool`/`browser-lifecycle` 代码零改动的集成断言；对应 spec `stealth-ladder`「四档满足同套契约测试可替换」「换档不改生命周期/池代码」。
- [ ] 7.3 不变量 I-6/I-4 守护测试（选档零 Token / 无 Agent 照常）：`cognition.adapters` 为空且无 LLM 密钥环境——探针/选档/升档/升级人工全部完整执行、LLM/Cognition 调用次数为 0、回放/批量路径 `token_cost==0`；对应 spec `tier-selection`「选档全程零 Token 且无 Agent 照常」「闸门探针零 Token 确定性」。可由 sub-agent 并发实现。
- [ ] 7.4 被拦升档状态机验证：严格单调不跳级、被拦不降档、达顶（T3）转升级人工、升档=换会话（经 `session-pool.Release`+`Acquire`、护栏计数不泄漏）；对应 spec `tier-selection`「被拦升档状态机」、design D3。
- [ ] 7.5 onEscalation 升级人工路径验证：硬挑战产出结构化 `EscalationEvent` 交 orchestration NeedsHuman、不盲目对抗、不靠升档硬闯、无 Agent 照常零 LLM；反调试陷阱标已知限制不谎称绕过；对应 spec `tier-selection`「硬挑战 onEscalation 升级人工」、`stealth-ladder`「诚实的各档已知边界」、design D4。
- [ ] 7.6 SiteMemory 记忆命中与定期重探针验证：命中记忆直接用档跳过探针、成功/升档更新 `best_tier`、记忆过期触发重探针、发现更低档下调；复用既有 `SITE_MEMORY` 不改 schema 的契约断言；对应 spec `site-memory` 全部 requirement、design D8、Risks R1。
- [ ] 7.7 不变量 I-5 守护测试（机密不外泄）：T3 代理凭据只经 `%vault:...%`、记忆 `best_identity` 只身份标签、探针/升档/升级事件/记忆序列化无明文（否定用例）；对应 spec `stealth-ladder`「T3 极限档」、`site-memory`「记忆不含机密」。可由 sub-agent 并发实现。
- [ ] 7.8 不变量 I-3 守护测试（T3 地理一致）：T3 出口地理与画像一致派生、不可调和经既有 `GeoMismatch` 拒启（复用不新增拒启原因）；对应 spec `stealth-ladder`「T3 出口地理与画像地理冲突则 GeoMismatch 拒启」。
- [ ] 7.9 `Tier.Compatible` 降档兼容验证：高档服务低档请求可复用、低档不服务高档、未指定任意兼容；`session-pool` 暖复用消费细化后语义不回归（既有池测试全绿）；对应 spec `stealth-ladder`「档位降档兼容规则」、design D6。
- [ ] 7.10 e2e（对齐 SC3/SC4，gate 同 5.2/5.3/5.4）：多站——静态站选 T0、JS gate 站选 T1、协议层站选 T2、被拦升档到过；硬目标——命中硬挑战升级人工止损；随后同域直接命中记忆档位、定期重探针复核；对应 spec `tier-selection`/`site-memory`/`stealth-ladder` 的 SC3/SC4 相关 scenario（`go test -tags=integration`）。
- [ ] 7.11 回滚验证：撤选档装配后回落"调用方显式传 `tier`"、T0/T1/T3 驱动不注入回落 T2/空池、`Tier.Compatible` 退回精确匹配、记忆策略停用后 `SITE_MEMORY` 保留可查；`go build ./...`/既有测试全绿、无 proto/持久化/配置副作用；对应 design Migration Plan。
