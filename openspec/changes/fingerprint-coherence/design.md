## Context

蓝图 03 §4 定义了指纹一致性引擎（Coherence Engine）的核心思想：**所有指纹面从单一 `(profile, seed)` 派生、跨面自洽、绝不逐面随机**（I-3），一次跨面对比（如 Mac UA 配 Linux WebGL）就破功；蓝图 03 §1/§7 进一步指出"形状一致性比任何单点技巧更重要"、"本地优先=隐身最优"。M1 已把地基铺齐、并显式把派生本体让渡给本 change：

- `profile`（M1 实现并归档）：`Store.Select` 产出 `Identity{Spec{Profile,Seed}, Geo, StateDir}`，实现"宿主 OS 匹配优先"（`hostDefaultProfile`）、"带出口地理选一致画像"（`pickGeoConsistent`）、"一身份一状态目录"（`stateDirFor`，sha256 派生、不含机密）；`internal/transport/profile/catalog.go` 注释明确"完整的指纹派生 DAG 属 fingerprint-coherence，本切片只需稳定的 (OS, Geo) 归属"。
- `browser-lifecycle`（M1 实现并归档）：`lifecycle.go` 的 `warmingGate`/`evaluateReport` 是进入 Ready 的唯一关口——`!Coherent || WebdriverTrace || HeadlessTrace → CoherenceFail`，`!GeoConsistent → GeoMismatch`，复用 `core.RejectReason`/`core.LaunchError`；崩溃恢复与暖复用都重经此门。
- `stealth-selfcheck`（M1 实现并归档）：其"探针核对指纹面自洽" requirement 已写明"本 change 依据当前注入的占位画像执行一致性核对，具体派生规则由 `fingerprint-coherence` 提供"。
- `driver-cdp`（M1 实现并归档）：`fingerprint.py` 落了 top-of-frame 注入接口，但只从 profile **名**猜 OS 家族给一族占位值（`profile_for` 不吃 seed、不跨面派生）；`driver-cdp` spec"一致性指纹注入 top-of-frame（接口）"声明"具体 `(profile, seed)` 指纹派生由后续 `fingerprint-coherence` 提供"。
- 契约：`api/proto/browsernode.proto` 的 `LaunchSessionRequest{IdentitySpec, Tier, ProxySpec}` 无任何指纹字段；`CoherenceReport{coherent, webdriver_trace, headless_trace, geo_consistent, notes}` 已冻结。

中间的**指纹派生本体**完全空缺：没有关系型 DAG、没有 seed 参与的跨面派生、没有字节级稳定的逐身份指纹、没有供自检门校验的权威"自洽判据"。本 change 填补它，把 `(profile, seed)` 派生为跨面自洽、字节级稳定、地理对齐的 `FingerprintSpec`，供驱动 top-of-frame 注入并被自检门/探针校验。

约束（不可违背）：

- **I-3**（本 change 核心）：指纹从单一 `(profile, seed)` 派生、跨面自洽、不逐面随机、字节级稳定；同 profile 不同 seed 得不同但各自自洽的指纹。
- **I-5**：持久化真实 Profile（cookies/localStorage）是机密身份资产，只进 Vault、技能包/日志只见 `%vault:...%`；`FingerprintSpec` 只含可观测指纹面值、不含 cookies/凭据；派生输入只用身份标签。
- **I-1**：派生结果经 `BrowserNode` 契约表达；控制面 `internal/fingerprint/` 不 import 任何具体驱动库。
- **地理一致性**：时区/语言/`navigator` 与出口 IP 地理对齐；冲突复用既有 `GeoMismatch`，绝不制造矛盾、不新增拒启原因。
- **14 方法冻结**：`browsernode-contract` 把 `BrowserNode` 冻结为恰好 14 方法；本 change 只做 message 级向后兼容演进。

