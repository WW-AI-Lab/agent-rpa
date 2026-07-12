# stealth-ladder Specification

## Purpose
TBD - created by archiving change stealth-ladder-tiers. Update Purpose after archive.
## Requirements
### Requirement: 隐身阶梯 T0–T3 完备且经统一契约热切换（I-1）

隐身阶梯 SHALL 由 T0/T1/T2/T3 四档组成，每一档 MUST 作为一个实现 `browsernode-contract` 的 `BrowserNode` 驱动、以受控子进程经 gRPC over UDS 挂载到控制面（蓝图 03 §2 / 04 §4）。上层（会话请求入口/池调度器/回放解释器）MUST 只依赖 `BrowserNode` 契约，MUST NOT 依赖任何具体驱动库（curl_cffi、Patchright、裸 CDP 等）的私有能力；档位 MUST 可热切换——切换档位只是经契约启动另一档会话，会话生命周期/池调度代码 MUST 零改动（守 I-1）。T2 已由 `driver-cdp` 实现，本能力 SHALL 补齐 T0/T1/T3 的档位契约规格，四档 MUST 同套 `browsernode-contract` 契约测试可替换（各档按其 `Capabilities` 声明裁剪不适用断言）。

#### Scenario: 四档均经 BrowserNode 契约挂载

- **WHEN** 控制面分别以 T0/T1/T2/T3 档启动会话
- **THEN** 每一档都是经 gRPC over UDS 挂载的受控子进程、经 `BrowserNode` 契约方法交互，控制面调用点不出现任何具体驱动库引用

#### Scenario: 换档不改生命周期/池代码

- **WHEN** 同一请求从 T1 档切换到 T2 档
- **THEN** 仅经契约启动另一档会话，`session-pool`/`browser-lifecycle` 代码无需改动即完成切换（守 I-1 热切换）

#### Scenario: 四档满足同套契约测试可替换

- **WHEN** 以 `browsernode-contract` 契约测试套件针对任一档的驱动（含 fake）运行
- **THEN** 该套件无需为该档放宽契约结构即通过（按其 `Capabilities` 声明裁剪不适用断言），证明档位可替换

### Requirement: 各档能力声明（Capabilities）

每一档的驱动 SHALL 经 `Capabilities()` 返回其 `Caps`（至少含 `supported_tiers`、`js_execution`、`fetch` 与多模态通道），供上层据此选档与降档判定（蓝图 04 §4）。T0 MUST 声明不支持 JS 执行/复杂交互；T1/T2/T3 MUST 声明支持 JS 执行与复杂交互；`supported_tiers` MUST 覆盖该驱动实际可承载的档位。上层 MUST 依据 `Caps` 避免向不支持的档位派发其无法执行的动作（如向 T0 派发需 JS 的交互）。

#### Scenario: T0 声明不支持 JS 执行

- **WHEN** 上层对 T0 驱动调用 `Capabilities`
- **THEN** 返回的 `Caps.js_execution` 为 false（不支持 JS 执行/复杂交互），上层据此不向其派发需要 JS 的动作

#### Scenario: T2/T3 声明支持第③层能力

- **WHEN** 上层对 T2 或 T3 驱动调用 `Capabilities`
- **THEN** 返回的 `Caps` 表明支持 JS 执行、复杂交互与 `Fetch` 走浏览器自身，`supported_tiers` 含对应档位

### Requirement: T0 无浏览器 TLS-HTTP 档

T0 SHALL 以 curl_cffi / bogdanfinn tls-client 类实现提供 Chrome 形状的 TLS+H2（`impersonate=chrome`），MUST NOT 启动任何浏览器进程（蓝图 03 §2 表 T0）。T0 用于页面无需执行 JS 的场景（静态页/已知 XHR），MUST 经 `Capabilities` 声明不支持 JS 执行；其网络形状 MUST 与真实 Chrome 的 ②TLS/H2 一致以过第②层。T0 MUST 实现其 `Capabilities` 所声明能力范围内的 `BrowserNode` 契约方法。

#### Scenario: T0 提供 Chrome 形状 TLS 且无浏览器进程

