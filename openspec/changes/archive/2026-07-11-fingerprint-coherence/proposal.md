# Proposal: fingerprint-coherence

## Why

M3 里程碑「隐身阶梯完备」的验收主线是 SC3/SC4——**指纹一致性自检**（蓝图 03 §4 指纹一致性引擎 Coherence Engine）。当前该能力的地基已在 M1 铺好，但派生本体无人实现：`profile` 库只解析出身份来源 `(profile, seed)` + 确定性地理归属 + 一身份一持久化目录，并在 `catalog.go` 明确把"完整的指纹派生 DAG"委托给本 change（`internal/transport/profile/catalog.go`："完整的指纹派生 DAG 属 fingerprint-coherence，本切片只需稳定的 (OS, Geo) 归属"）；`browser-lifecycle` 的 Warming 自检门已在消费 `CoherenceReport` 并按 `CoherenceFail`/`GeoMismatch` 拒启（`internal/transport/lifecycle/lifecycle.go`），但报告是否"自洽"缺一份权威的派生判据；`stealth-selfcheck` 的"探针核对指纹面自洽" requirement 已显式声明"本 change 依据当前注入的占位画像执行一致性核对，具体派生规则由 `fingerprint-coherence` 提供"；`driver-cdp` 的 top-of-frame 注入接口已就位（`drivers/driver-cdp/driver_cdp/fingerprint.py`），但只从 profile **名**猜 OS 家族给一族占位值——**不吃 seed、不跨面派生**，因此同 OS 家族的所有身份得到同一枚占位指纹，既无法逐身份分离声誉，也不是真正的关系型自洽。

缺的正是把 `(profile, seed)` 关系型派生为**跨面自洽、字节级稳定、地理对齐**的完整指纹的引擎（I-3，本 change 的核心不变量）。没有它：占位指纹一次跨面对比（如 Mac UA 配 Linux WebGL，或时区/语言与出口 IP 地理矛盾）就破功（蓝图 03 §1"形状一致性比任何单点技巧更重要"）；`profile` 的"派生画像字节级稳定"承诺悬空；Warming 自检门与 stealth-selfcheck 探针缺一份可核对的"自洽判据"；SC3/SC4 无从验收。同时多条不变量必须由本组件**机器强制**而非靠约定：**I-3**（单一 `(profile, seed)` 派生、跨面自洽、不逐面随机、字节级稳定）；**I-5**（持久化真实 Profile/cookies 是机密身份资产，只进 Vault、技能包/日志只见 `%vault:...%`；派生输入只用身份标签、绝不含机密）；**I-1**（派生结果经 `BrowserNode` 契约表达，控制面不感知驱动细节）；地理一致性（时区/语言/`navigator` 与出口 IP 对齐，冲突复用既有 `GeoMismatch` 拒启，绝不制造矛盾）。

## What Changes

- **新增指纹一致性引擎（Coherence Engine）**（`internal/fingerprint/`）：控制面新包，把身份 `(profile, seed)` 关系型派生为一份完整、跨面自洽的 `FingerprintSpec`——
  - **关系型派生 DAG**（蓝图 03 §4）：`UA / UA-CH` → 同 OS 家族的 `WebGL / ANGLE renderer`、`canvas / audio` 噪声参数、`screen / DPR / 字体`、`时区 / 语言 / 地理`；派生确定性（常量权重/映射、无随机、无时间源），跨面矛盾在结构上不可能被派生出来（Mac UA 必配 Mac WebGL）。
  - **一身份一 `(profile, seed)`，字节级稳定**：同一逻辑身份跨会话/跨进程重启派生出字节级一致的 `FingerprintSpec`（长期可累积正常声誉）；不同 seed 派生出**不同但各自自洽**的指纹（逐身份分离声誉）。
  - **宿主 OS 匹配优先（真实即最优）**：host-matched 画像（darwin/arm64 → `mac-*`）的 OS 家族面与真实宿主对齐，逐 seed 变化只落在家族内可信范围（canvas/audio 噪声、screen/DPR/字体），**绝不翻转 OS 家族**。
  - **地理一致性派生与校正**：时区/语言/`navigator` 地理自 `profile` 基线派生；带代理出口时向出口地理**同步校正**；不可调和的地理冲突产出可判定的 `GeoMismatch` 条件（复用既有 `RejectReason`，交 Warming 自检门拒启，不制造矛盾、不新增拒启原因）。