stakeholders / 下游：M3 里程碑 SC3/SC4（指纹一致性自检的直接载体）；`stealth-ladder-tiers`（M3，整体选档/升级记忆/T3 代理轮换，依赖本 change 指纹派生 + `behavior-synthesis` 行为派生）；`behavior-synthesis`（M3，与本 change 共享 seed、派生不同面）；`transport-driver-cdp-t2`（M1，驱动侧注入与探针改造消费本 change 派生结果，其占位实现由本 change 落地后去占位）。

## Goals / Non-Goals

**Goals:**

- 实现 `internal/fingerprint/` 派生引擎：`(profile, seed)` → 关系型 DAG → 完整 `FingerprintSpec`（UA/UA-CH、WebGL/ANGLE、canvas/audio 噪声、screen/DPR/字体、时区/语言/地理），确定性、无随机、无时间源。
- 强制跨面自洽（OS 家族单一派生源传播）、字节级稳定（同身份跨进程一致）、逐身份分离（不同 seed 不同指纹）。
- 宿主 OS 匹配优先（真实即最优）：host-matched 画像 OS 家族面与真实宿主对齐，逐 seed 变化限家族内可信范围。
- 地理一致性派生：自 profile 基线派生、带出口时向出口同步校正、不可调和冲突产 `GeoMismatch`（复用既有 `RejectReason`）。
- 定义供 `SelfCheck`/`CoherenceReport` 校验的自洽判据（兑现 stealth-selfcheck 委托）。
- 契约 message 级演进：`FingerprintSpec` message + `LaunchSessionRequest` 可选字段（向后兼容，14 方法不变），供驱动 top-of-frame 注入。
- 在启动适配边界把派生结果接入 `LaunchSession`（`profile`/`lifecycle`/`pool` 三切片零改动）。

**Non-Goals:**

- 不做行为参数生物力学本体（`hand`/`tremor`/`wpm`/`scrollStyle` 采样与注入，属 `behavior-synthesis`）；本 change 只定义与其共享 seed 的指纹面 sub-seed 命名空间边界（D9）。
- 不做隐身档位选择/升级记忆/T3 代理轮换池编排（属 `stealth-ladder-tiers`）；只在给定出口地理时做指纹侧地理校正，不做代理编排/选档。
- 不实现驱动侧 CDP 注入本体（`addScriptToEvaluateOnNewDocument`/`Fetch.fulfillRequest` 调用、探针改造属 `driver-cdp` 增量）；用 M0 fake 驱动验证契约携带语义。
- 不修改 `profile`/`browser-lifecycle`/`stealth-selfcheck`/`session-pool` 的任何 requirement（判定见 D4）；不修改 `SelfCheck`/`CoherenceReport` 字段；不新增 config 顶层段（D10）；不新增 `BrowserNode` RPC 方法。

## Architecture Assessment

### Existing Design Reuse

- **`profile`（M1）**：`Store.Select → Identity{Spec, Geo, StateDir}` 是派生输入的唯一来源；`(profile, seed)` 稳定性、宿主 OS 匹配、`pickGeoConsistent` 的地理一致选取全部复用，本 change 不重造身份选取。`profile` 已显式让渡指纹派生本体，本 change 是"兑现委托"而非修改（D4）。
- **`browser-lifecycle`（M1）**：`warmingGate`/`evaluateReport` 拒启逻辑与 `core.RejectReason`/`core.LaunchError` 全部复用；本 change 让 `CoherenceReport` 有权威判据支撑，不改门逻辑、不改拒启原因集合。
- **`stealth-selfcheck`（M1）**：其"探针核对指纹面自洽"是自洽判据的消费方；本 change 定义判据，探针（驱动侧增量）消费，属"兑现委托"（D4/D7）。
- **`browsernode-contract`（M0）**：`LaunchSession`/`IdentitySpec`/`ProxySpec`/`CoherenceReport` 全部复用；`FingerprintSpec` 以向后兼容字段追加进 `LaunchSessionRequest`，沿用 M0"message 级追加"演进纪律与 fake 驱动契约测试模式。
- **`core` 领域类型**：`Identity`/`IdentitySpec`/`Geo`/`ProxySpec`/`Geo.Consistent` 复用为派生输入与地理判定；派生引擎产出的领域侧 `FingerprintSpec` 由 `internal/transport` 适配层转 proto（与 I-1"proto↔领域类型适配集中在适配层"一致）。
- **测试模式**：沿用 AGENTS.md 纯逻辑单测 + M1/M2 确立的不变量守护测试（静态 import 校验 + 运行时断言 + 双跑逐字节比对）+ fake 驱动契约测试。