- **WHEN** 以 T0 档发起一次对已知 XHR 端点的请求
- **THEN** 请求以 Chrome 形状的 TLS+H2 发出（`impersonate=chrome`），全程不存在任何浏览器进程

#### Scenario: T0 用于无需 JS 的页面

- **WHEN** 选档判定目标页面无需执行 JS（静态/已知接口）
- **THEN** 以 T0 档承载，成本极低（无浏览器进程），并经 `Capabilities` 使上层不向其派发需 JS 的交互

### Requirement: T1 Patchright 均衡档

T1 SHALL 以 Patchright（`channel=chrome`）驱动真实 Chrome（真实 Chrome 版本 + TLS），过第①层 JS 指纹 gate 与部分第②层（蓝图 03 §2 表 T1）。T1 MUST 经 `Capabilities` 声明支持 JS 执行与复杂交互；其拟人输入 SHALL 经 `behavior-synthesis` 提供的行为合成，注入路径按 `Caps` 协商（T1 经 CDP/patchright 路径注入，无 OS 级注入能力时诚实降级、不谎称已过第③层）。T1 MUST 实现 `BrowserNode` 全部原语并满足契约测试。

#### Scenario: T1 经 channel=chrome 驱动真实 Chrome

- **WHEN** 以 T1 档启动会话
- **THEN** 启动的是 `channel=chrome` 的真实 Chrome（非 Chromium），`navigator.userAgent` 为真实 Chrome 版本

#### Scenario: T1 声明支持 JS 与复杂交互

- **WHEN** 上层对 T1 驱动调用 `Capabilities`
- **THEN** 返回 `Caps.js_execution` 为 true 且支持复杂交互，供选档在仅 JS 指纹 gate 的站点选用 T1

### Requirement: T3 极限档（住宅身份/代理轮换 + 可选 patched + CAPTCHA 升级钩子）

T3 SHALL 在 T2 能力基础上叠加：住宅身份/代理**轮换池**（住宅优先，用于防止单 IP 长跑高频累积声誉，蓝图 03 §7 / 04 §3）、必要时的 patched 二进制（如 camoufox 的 Firefox TLS 白名单效应，按站点选用）、CAPTCHA 升级钩子。T3 的代理出口 SHALL 经 `session-pool` 既有"可选代理出口编排"分配、身份轮换 SHALL 经 `profile` 既有轮换承载；代理/身份凭据 MUST 只经 `%vault:...%` 占位引用、绝不入 URL 或日志明文（守 I-5）。T3 出口地理 MUST 与画像地理一致，不可调和时 MUST 经既有 `GeoMismatch` 交 Warming 自检门拒启（守 I-3，MUST NOT 制造矛盾）。

#### Scenario: T3 启用住宅代理轮换池

- **WHEN** 某域因单身份长跑高频触发声誉风险、选档判定需 T3
- **THEN** 经 `session-pool` 从代理出口池分配住宅出口、经 `profile` 轮换身份，用于分散声誉累积

#### Scenario: T3 代理凭据只经 %vault 占位（I-5）

- **WHEN** 检视 T3 会话的代理声明与任一日志/留痕
- **THEN** 代理凭据只以 `%vault:...%` 占位出现，request/response、日志、落盘状态中均无明文凭据

#### Scenario: T3 出口地理与画像地理冲突则 GeoMismatch 拒启

- **WHEN** T3 分配的出口地理与画像地理不可调和
- **THEN** 经既有 `GeoMismatch` 交 Warming 自检门拒启，交池换身份/换出口重试，不产出带地理矛盾的会话（I-3）

### Requirement: 档位与指纹/行为强度、地理/代理的组合规则

选定档位 SHALL 确定性地决定该会话所用的指纹强度、行为注入强度与代理形态（蓝图 03 §2/§4/§5，守 I-6）：T0 无浏览器故无指纹面/行为注入；T1 组合 JS 指纹面 + CDP 路径行为注入；T2 组合完整跨面自洽指纹（经 `fingerprint-coherence` 的 `FingerprintSpec`）+ OS 级行为注入（经 `behavior-synthesis`）；T3 在 T2 组合上叠加代理轮换。组合规则 MUST 为确定性映射、MUST NOT 调用任何 LLM/Cognition（零 Token）。档位与指纹/行为的具体本体分别归 `fingerprint-coherence` / `behavior-synthesis`，本能力只按档位**选择强度/路径**并经既有 `LaunchSession`（含 `FingerprintSpec`）与 `BehaviorParams` 携带。

