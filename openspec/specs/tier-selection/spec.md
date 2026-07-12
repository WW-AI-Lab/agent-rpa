# tier-selection Specification

## Purpose
TBD - created by archiving change stealth-ladder-tiers. Update Purpose after archive.
## Requirements
### Requirement: 闸门探针（gate probe，首次低成本判定 gate 层）

首次访问一个无升级记忆的域时，`tier-selection` SHALL 运行**闸门探针**，用低成本探测判定目标 gate 在①JS 指纹 / ②TLS 网络 / ③自动化协议哪一层（蓝图 03 §1/§3，基准第一条建议"先判断目标 gate 在哪一层"）。探针 MUST 由既有传输原语组合而成（如一次轻量 T0 请求 + 对响应的确定性分类：是否返回挑战页、是否要求执行 JS、是否命中协议层拦截），MUST 为**确定性本地判定**、MUST NOT 调用任何 LLM/Cognition（0 Token，守 I-6/I-4）。探针 MUST NOT 无脑先上最强档去"试探"。

#### Scenario: 首次访问无记忆则探针判定 gate 层

- **WHEN** 会话请求的目标域在升级记忆中无 `best_tier`
- **THEN** `tier-selection` 先运行闸门探针，据响应确定性判定 gate 所在层（①/②/③），再据此选档

#### Scenario: 探针零 Token 确定性

- **WHEN** 对同一目标连续两次运行闸门探针（页面未变）
- **THEN** 两次判定一致，全程无任何 LLM/Cognition 调用、`token_cost` 不因探针偏离 0

### Requirement: 按站点策略与探针选最小够用档

`tier-selection` SHALL 依据站点策略 + 探针结果选择**最小够用档**（蓝图 03 §2"按目标站点选择最小够用档"）：目标无需执行 JS（静态/已知 XHR）选 T0；仅①JS 指纹 gate 选 T1；命中③自动化协议层 gate 选 T2；单 IP 长跑高频有声誉风险选 T3。选档 MUST NOT 默认最强档（T2/T3 成本更高且个别站点反被拦，"没有免费的最强"）。选档结果 SHALL 经 `session-pool.Acquire(ctx, req, tier)` 落地为一次会话请求。

#### Scenario: 无 JS 需求选 T0

- **WHEN** 探针判定目标页面无需执行 JS（静态/已知接口）
- **THEN** 选 T0 档（无浏览器，成本极低），不上更高档

#### Scenario: JS 指纹 gate 选 T1

- **WHEN** 探针判定目标仅在①JS 指纹层设 gate
- **THEN** 选 T1（Patchright `channel=chrome`），不无脑上 T2/T3

#### Scenario: 协议层 gate 选 T2

- **WHEN** 探针判定目标在③自动化协议层设 gate（Cloudflare/DataDome 类）
- **THEN** 选 T2（裸 CDP），以过第③层

### Requirement: 被拦升档状态机（升一档 + 换会话 + 写记忆）

运行中会话被拦或命中软挑战时，`tier-selection` SHALL 执行升档状态机（蓝图 03 §3"被拦即升档并记忆"）：升**一**档（T0→T1→T2→T3，严格单调、MUST NOT 跳级、MUST NOT 在被拦时降档），并触发**换会话**——经 `session-pool.Release` 归还旧会话、`Acquire` 新档会话（池不感知"为何换档"，仅收到更高档请求），同时经 `site-memory` 写入该域升档后的 `best_tier`。已达阶梯顶（T3）仍被拦 MUST NOT 继续升档，SHALL 转入升级人工。被拦判定 MUST 为确定性分类（消费 `Snapshot`/`Assert`/`NetworkSignal` 挑战特征），升档全程零 Token（守 I-6/I-4）。

#### Scenario: 被拦升一档并换会话

- **WHEN** T1 会话运行中被判定为被拦（软挑战/拦截页）
- **THEN** 状态机升到 T2，经 `session-pool` 归还旧会话并申请 T2 新会话继续，且写记忆 `best_tier=T2`

#### Scenario: 升档严格单调不跳级

- **WHEN** T1 被拦触发升档
- **THEN** 升到 T2（下一档），不直接跳到 T3；仅当 T2 再被拦才继续升 T3

#### Scenario: 达最高档仍被拦转升级人工

- **WHEN** T3 会话仍被拦且无更高档可升
- **THEN** 状态机不再升档，转入 `onEscalation` 升级人工路径

#### Scenario: 升档零 Token

- **WHEN** 一次被拦升档完成
- **THEN** 升档判定与换会话全程无 LLM/Cognition 调用，回放/批量路径 `token_cost` 仍为 0

### Requirement: 硬挑战 onEscalation 升级人工（SC4 已知边界）