无法复用、需本 change 新建的：关系型派生 DAG（OS 家族传播 + 各指纹面派生器）、sub-seed 命名空间派生、canvas/audio 噪声模型、地理校正、自洽判据谓词——这些是"指纹派生"的本体，代码库中无既有实现（`driver-cdp` 的 `fingerprint.py` 只是占位注入接口，非派生本体）。

### Boundaries and Ownership

- **capability 归属**：`fingerprint-coherence`（新 capability，代码 `internal/fingerprint/`）+ `browsernode-contract` 的 message 级 delta。
- **调用关系**：`internal/transport`（启动适配层，proto↔领域类型转换处）→ `internal/fingerprint.Derive(Identity, *ProxyGeo) → FingerprintSpec` → 填入 `LaunchSessionRequest.fingerprint`。`internal/fingerprint` 只依赖 `internal/transport/core` 领域类型与标准库，**不 import** 任何驱动库/proto stub（I-1，转 proto 在适配层完成）。自洽判据由 `internal/fingerprint` 导出为纯谓词，被 `driver-cdp` 的 `SelfCheck` 探针（驱动侧增量）与控制面守护测试消费。
- **数据/状态所有权**：`FingerprintSpec` 是 `(profile, seed)`（+ 可选出口地理）的确定性纯函数产物，无持久化、无缓存必要（同输入恒得同输出）；持久化真实 Profile（cookies/localStorage）归 `profile` 的 `StateDir` 与 Vault，绝不进 `FingerprintSpec`（I-5）；OS 家族/地理归属数据归 `profile` catalog（本 change 只读消费）。
- **失败/超时/取消/并发/资源释放**：派生是无副作用纯函数，无 I/O、无超时/取消面；地理不可调和不是"错误"而是产出 `GeoMismatch` 标注交自检门（沿用既有拒启路径）；引擎无共享可变状态，天然并发安全。派生失败仅可能是"输入身份非法"（如空 profile），返回结构化错误由适配层按启动失败处理。
- **谁在何时派生**：冷启动（`Launcher.Launch` 经适配层 `LaunchSession`）与崩溃恢复重建（`Recover` 同样经 `LaunchSession`）都在适配层派生；同身份两条路径派生结果字节级一致（恢复不产生不同指纹，保持声誉连续）。

### Options and Rationale

