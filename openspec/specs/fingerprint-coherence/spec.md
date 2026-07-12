# fingerprint-coherence Specification

## Purpose
TBD - created by archiving change fingerprint-coherence. Update Purpose after archive.
## Requirements
### Requirement: 从 (profile, seed) 关系型派生完整指纹（I-3）

指纹一致性引擎 SHALL 从单一身份来源 `(profile, seed)` 经关系型派生 DAG 产出一份完整的 `FingerprintSpec`（蓝图 03 §4），至少覆盖以下指纹面：`UA / UA-CH`（含 platform/platformVersion/architecture/model/fullVersionList 高熵提示）、`WebGL / ANGLE renderer`（vendor + renderer）、`canvas / audio` 噪声参数、`screen / DPR / 字体`、`时区 / 语言 / 地理`。派生 MUST 确定性：仅以 `(profile, seed)` 与 `profile` catalog 归属为输入，MUST NOT 引入随机源、时间源或逐面独立采样。派生 MUST NOT 依赖任何 Agent 在场，也 MUST NOT 发起任何 LLM/Cognition 调用。

#### Scenario: 派生产出完整指纹面

- **WHEN** 引擎对身份 `(profile=mac-m4-chrome-stable, seed=identity-A)` 派生
- **THEN** 返回的 `FingerprintSpec` 同时含 UA/UA-CH、WebGL/ANGLE、canvas/audio 噪声、screen/DPR/字体、时区/语言/地理各面，无任一必备面缺失

#### Scenario: 派生确定性无随机

- **WHEN** 在不同进程/不同时刻对同一 `(profile, seed)` 各派生一次
- **THEN** 两次结果逐字节一致，派生过程未读取随机源或系统时间

### Requirement: 跨面自洽强制

派生 DAG SHALL 强制指纹各面在同一 OS 家族内相互自洽（蓝图 03 §4"一次跨面对比就会破功"）：UA/UA-CH 声明的 OS 家族 MUST 传播约束到 WebGL/ANGLE renderer、`navigator.platform` 与相关平台字段，使"Mac UA 必配 Mac WebGL"这类关系恒成立。引擎 MUST 在结构上使跨面矛盾（如 Mac UA + Linux WebGL）不可能被派生出来——OS 家族是单一派生源、各面从其派生而非各自独立取值。

#### Scenario: Mac UA 必配 Mac WebGL

- **WHEN** 派生输入的 profile 属 macOS 家族
- **THEN** 产出的 UA/UA-CH 平台、WebGL/ANGLE renderer 与 `navigator.platform` 全部落在 macOS 家族，不出现任何跨家族取值

#### Scenario: 结构上排除跨面矛盾

- **WHEN** 审视引擎的派生路径与其对任意 `(profile, seed)` 的输出
- **THEN** 不存在任何输入能使其产出"UA 家族与 WebGL 家族不一致"的组合（各面从单一 OS 家族源派生）

### Requirement: 一身份一指纹，字节级稳定

同一逻辑身份 `(profile, seed)` SHALL 跨会话、跨进程重启派生出字节级一致的 `FingerprintSpec`（长期可累积正常声誉，蓝图 03 §4"字节级稳定"）。不同 seed（同 profile）SHALL 派生出**不同**的指纹，且每一枚各自跨面自洽——用于逐身份分离声誉，而非共享同一枚指纹。

#### Scenario: 同身份字节级稳定

- **WHEN** 对 `(profile, seed)` 相同的身份在两个独立会话各派生一次
- **THEN** 两枚 `FingerprintSpec` 逐字节相等

#### Scenario: 不同 seed 得不同但各自自洽的指纹

- **WHEN** 对同一 profile 的 `seed=identity-A` 与 `seed=identity-B` 分别派生
- **THEN** 两枚 `FingerprintSpec` 在 canvas/audio/screen 等可变面上不同，但各自跨面自洽（OS 家族一致），可分离声誉

### Requirement: 宿主 OS 匹配优先（真实即最优）