#### Scenario: T2 组合完整指纹 + OS 级行为注入

- **WHEN** 以 T2 档启动会话
- **THEN** 会话携带 `fingerprint-coherence` 派生的完整 `FingerprintSpec`，拟人输入按 `Caps` 经 OS 级注入路径（`behavior-synthesis`），组合由确定性规则给出

#### Scenario: T1 组合 JS 指纹 + CDP 路径行为

- **WHEN** 以 T1 档启动会话
- **THEN** 会话组合 JS 指纹面与 CDP 路径行为注入（无 OS 级注入能力时诚实降级），不越出 T1 的能力面

#### Scenario: 组合规则确定性零 Token

- **WHEN** 对同一 `(档位, 身份)` 两次求解组合规则
- **THEN** 两次得到一致的指纹/行为/代理组合，全程无任何 LLM/Cognition 调用

### Requirement: 档位降档兼容规则（Tier.Compatible 细化）

隐身阶梯 SHALL 定义档位的降档兼容规则并细化 `Tier.Compatible(have)`（`internal/transport/core/types.go` 已注释预留，属接口内实现细化）：期望档位未指定（`Unspecified`）时视为任意兼容；一个已存在的**更高或同档**会话 MAY 被复用于**更低或同档**的期望请求（降档兼容，高档能力覆盖低档需求）；一个**更低档**会话 MUST NOT 被复用于**更高档**的期望请求（低档能力不足以承载高档 gate）。该规则供 `session-pool` 暖复用消费，`session-pool` 的"同身份且兼容档位"requirement 语义不变（"兼容"始终委托本规则）。

#### Scenario: 高档会话可复用于低档请求

- **WHEN** 期望档位为 T1，池中存在同身份的 T2 `Parked` 会话
- **THEN** `Tier.Compatible` 判定兼容，该 T2 会话可被暖复用于 T1 请求（高档覆盖低档）

#### Scenario: 低档会话不可复用于高档请求

- **WHEN** 期望档位为 T2，池中存在同身份的 T1 `Parked` 会话
- **THEN** `Tier.Compatible` 判定不兼容，不复用该 T1 会话，走冷启动或另寻兼容会话

#### Scenario: 期望档位未指定视为任意兼容

- **WHEN** 期望档位为 `Unspecified`，池中存在同身份任一档 `Parked` 会话
- **THEN** `Tier.Compatible` 判定兼容，可暖复用（保持既有"任意兼容"语义）

### Requirement: 诚实的各档已知边界与不盲目对抗

隐身阶梯 MUST 对已知无法可靠绕过的检测诚实标注、MUST NOT 承诺"万能绕过"（蓝图 03 §8 已知边界，对应 SC4，责任使用）：反调试陷阱（incolumitas / are_you_a_bot 类）MUST 标记为已知限制（必要时 T0 旁路或人工）而非声称通过；Firefox 系（camoufox）在个别 CDN 的 TLS 怪癖意味着 MUST NOT 默认最强档、SHALL 按站点选档；命中图形/音频验证码、风控人机等硬挑战时，各档 MUST NOT 盲目自动对抗，SHALL 复用 `driver-cdp` 既有 `onEscalation` 语义交由 `tier-selection` 升级人工。

#### Scenario: 反调试陷阱标记为已知限制

- **WHEN** 运行反调试陷阱类检测（如 incolumitas 系）
- **THEN** 阶梯如实记录该项为已知限制、不声称通过，供上层据策略决定旁路或人工

#### Scenario: 不默认最强档按站点选档

- **WHEN** 目标站点仅需较低档即可通过
- **THEN** 阶梯不默认上最强档（T2/T3 更贵且个别站点反被拦），交 `tier-selection` 选最小够用档

#### Scenario: 命中硬挑战不盲目对抗

- **WHEN** 某档会话执行中命中图形/音频验证码或风控人机挑战
- **THEN** 该档停止对该挑战的自动对抗尝试，经 `onEscalation` 交 `tier-selection` 升级人工（不盲解）