- **新建 `internal/fingerprint/` vs 塞进既有包**：按架构指导复用优先级逐级排查——(1) 无既有能力承担指纹派生（profile 显式让渡）；(2) 在既有模块边界扩展？候选是 `internal/transport/profile`（有 catalog 的 OS/Geo 归属）——否决：profile 的职责是"选哪个身份"，注释已明确不建模指纹细节，派生本体塞入会让 profile 承担远超"选取"的算法复杂度且破坏其"只需 (OS, Geo) 归属"的窄边界；`drivers/driver-cdp`——否决：派生是控制面单一真理源（seed 参与、跨面自洽），Python 驱动侧再实现一套 DAG 违反单源、且违反"控制面派生"。(3) 因此落到"提取小而清晰的共享能力"：`internal/fingerprint/` 输入身份标签、输出 `FingerprintSpec` 与自洽判据，被启动适配层与自检探针共同消费，API 面最小。
- **单一控制面派生 vs 驱动侧派生/双端派生**：选择**单一控制面派生**。理由：seed 必须参与派生（逐身份分离声誉），而派生算法是 Go 控制面单源；若驱动（Python）再派生一遍，两套 DAG 必然漂移、且违反 I-3"单一来源派生"的单源精神与蓝图"控制面派生"。故派生结果必须经契约携带至驱动（D3），驱动只做"注入"不做"派生"。
- **`FingerprintSpec` 承载方式：`LaunchSession` 可选字段 vs 新 RPC vs 状态文件旁路**（见 D3）。
- **契约演进用 ADDED 新 requirement 而非 MODIFIED 既有 requirement**：选择 **ADDED**（见 D3）。既有"Profile→Session→Page 三层资源模型" requirement 的关注点是"会话绑定 `IdentitySpec + Tier + 可选 ProxySpec`"——该行为不因指纹字段而改变（指纹缺省即既有语义），指纹携带是**新增关注点**。按 OpenSpec 指令"只是增加新关注点而不改变既有行为，使用 ADDED"，且与 `multimodal-sensing` 对 `NetworkSignal` 用 ADDED 同构，ADDED 更准确、影响面最小、归档后 requirement 粒度更清晰。
- **地理校正的落点：派生期校正 vs 自检期校正**：选择**派生期校正 + 自检期校验**。派生期据出口地理产出对齐的指纹（`pickGeoConsistent` 已在 profile 侧选出地理一致画像，本 change 据其派生对齐的时区/语言/`navigator`）；自检门只做"校验"（`geo_consistent`），不做"校正"（校正需要重派生，属派生职责）。不可调和冲突在派生期即标注 `GeoMismatch` 交门拒启，与既有 `pickGeoConsistent` 无一致画像→回退宿主默认→自检门 `GeoMismatch` 的现有路径完全对齐（复用不新增）。
- **host-matched 画像的 OS 家族面：真实值 vs 完全合成**：选择**真实值对齐 + 只噪声化噪声面**（见 D6）。
- **自洽判据的定义方：fingerprint-coherence（生产者侧）vs MODIFIED stealth-selfcheck**：选择 **fingerprint-coherence 自身 spec 定义**（见 D7）。
- **canvas/audio 噪声的确定性**：噪声参数（偏移量/种子）自 sub-seed 确定性派生（HMAC 类构造），非运行期随机；同身份恒同噪声（字节级稳定），不同 seed 不同噪声（分离声誉）；噪声幅度为家族内人类可信范围的包内常量。替代方案：运行期随机噪声——否决，破坏字节级稳定与声誉累积（每次会话像新设备）。

### Quality Attributes

- **安全（I-5）**：`FingerprintSpec` 契约层禁止 cookies/凭据字段；派生输入只用身份标签、`stateDirFor` 已证不含机密；守护测试以否定用例断言派生输出与日志无明文机密。持久化 Profile 仍由 Vault/StateDir 治理。
- **可靠性**：派生纯函数、无 I/O、无外部依赖，不引入新故障面；地理冲突走既有 `GeoMismatch` 拒启，绝不带矛盾上场；恢复与冷启动派生一致，声誉连续。
- **性能**：派生为纯内存计算（hash + 常量映射），单次会话启动一次、微秒量级；无缓存必要（同输入同输出，重算成本低于缓存一致性维护）。回放正常路径不重派生（同身份复用已注入的指纹）。
- **可测试性**：派生确定性/字节级稳定、跨面自洽、地理校正、自洽判据、sub-seed 隔离全为纯逻辑，可离线单测；确定性以"同输入双跑逐字节比对"直接断言；跨面矛盾以构造否定用例断言判据。
- **可观测性**：派生可选输出结构化诊断（OS 家族、地理来源、是否校正）——均为非机密字段，供自检 `notes` 与审计消费。
- **可维护性**：各指纹面派生器为独立子组件、共享 OS 家族源，未来增面（如 fonts 细化）只加派生器不改骨架；噪声幅度/家族值为包内常量，Chrome 版本升级只改 catalog 基线。

### Complexity and Exceptions