命中硬挑战（图形/音频验证码、风控人机）时，`tier-selection` MUST NOT 盲目自动对抗、MUST NOT 靠升档硬闯（蓝图 03 §8 已知边界、N3 责任使用，对应 SC4）：SHALL 经 `onEscalation` 产出结构化升级事件（复用 `cognition.EscalationEvent` 结构语义，含目标域/当前档/失败原因），交人工处理——落到 `orchestration-governance` 的 Run `NeedsHuman` 审批点。升级人工判定与事件产出 MUST 为确定性、MUST NOT 消耗 Token、MUST NOT 以任何 Agent 驱动在场为前提（无 Agent 时照常升级人工，守 I-6）。反调试陷阱类同样标为已知限制交人工，不谎称绕过。

#### Scenario: 硬挑战触发 onEscalation 升级人工

- **WHEN** 会话命中图形验证码或风控人机挑战
- **THEN** 产出结构化升级事件（含域/档/原因）、停止自动对抗，交 `orchestration-governance` 的 `NeedsHuman`

#### Scenario: onEscalation 不吃 Token 且无需 Agent

- **WHEN** `cognition.adapters` 为空且无任何 LLM 密钥时命中硬挑战
- **THEN** 升级人工路径照常产出升级事件、进程不崩溃、LLM/Cognition 调用次数为 0

#### Scenario: 硬挑战不靠升档硬闯

- **WHEN** 判定当前失败是硬挑战（而非可升档解决的软拦截）
- **THEN** 直接走 `onEscalation` 升级人工，MUST NOT 继续升档去硬闯

### Requirement: 命中记忆直接用档，跳过探针

当目标域在升级记忆中已有 `best_tier` 时，`tier-selection` SHALL 直接以该记忆档位启动会话、跳过闸门探针（蓝图 03 §3"后续直接命中"）。记忆读取经 `site-memory` 完成。当 `site-memory` 判定记忆过期（触发重探针）时，`tier-selection` SHALL 重新运行闸门探针复核而非盲信过期记忆。

#### Scenario: 有记忆档位直接启动

- **WHEN** 目标域升级记忆含 `best_tier=T2` 且未过期
- **THEN** 直接以 T2 启动会话，不运行闸门探针（后续直接命中）

#### Scenario: 记忆过期则重探针复核

- **WHEN** `site-memory` 判定该域记忆已过期
- **THEN** `tier-selection` 重新运行闸门探针复核后再选档，不盲信过期档位

### Requirement: 整体选档消费指纹/行为/代理（档位决定强度）

`tier-selection` 选定档位后 SHALL 驱动整体选档：档位确定性地决定该会话所用的指纹强度（经 `fingerprint-coherence` 派生并经 `LaunchSessionRequest.FingerprintSpec` 携带）、行为注入强度/路径（经 `behavior-synthesis`，按 `Caps` 协商）、以及 T3 的代理形态（经 `session-pool` 代理编排）。本能力 MUST NOT 自行实现指纹/行为本体，只按档位**选择强度并经既有契约携带**（组合规则本体归 `stealth-ladder`）。据 `Capabilities` MUST NOT 向不支持的档位派发其无法执行的动作（如向 T0 派发需 JS 动作）。

#### Scenario: 选定 T3 时启用代理轮换 + 完整指纹 + OS 级行为

- **WHEN** 选定 T3 档启动会话
- **THEN** 会话组合完整 `FingerprintSpec`、OS 级行为注入与住宅代理轮换，均按档位确定性选取并经既有契约携带

#### Scenario: 选定 T0 时不派发需 JS 的动作

- **WHEN** 选定 T0 档且后续步骤需要执行 JS
- **THEN** 据 T0 `Capabilities`（无 JS 执行）不向其派发该动作，改由升档或改走可行路径

### Requirement: 选档全程零 Token 且无 Agent 照常（I-6/I-4）

`tier-selection` 的探针、选档、升档、升级人工判定 MUST 全部为**确定性本地计算**，全程零 LLM 调用、零 Cognition Port 调用（守 I-4/I-6）：本能力 MUST NOT 以任何 Agent 驱动在场为前提，`cognition.adapters` 为空时选档/探针/升档/升级人工照常工作；选档 MUST NOT 使回放/批量路径的 `token_cost` 偏离 0。

#### Scenario: 无 Agent 时选档照常

- **WHEN** `cognition.adapters` 为空且无任何 LLM 密钥的批量回放触发选档与被拦升档
- **THEN** 探针、选档、升档、升级人工全部完整执行，不产生任何外部依赖错误

#### Scenario: 选档不产生 token

- **WHEN** 一次含探针 + 选档 + 一次升档的回放完成
- **THEN** 全程 LLM/Cognition 调用次数为 0，回放路径 `token_cost == 0`