- **新增指纹自洽判据（Coherence Criteria）**（`internal/fingerprint/`）：一份对"观测到的指纹面"做跨面自洽判定的确定性谓词，供 `stealth-selfcheck` 探针与 `CoherenceReport` 消费——**兑现** stealth-selfcheck 已声明的委托（"具体派生规则由 fingerprint-coherence 提供"），本 change 是该判据的唯一定义方。
- **契约演进**（`api/proto/browsernode.proto`）：新增 `FingerprintSpec` message 并作为 `LaunchSessionRequest` 的**可选**字段承载控制面派生结果，供驱动 top-of-frame 注入——向后兼容字段追加（未携带 = 既有语义，驱动回退占位），`BrowserNode` 保持恰好 14 个方法。`FingerprintSpec` 只承载可观测指纹面派生值，MUST NOT 承载 cookies/localStorage/凭据（I-5）。
- **明确不做（Non-Goals）**：
  - **行为参数生物力学本体**（`hand`/`tremor`/`wpm`/`scrollStyle` 的采样与注入）属 M3 `behavior-synthesis`；与本 change **共享同一 seed 但派生不同面**——本 change 拥有指纹面派生并定义 sub-seed 命名空间约定，行为面派生归 behavior-synthesis（职责边界见 design D9）。
  - **隐身档位选择/升级记忆/T3 代理轮换池编排**属 M3 `stealth-ladder-tiers`；本 change 只在给定出口地理时做指纹侧地理校正，不做代理编排/选档（协调点见 design）。
  - **驱动侧具体注入实现**（`addScriptToEvaluateOnNewDocument` / `Fetch.fulfillRequest` 的 CDP 调用本体）属 `driver-cdp` 增量；本 change 定义**规格/契约与控制面派生**，并用 M0 fake 驱动验证契约携带语义。
- 无破坏性变更（全新 capability + 既有契约的向后兼容字段追加）。

## Capabilities

### New Capabilities

- `fingerprint-coherence`: 指纹一致性引擎——从单一 `(profile, seed)` 关系型派生跨面自洽（UA/UA-CH → 同 OS 家族 WebGL/ANGLE、canvas/audio、screen/DPR/字体、时区/语言/地理）、字节级稳定、逐身份分离的完整 `FingerprintSpec`（I-3）；宿主 OS 匹配优先（真实即最优）；地理一致性派生与向出口同步校正、冲突产 `GeoMismatch`；定义供 `SelfCheck`/`CoherenceReport` 校验的自洽判据；产出可经 `BrowserNode` 契约携带、供驱动 top-of-frame 注入的指纹规格；身份即机密资产的 I-5 边界（cookies/凭据不入 `FingerprintSpec`）；与 `behavior-synthesis` 共享 seed 的派生职责边界。机器强制 I-3/I-1/I-5。落地 SC3/SC4 的指纹一致性自检半边。

### Modified Capabilities

- `browsernode-contract`: 新增（ADDED）「`LaunchSession` 携带控制面派生的一致性指纹」requirement——`LaunchSessionRequest` 追加向后兼容的可选 `FingerprintSpec` 字段，承载控制面派生的跨面自洽指纹供驱动 top-of-frame 注入；未携带时行为与既有契约完全一致；`BrowserNode` 保持恰好 14 个方法；`FingerprintSpec` 不承载 cookies/凭据（I-5）。**不修改**任何既有 requirement（既有会话绑定 `IdentitySpec + Tier + ProxySpec` 的行为不变，指纹是纯追加关注点），取舍论证见 design D3。

## Architecture Impact