- 新增 `internal/fingerprint/` 一个包属**当前真实复杂度**：SC3/SC4 是 M3 里程碑验收本体、`stealth-ladder-tiers` 的上游能力汇聚点，非投机设计。控制方式：本包只做派生与判据，不做选档/代理编排/注入本体（分别归 stealth-ladder-tiers/driver-cdp）；公开接口面限定为 `Derive(Identity, *ProxyGeo) → FingerprintSpec`、`Criteria(observed) → coherent` 两组。验证方式：不变量守护测试 + 与 stealth-selfcheck/driver-cdp 的消费契约 + SC3/SC4 e2e。回滚方式：适配层停止填充 `FingerprintSpec` 字段即回到 M1 占位语义，移除 `internal/fingerprint/` 无持久化副作用、无协议破坏。
- 契约演进不新增服务与方法（14 方法冻结）；控制面不新增第三方依赖（标准库 hash/确定性数学）；不新增持久化表、不新增配置顶层段。

## Decisions

- **D1：新建 `internal/fingerprint/` 承载派生 DAG、各指纹面派生器、跨面自洽约束、地理校正与自洽判据。** 替代方案：并入 `internal/transport/profile`——否决，profile 职责是"选身份"且注释已明确不建模指纹细节，派生本体会撑破其窄边界；并入 `drivers/driver-cdp`——否决，派生须控制面单源（seed 参与、跨面自洽），驱动侧再实现违反单源与"控制面派生"。
- **D2：派生为 `(profile, seed)`（+ 可选出口地理）的确定性纯函数——关系型 DAG 以 OS 家族为单一派生源向各面传播，无随机、无时间源，同输入字节级稳定。** 替代方案：逐面独立取值/引入随机——否决，直接违反 I-3"不逐面随机、字节级稳定"，一次跨面对比即破功。
- **D3：`FingerprintSpec` 经 `LaunchSessionRequest` 可选字段承载（向后兼容 message 级追加，14 方法不变），以 `browsernode-contract` 的 ADDED 新 requirement 定义，不修改既有 requirement。** 替代方案：(a) 驱动侧再派生——否决，双 DAG 漂移、违反单源；(b) 新增 `SetFingerprint` RPC——否决，直接违反 14 方法冻结；(c) 经 `StateDir` 状态文件旁路传递——否决，`LaunchSession` 当前也不传 `StateDir`、旁路是隐式契约、无向后兼容与契约测试抓手；(d) MODIFIED 既有会话绑定 requirement——否决，既有绑定行为不变（指纹缺省=既有语义），指纹是新增关注点，ADDED 更准（与 multimodal-sensing 的 NetworkSignal ADDED 同构）。
- **D4：`profile`/`browser-lifecycle`/`stealth-selfcheck`/`session-pool` 零 MODIFIED——本 change 是"兑现既有委托"而非"修改既有行为"。** `profile` catalog 注释已把指纹派生 DAG 让渡本 change、`stealth-selfcheck` requirement 已声明"派生规则由 fingerprint-coherence 提供"、`browser-lifecycle` 自检门逻辑不变、`session-pool` 出口地理约束接口不变。这与 `self-heal` 零 MODIFIED 消费上游、`locator-repository` 兑现 `Locator.strategy` 委托同构：**消费既有自由度/兑现既有委托 ≠ 修改契约**。替代方案：MODIFIED `profile`（把 `FingerprintSpec` 塞进 `Identity`）——否决，profile 未声明拥有派生本体、且会让 profile spec 承担派生语义；MODIFIED `stealth-selfcheck`（把判据写进探针 requirement）——否决，判据是"生产者写什么"、本 change 是唯一定义方，改消费方 spec 牵动 M1 归档契约且收益为零。
- **D5：地理校正在派生期完成、自检期只校验；不可调和冲突产 `GeoMismatch`（复用既有 `RejectReason`），走既有 `pickGeoConsistent → 回退宿主默认 → 自检门 GeoMismatch` 路径，不新增拒启原因、不新增自检门。** 替代方案：新增 `FingerprintMismatch` 类拒启原因——否决，`GeoMismatch`/`CoherenceFail` 已覆盖两类冲突，新增会与既有门语义重叠、制造矛盾。
- **D6：host-matched 画像的 OS 家族面（UA/UA-CH、WebGL/ANGLE、platform）对齐真实宿主真实值，逐 seed 变化只落 canvas/audio 噪声与 screen/DPR/字体家族内可信范围，绝不翻转 OS 家族。** 理由：蓝图 03 §1"代理不救命、TLS/JS 指纹源自真实宿主"——覆盖 host-matched 画像的 UA/WebGL 反而可能与真实 TLS/H2 形状矛盾（制造 §7 的"形状矛盾"）；真实即最优。替代方案：完全合成 OS 面——否决，与真实宿主 TLS/H2 冲突风险高、且 host-matched 场景本就该用真实值。
- **D7：自洽判据（coherence criteria）定义在 fingerprint-coherence 自身 spec（生产者侧），由 stealth-selfcheck 探针消费，不 MODIFIED stealth-selfcheck。** 判据本质是"派生规则的对偶——什么组合算自洽"，与派生同源、由唯一生产者定义最自然；stealth-selfcheck 的 requirement 已预留该委托。替代方案：判据进 stealth-selfcheck spec——否决，等于把派生规则的一半挪到消费方，牵动 M1 归档 spec 且未来判据演进要改两处。
- **D8：`FingerprintSpec` 只承载可观测指纹面派生值，cookies/localStorage/凭据绝不入内（I-5）；持久化真实 Profile 仍归 `profile.StateDir` 与 Vault 治理。** 指纹面值是浏览器对每个站点都暴露的可观测面（非机密），机密是 cookies/声誉状态。替代方案：把身份画像整体（含 cookies）塞进 `FingerprintSpec` 传输——否决，直接违反 I-5"机密只进 Vault、只见占位"。
- **D9：指纹面与行为面从同一 `seed` 派生但落在互不重叠的 sub-seed 命名空间；本 change 定义并拥有指纹面命名空间（如 `sub_seed = KDF(seed, "fingerprint")`），行为面命名空间归 `behavior-synthesis`。** 理由：I-3 要求"同一身份行为风格与指纹稳定且各自可复现"，命名空间隔离使两面独立演进、互不串味、且引入 behavior-synthesis 不改变既有指纹派生结果（字节级稳定不被破坏）。替代方案：指纹与行为共用同一派生流——否决，行为派生器的任何调整都会移动指纹字节，破坏声誉连续；两面各用独立随机源——否决，违反"同一身份从单一 seed 派生"的可复现性。
- **D10：不新增 config 顶层段——派生对 `(profile, seed)` 确定性、M3 期无用户可调旋钮；OS/Geo 归属已在 `profile` catalog，噪声幅度/家族基线为包内常量。** 替代方案：新增 `fingerprint` config 段（噪声强度等）——否决，`openspec/specs/config/spec.md` 顶层段是 spec 冻结面（未知顶层 key 报错），为 M3 期无需调节的常量动配置契约不成比例（与 self-heal D5 同构的取舍）；确需调节时随 M4 配置治理统一开段。