对宿主匹配（host-matched）的画像（如 darwin/arm64 → `mac-*`），派生 SHALL 使 OS 家族面（UA/UA-CH、WebGL/ANGLE、platform）与真实宿主对齐（蓝图 03 §4"真实即最优"、§7 本地优先=隐身最优）。逐 seed 的变化 SHALL 只落在家族内可信范围（canvas/audio 噪声、screen/DPR、字体子集），MUST NOT 翻转 OS 家族或产出与真实宿主/真实 Chrome TLS·H2 形状矛盾的 OS 面。

#### Scenario: darwin 宿主派生 Mac 家族指纹

- **WHEN** 宿主为 darwin/arm64，画像为 `mac-m4-chrome-stable`
- **THEN** 派生的 UA/UA-CH、WebGL 均为 macOS 家族真实值，与宿主一致

#### Scenario: 逐 seed 变化不越出家族可信范围

- **WHEN** 对同一 host-matched 画像的多个 seed 派生
- **THEN** 各 seed 的 OS 家族面完全一致（不翻转家族），仅 canvas/audio/screen/字体等在家族内可信范围变化

### Requirement: 地理一致性派生与向出口校正

时区/语言/`navigator` 地理 SHALL 自 `profile` 的确定性地理基线派生。当会话带代理出口地理（`ProxySpec.Geo`）时，派生 SHALL 向出口地理**同步校正**时区/语言/地理，使指纹地理与出口 IP 地理对齐（蓝图 03 §4/§7"代理时同步校正"）。当画像固定地理与出口地理不可调和（无法在一致前提下对齐）时，引擎 SHALL 产出可判定的 `GeoMismatch` 条件（复用既有 `RejectReason`，MUST NOT 新增拒启原因），交 Warming 自检门拒启；引擎 MUST NOT 产出地理与出口 IP 矛盾的指纹。

#### Scenario: 代理出口地理同步校正

- **WHEN** 身份画像基线地理为 `America/Los_Angeles`/`en-US`/`US`，会话代理出口地理为 `Europe/London`/`en-GB`/`GB` 且存在地理一致的同家族画像
- **THEN** 派生的指纹时区/语言/地理校正为出口地理，与出口 IP 对齐

#### Scenario: 地理冲突产出 GeoMismatch 判据

- **WHEN** 出口地理与可选画像均不可调和一致
- **THEN** 引擎标注 `GeoMismatch` 条件（既有 `RejectReason`），交自检门拒启，不产出带地理矛盾的指纹

### Requirement: 供驱动 top-of-frame 注入的指纹规格

引擎 SHALL 产出一份可被驱动在 top-of-frame（`addScriptToEvaluateOnNewDocument` 于任何页面脚本之前）注入、并对请求头以 `Fetch.fulfillRequest` 校正 UA-CH 的 `FingerprintSpec`，以避免源属性泄漏（蓝图 04 §2）。该规格 SHALL 经 `browsernode-contract` 契约携带至驱动（唯一注入入口，守 I-1）。UA-CH 请求头面与 JS `navigator.userAgentData` 面 SHALL 自同一派生源产出、保持一致。本 change SHALL 定义规格与控制面派生，驱动侧 CDP 注入本体属 `driver-cdp` 增量。

#### Scenario: 派生结果可经契约携带并注入

- **WHEN** 控制面在启动会话时派生出 `FingerprintSpec`
- **THEN** 该规格经 `LaunchSession` 契约字段携带至驱动，驱动可据其在 top-of-frame 注入（本 change 定义规格，注入实现属驱动增量）

#### Scenario: 请求头与 JS 面同源一致

- **WHEN** 引擎派生 UA-CH 高熵提示
- **THEN** 供请求头（`Fetch.fulfillRequest`）与供 JS（`navigator.userAgentData`）的 UA-CH 取值自同一派生源、逐字段一致，不出现头/JS 面矛盾

### Requirement: 自洽判据供 SelfCheck/CoherenceReport 校验

引擎 SHALL 定义一份**指纹自洽判据**（coherence criteria）：一个对"探针观测到的指纹面"做跨面自洽判定的确定性谓词（同一 OS 家族内 UA/UA-CH ↔ WebGL/ANGLE ↔ platform 一致、时区/语言 ↔ 地理一致），供 `stealth-selfcheck` 探针与 `CoherenceReport.coherent` 消费。本 change 是该判据的唯一定义方，兑现 `stealth-selfcheck`"具体派生规则由 fingerprint-coherence 提供"的既有委托。判据 MUST 确定性、无随机、无外部依赖。