- **依赖（按 capability 名引用）**：
  - `profile`（M1，已实现并归档）：本能力消费其 `Select` 产出的 `Identity{Spec, Geo, StateDir}` 作为派生输入（`(profile, seed)` 与确定性地理归属）；`profile` 已显式让渡指纹派生本体给本 change（catalog.go 注释），故本 change 是"兑现既有委托"，**不修改** `profile` 的任何 requirement（判定见 design D4）。
  - `browsernode-contract`（M0，已归档）：派生结果经 `LaunchSession` 携带至驱动（唯一的注入入口，守 I-1）；本 change 对其做 message 级向后兼容演进（新增 `FingerprintSpec`）。
  - `browser-lifecycle`（M1，已实现并归档）：Warming 自检门（`evaluateReport`）消费 `CoherenceReport` 的行为不变；本 change 提供使报告有意义的派生 + 自洽判据，**不修改**该门 requirement。
  - `stealth-selfcheck`（M1，已实现并归档）：其"探针核对指纹面自洽" requirement 已声明委托本 change；本 change 定义自洽判据供其探针消费，属"兑现委托"，**不修改**其 requirement（判定见 design D4/D7）。
  - `session-pool`（M1，已实现并归档）：其"可选代理出口编排"把出口地理作为约束交自检门；本能力在派生期消费该出口地理做地理校正，接口不变。
  - `transport-driver-cdp-t2`（M1，已实现并归档）：`driver-cdp` 的 `fingerprint.py` 占位注入接口与 `selfcheck.py` 指纹自洽探针在本 change 落地后由**驱动侧增量**改为消费真实派生结果与自洽判据（实施 gate，见 tasks 第 5 节）。
- **接口边界**：派生引擎在**启动适配边界**（`internal/transport` 客户端适配层，proto↔领域类型转换处）被调用——由 `Identity` 派生 `FingerprintSpec` 并填入 `LaunchSessionRequest`；`profile`/`lifecycle`/`pool` 三切片操作领域类型、零改动。自洽判据是纯谓词，被 `driver-cdp` 的 `SelfCheck` 探针（驱动侧增量）与控制面守护测试共同消费。
- **数据模型**：不新增持久化实体——`FingerprintSpec` 是从 `(profile, seed)` 确定性派生的进程内/传输结构，无需存储（同输入恒得同输出）；持久化真实 Profile（cookies/localStorage）仍归 `profile` 的 `StateDir` 与 Vault 治理，不进 `FingerprintSpec`（I-5）。
- **配置**：不新增 config 顶层段——派生对 `(profile, seed)` 确定性、M3 期无用户可调旋钮；`profile` catalog 已承载 `(OS, Geo)` 归属，噪声模型等为包内常量（论证见 design D10）。
- **代码位置**：`internal/fingerprint/`（派生 DAG、各指纹面派生器、跨面自洽约束、自洽判据、地理校正、sub-seed 命名空间）；`api/proto/browsernode.proto` 的 message 级追加与 M0 fake 驱动/契约测试扩展；驱动侧注入与探针改造落 `drivers/driver-cdp/`（实施期，gate）。
- **测试模式**：纯逻辑单测（派生确定性/字节级稳定、跨面自洽、地理校正、自洽判据判定、sub-seed 隔离）+ 不变量守护测试（I-3 双跑逐字节一致与不同 seed 分离、I-1 静态 import 校验、I-5 派生输入/输出无机密否定用例、`GeoMismatch` 拒启路径）+ 契约测试（fake 驱动携带 `FingerprintSpec` 语义 + 向后兼容）+ 集成/e2e（真实 driver-cdp 消费派生结果与判据后的 SC3/SC4 自检验收，gate）。

## Impact

- 新增代码：`internal/fingerprint/`（派生引擎、指纹面派生器、跨面自洽约束、自洽判据、地理校正及其单测）。
- 修改代码：`api/proto/browsernode.proto`（`FingerprintSpec` message + `LaunchSessionRequest` 可选字段追加）、`api/proto/browsernode.pb.go`（重生成）、`internal/transport` 启动适配层（派生并填充 `FingerprintSpec`）、M0 契约测试套件随 delta 扩展；驱动侧 `drivers/driver-cdp/`（注入与探针改造，实施期 gate）。
- 依赖：不新增控制面 Go 第三方依赖（派生用标准库 hash/确定性数学）；OCR/渲染栈依赖不涉及。
- 下游解锁：`stealth-ladder-tiers`（M3，依赖本 change 的指纹派生 + `behavior-synthesis` 的行为派生做整体选档/升级记忆/T3 代理轮换）；`transport-driver-cdp-t2` 的驱动侧注入改造（消费真实派生结果，去占位）。
- 无破坏性变更：契约演进为可选字段追加，旧驱动/旧适配器不受影响（未携带 `FingerprintSpec` = 既有占位语义）。