## Risks / Trade-offs

- [覆盖 host-matched 画像的 UA/WebGL 可能与真实 Chrome 的 TLS/H2 形状矛盾，反而更易被抓（蓝图 03 §1）] -> D6：host-matched 只对齐真实值、只噪声化 canvas/audio 等噪声面，绝不翻转/覆盖 OS 家族面；守护测试断言 host-matched 派生的 OS 面等于宿主真实基线。
- [字节级稳定 vs 真实 Chrome 版本漂移（真实 Chrome 升级会改真实 UA/WebGL，破坏"字节级稳定"）] -> 派生锚定 `profile` catalog 声明的 Chrome 版本基线（版本化画像），host-match 在派生期对基线做一致性校验；Chrome 升级作为 catalog 版本更新（新画像名/新版本），旧身份指纹保持稳定直至显式迁移；该权衡在 spec 与 Open Questions 记录。
- [canvas/audio 噪声若过均匀或过随机都可被识别] -> 噪声自 sub-seed 确定性派生、幅度落人类可信范围的包内常量（既非零也非过大），同身份恒定、不同身份有别；自洽判据只校验跨面一致性、不校验噪声本身（噪声是"逐身份差异"而非"自洽项"）。
- [`FingerprintSpec` 契约面与驱动实际可注入能力漂移（契约定义了驱动注入不了的面）] -> 契约以抽象指纹面表达、driver-cdp 增量映射到具体 CDP 注入；驱动侧任务显式 gate 于 driver-cdp 增量，契约演进与控制面派生先用 M0 fake 驱动验证，漂移只影响驱动任务排期不影响契约。
- [地理校正在无地理一致画像时回退宿主默认→与出口冲突] -> 完全复用 `profile.pickGeoConsistent` 的既有回退路径（回退宿主默认→自检门 `GeoMismatch` 拒启→池换身份/换出口），本 change 不新造回退逻辑、不制造第二套地理决策。
- [与 `behavior-synthesis` 的 seed 命名空间约定需两个 M3 change 一致，否则行为面引入会移动指纹字节] -> D9 由本 change 定义并拥有指纹面命名空间约定并以守护测试锁定（引入行为面 sub-seed 后指纹派生输出不变）；behavior-synthesis 提案期复用同一约定文档（单源防漂移）。
- [驱动侧未改造前，注入的仍是占位指纹，SC3/SC4 e2e 不能全绿] -> 实施 gate：驱动侧注入/探针改造依赖 driver-cdp 增量；控制面派生、判据、契约携带、fake 驱动契约测试不受 gate，可先行；e2e 在驱动增量落地后跑（tasks 明确 gate，与 self-heal/multimodal 的 gate 模式一致）。