#### Scenario: 判据判定自洽通过

- **WHEN** 探针观测到的指纹面全部落在同一 OS 家族且地理与出口一致
- **THEN** 自洽判据判定通过，映射到 `CoherenceReport.coherent = true`

#### Scenario: 判据检出跨面矛盾

- **WHEN** 探针观测到 UA 声明 macOS 但 WebGL renderer 属 Linux 家族
- **THEN** 自洽判据判定失败，映射到 `CoherenceReport.coherent = false`，交自检门以 `CoherenceFail` 拒启

### Requirement: 身份即机密资产的边界（I-5）

持久化真实 Profile（cookies/localStorage）SHALL 被视为机密身份资产，只经 Vault 治理、以 `%vault:...%` 占位在技能包/日志中引用（蓝图 05 §4"身份即资产"）。`FingerprintSpec` SHALL 只承载可观测的指纹面派生值，MUST NOT 承载 cookies、localStorage 或任何凭据明文。派生输入 MUST 仅为身份标签 `(profile, seed)` 与 catalog 归属，MUST NOT 含任何机密；派生过程的日志 MUST NOT 出现明文机密。

#### Scenario: FingerprintSpec 不含机密

- **WHEN** 检视任一 `FingerprintSpec` 的字段定义与派生实例
- **THEN** 只存在指纹面派生值，不存在 cookies/localStorage/凭据字段或明文

#### Scenario: 派生输入无机密、日志无明文

- **WHEN** 检视派生引擎的输入与其调试日志
- **THEN** 输入仅为 `(profile, seed)` 与 catalog 归属；日志不出现任何解引用后的明文机密

### Requirement: 与行为面派生的 seed 共享职责边界

指纹一致性引擎 SHALL 只拥有**指纹面**派生，MUST NOT 派生行为参数（`hand`/`tremor`/`wpm`/`scrollStyle`，属 `behavior-synthesis`）。指纹面与行为面 SHALL 从同一 `seed` 派生但落在**互不重叠的 sub-seed 命名空间**（如指纹面自 `namespace="fingerprint"` 的确定性子派生），使两面各自可复现、互不串味且可独立演进。本 change SHALL 定义并拥有指纹面的 sub-seed 命名空间约定。

#### Scenario: 指纹派生不产出行为参数

- **WHEN** 引擎对任一 `(profile, seed)` 派生
- **THEN** 产出仅含指纹面，不含任何行为参数字段

#### Scenario: 指纹面 sub-seed 与行为面隔离

- **WHEN** 指纹面与（未来）行为面从同一 `seed` 派生
- **THEN** 二者取自不同 sub-seed 命名空间，指纹面派生结果不随行为面派生的引入而改变

### Requirement: M3 里程碑验收（指纹一致性自检 SC3/SC4）

本能力 SHALL 满足 M3 里程碑的指纹一致性自检验收（蓝图 SC3/SC4）：对 host-matched 身份与带出口地理的身份，派生指纹经驱动注入后 MUST 通过 Warming 自检门（`coherent=true` 且 `geo_consistent=true`）；对人为破坏自洽的指纹，自检门 MUST 以 `CoherenceFail` 拒启；对地理不可调和的身份，MUST 以 `GeoMismatch` 拒启；派生指纹跨进程重启 MUST 字节级稳定。

#### Scenario: 一致指纹通过自检门

- **WHEN** host-matched 身份派生指纹注入后启动会话并运行 `SelfCheck`
- **THEN** `CoherenceReport` 为 `coherent=true`、`geo_consistent=true`，会话经 Warming→Ready 投入使用

#### Scenario: 人为破坏自洽以 CoherenceFail 拒启

- **WHEN** 注入一枚 UA 家族与 WebGL 家族矛盾的指纹并运行 `SelfCheck`
- **THEN** 自洽判据判失败、`CoherenceReport.coherent=false`，会话转 `LaunchFailed` 并返回 `CoherenceFail`

#### Scenario: 地理冲突以 GeoMismatch 拒启

- **WHEN** 身份画像地理与出口 IP 地理不可调和
- **THEN** 派生标注 `GeoMismatch`，会话在 Warming 自检门以 `GeoMismatch` 拒启，交池换身份/换出口重试