## Migration Plan

契约演进为 proto3 向后兼容字段追加：旧驱动/旧适配器无需改动即可与新控制面共存（`LaunchSessionRequest.fingerprint` 缺省 = 既有占位语义）。`internal/fingerprint/` 为全新包，随 `praxisd` 二进制发布；启动适配层在 `LaunchSession` 前派生并填充 `FingerprintSpec`（不填充即回 M1 占位语义）。回滚：适配层停止填充 `fingerprint` 字段——驱动回退占位画像，`profile`/`lifecycle`/`pool` 零改动、无 config 变更、无持久化 schema 变更；proto 追加字段回滚只需停止填充（字段保留不复用编号，遵循 proto 演进纪律）；移除 `internal/fingerprint/` 无副作用（派生无持久化产物）。已注入过真实指纹的身份其 cookies/StateDir 按 `profile` 契约保留（回滚只改"注入什么指纹"，不损坏已有持久化状态）。

## Open Questions

- `FingerprintSpec` 的确切字段集与 UA-CH 高熵提示覆盖度（fullVersionList/model 等），与 `driver-cdp` 增量的实际可注入面对齐后冻结；契约先按 D3 的抽象面定义，实施期按驱动能力细化（向后兼容追加）。
- canvas/audio 噪声模型的具体形态（getImageData 偏移 vs per-channel、AudioContext 增益扰动量级）与 screen/DPR/字体的家族内可信取值集，实现期以构造用例校准后冻结为包内常量。
- host-matched 画像在派生期是"读真实宿主值"还是"用 catalog 锚定的版本基线"——默认用版本基线保证字节级稳定，并在派生期对宿主真实值做一致性校验（不一致告警但不覆盖）；最终策略实施期确认。
- 指纹面 sub-seed 命名空间的具体 KDF 与命名（`KDF(seed, "fingerprint")` 形态）需与 `behavior-synthesis`（M3 同期）提案期对齐并单源冻结，不阻塞本 change 的指纹侧实现。
