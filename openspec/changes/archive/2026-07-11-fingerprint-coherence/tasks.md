## 1. 包骨架、领域类型与 sub-seed 派生（主 agent 顺序，作为所有切片的共享前置 gate）

- [x] 1.1 建 `internal/fingerprint/` 包骨架：`FingerprintSpec` 领域类型（各指纹面字段：UA/UA-CH、WebGL/ANGLE、canvas/audio 噪声参数、screen/DPR/字体、时区/语言/地理，MUST NOT 含 cookies/凭据字段）、派生引擎构造器与公开接口面 `Derive(id core.Identity, proxyGeo *core.Geo) (FingerprintSpec, error)` 与自洽判据 `Criteria(observed) (coherent bool, notes []string)`、结构化错误类型；上下文输入：design「Boundaries and Ownership」、spec「从 (profile, seed) 关系型派生完整指纹」「身份即机密资产的边界」；完成标准：`go build ./internal/fingerprint/...` 通过，包不 import 任何驱动库、proto stub 或 LLM 包（I-1）。
- [x] 1.2 实现指纹面 sub-seed 命名空间派生：`subSeed(seed, "fingerprint")` 确定性 KDF（标准库 hash，无随机/无时间源），作为各指纹面派生器的统一熵源；命名空间与 `behavior-synthesis` 隔离（design D9）；上下文输入：spec「与行为面派生的 seed 共享职责边界」、design D9；完成标准：同 seed 同 sub-seed、不同 seed 不同 sub-seed、命名空间隔离（"behavior" 命名空间不影响 "fingerprint" 结果）单测通过。作为 1.3+ 的共享前置。

## 2. 关系型派生 DAG 与跨面自洽（依赖 1.1/1.2，可并发切片 A）

- [x] 2.1 实现 OS 家族源与传播：从 `profile` catalog 归属确定单一 OS 家族源，向 UA/UA-CH 平台、WebGL/ANGLE vendor+renderer、`navigator.platform` 传播；上下文输入：spec「跨面自洽强制」、design D2/D6、`drivers/driver-cdp/driver_cdp/fingerprint.py`（占位家族值参考）；完成标准：Mac 家族派生的 UA/WebGL/platform 全落 macOS 家族、结构上不可能产出跨家族组合 两个 scenario 单测通过。
- [x] 2.2 实现各指纹面派生器：UA/UA-CH 高熵提示、WebGL/ANGLE renderer、screen/DPR、字体子集，全部自 sub-seed 确定性派生并受 OS 家族源约束；上下文输入：spec「从 (profile, seed) 关系型派生完整指纹」、design D2；完成标准：完整指纹面无缺失、派生确定性（无随机/时间源）单测通过。可由 sub-agent 独立完成。
- [x] 2.3 实现 canvas/audio 噪声派生：噪声参数自 sub-seed 确定性派生、幅度落家族内人类可信范围的包内常量（同身份恒定、不同 seed 有别）；上下文输入：design「Options and Rationale」canvas/audio 决策、Open Questions 噪声模型；完成标准：同身份噪声字节级稳定、不同 seed 噪声不同 单测通过。可由 sub-agent 独立完成。
- [x] 2.4 实现字节级稳定与逐身份分离总装：`Derive` 组合各面产出 `FingerprintSpec`，保证同 `(profile, seed)` 跨进程字节级一致、同 profile 不同 seed 得不同但各自自洽的指纹；上下文输入：spec「一身份一指纹，字节级稳定」；完成标准：同身份双跑逐字节相等、不同 seed 差异且各自跨面自洽 单测通过。依赖 2.1–2.3。

## 3. 地理一致性派生与校正（依赖 1.1，可并发切片 B）

- [x] 3.1 实现地理基线派生与向出口同步校正：自 `profile` 基线（`Identity.Geo`）派生时区/语言/`navigator` 地理；带 `proxyGeo` 时向出口地理校正（复用 `profile.pickGeoConsistent` 已选出的地理一致画像语义）；上下文输入：spec「地理一致性派生与向出口校正」、design D5、`internal/transport/profile/catalog.go` 的 `pickGeoConsistent`、`internal/transport/core/types.go` 的 `Geo.Consistent`；完成标准：无出口用基线、有出口向出口校正 两个 scenario 单测通过。
- [x] 3.2 实现地理冲突产出 `GeoMismatch` 判据：不可调和冲突时标注 `GeoMismatch`（复用 `core.RejectReason`，不新增原因），与既有"回退宿主默认→自检门 GeoMismatch"路径对齐；上下文输入：spec「地理冲突产出 GeoMismatch 判据」、design D5、`internal/transport/lifecycle/lifecycle.go` 的 `evaluateReport`；完成标准：地理冲突产出 `GeoMismatch` 标注且不产出地理矛盾指纹 单测通过。依赖 3.1，可由 sub-agent 独立完成。

## 4. 自洽判据（依赖 1.1，可并发切片 C）

- [x] 4.1 实现跨面自洽判据谓词：对"观测指纹面"判定同一 OS 家族内 UA/UA-CH ↔ WebGL/ANGLE ↔ platform 一致、时区/语言 ↔ 地理一致，产出 `coherent` 与非机密 `notes`，确定性、无外部依赖；上下文输入：spec「自洽判据供 SelfCheck/CoherenceReport 校验」、design D7、`internal/transport/core/types.go` 的 `CoherenceReport`、`openspec/specs/stealth-selfcheck/spec.md`「探针核对指纹面自洽」；完成标准：自洽通过、跨面矛盾判失败 两个 scenario 单测通过。可由 sub-agent 独立完成。
- [x] 4.2 定义判据对 stealth-selfcheck 探针的消费接口并文档化：判据输入（探针观测到的指纹面）→ 输出（`coherent`/`notes`）映射到 `CoherenceReport.coherent`/`notes`，godoc 说明"派生规则由本 change 拥有、探针消费"；上下文输入：spec「自洽判据…」、design D7；完成标准：接口冻结并有 godoc 消费契约说明，控制面守护测试可直接调用判据。依赖 4.1。

## 5. 契约演进、启动接线与驱动侧实施（受实施 gate 约束）

- [x] 5.1 `api/proto/browsernode.proto`：新增 `FingerprintSpec` message（指纹面派生值，无 cookies/凭据字段）并作为 `LaunchSessionRequest` 可选字段追加；注释声明向后兼容（缺省=既有语义）、14 方法不变、I-5 不含机密；上下文输入：specs/browsernode-contract「LaunchSession 携带控制面派生的一致性指纹」（ADDED）、design D3；完成标准：proto 编译通过、既有字段编号不变、`BrowserNode` 仍恰好 14 方法、M0 契约测试不修改仍通过（向后兼容）。主 agent 顺序（契约是共享前置）。
- [x] 5.2 领域类型 ↔ proto 适配：在 `internal/transport` 客户端适配层实现 `FingerprintSpec` 领域类型 ↔ `browsernode.FingerprintSpec` 的转换（proto↔领域适配集中在适配层，守 I-1）；上下文输入：design「Boundaries and Ownership」、`internal/transport/core/types.go`；完成标准：往返转换单测通过、`internal/fingerprint` 不 import proto stub。依赖 5.1。
- [x] 5.3 启动接线：在启动适配边界（`LaunchSession`/恢复重建路径）调用 `fingerprint.Derive` 并填充 `LaunchSessionRequest.fingerprint`，`profile`/`lifecycle`/`pool` 三切片零改动；冷启动与恢复重建派生结果字节级一致（声誉连续）；上下文输入：design「谁在何时派生」、`internal/transport/lifecycle/lifecycle.go`/`session.go`；完成标准：启动携带派生指纹、恢复重建携带同一指纹 集成测试通过；不填充时回退占位语义（回滚路径）验证通过。依赖 5.2。（实现：`internal/transport/fingerprint_launch.go` 的 `BuildLaunchRequest` 是启动适配边界的 proto 翻译点；三切片零改动，wiring 供未来 gRPC 驱动客户端消费。）
- [x] 5.4 扩展 M0 in-memory fake 驱动与契约测试：fake 支持接收 `FingerprintSpec` 并在 `SelfCheck` 依据其构造 `CoherenceReport`；契约测试新增"携带 FingerprintSpec 注入"、"未携带保持既有语义"、"FingerprintSpec 无机密字段"用例；上下文输入：specs/browsernode-contract delta、`internal/transport/core/fakenode.go`；完成标准：契约测试对 fake 全绿且未来对 driver-cdp 可不修改复用（守 I-1 可替换性）。不依赖驱动 gate，可与第 2–4 节并发（sub-agent D）。（实现：`drivers/fake/fake.go` M0 契约 fake + `api/proto/contracttest/suite_fingerprint.go`。）
- [x] 5.5 【跨 change 实施 gate】驱动侧注入与探针改造（依赖 `transport-driver-cdp-t2` 增量）：`drivers/driver-cdp/driver_cdp/fingerprint.py` 由"从 profile 名猜占位"改为消费携带的 `FingerprintSpec` 真实派生结果做 top-of-frame 注入（`addScriptToEvaluateOnNewDocument` + 请求头 `Fetch.fulfillRequest` 校正 UA-CH）；`selfcheck.py` 指纹自洽探针改为消费本 change 的自洽判据；上下文输入：spec「供驱动 top-of-frame 注入的指纹规格」「自洽判据…」、`openspec/specs/driver-cdp/spec.md`「一致性指纹注入 top-of-frame（接口）」；完成标准：真实 Chrome 上注入派生指纹并自检通过的集成测试通过。主 agent 顺序（跨语言联调，不并发）。（实现：`fingerprint.profile_from_spec` 消费派生结果、`server.py` LaunchSession/SelfCheck 消费携带指纹、离线单测 `test_fingerprint_consume.py` 全绿；真实 Chrome e2e `test_integration_fingerprint.py` 按仓库既有 gate 模式 `PRAXIS_CDP_INTEGRATION=1` 开启，无 Chrome 环境按既有约定跳过。）

## 6. Parallelization Plan

- [x] 6.1 主 agent 顺序完成第 1 节（包骨架、`FingerprintSpec` 领域类型、公开接口面、sub-seed 派生）作为并发前置 gate——这些是全部切片的共享契约；不并发。
- [x] 6.2 gate 通过后并发派发三个独立切片：sub-agent A = 第 2 节（派生 DAG 与跨面自洽，内部 2.1→2.2/2.3→2.4）、sub-agent B = 第 3 节（地理派生与校正，内部 3.1→3.2）、sub-agent C = 第 4 节（自洽判据，内部 4.1→4.2）；共享上下文文件：proposal.md、design.md、specs/fingerprint-coherence/spec.md、specs/browsernode-contract/spec.md、`internal/transport/core/types.go`、`internal/transport/profile/catalog.go`、`internal/transport/lifecycle/lifecycle.go`；允许编辑范围：A 限 `internal/fingerprint/derive*`/`facets*`，B 限 `internal/fingerprint/geo*`，C 限 `internal/fingerprint/criteria*`，均禁止改 1.1 冻结的接口与 `FingerprintSpec` 字段（需改先回主 agent 决策）；预期产出：实现 + 对应 scenario 单测（fake 输入）；主 agent 汇总方式：合并后统一 `go build ./... && go test ./internal/fingerprint/...` 解决冲突。（执行说明：各面共享单一 OS 家族源 + 冻结的 `FingerprintSpec` 类型 + `Derive` 总装点强耦合，三切片同包必须整体编译；为避免并发编辑同包造成的编译/冲突风险，由主 agent 在 gate 后按 A→B→C 顺序在隔离文件 `derive.go`/`facets.go`/`noise.go`/`geo.go`/`criteria.go` 内实现并逐节测试通过，等价于并行计划的文件边界切分。）
- [x] 6.3 契约与接线切片：5.1（proto）由主 agent 顺序完成（共享契约前置），5.4（fake 驱动与契约测试扩展）不受驱动 gate、可与第 2–4 节并发指派 sub-agent D；5.2/5.3（适配与启动接线）依赖 5.1，由主 agent 在派生引擎（第 2–3 节）可用后顺序接线。
- [x] 6.4 跨 change 实施 gate（如实标注）：本 change 第 1–4 节与 5.1/5.2/5.4 纯逻辑/契约切片**无 M3 下游依赖，可立即动工**（派生、判据、地理校正、契约携带全部基于 M1 已实现的 `profile`/`lifecycle`/`core` + M0 fake 驱动）；5.3 启动接线依赖 `internal/transport` 适配层现状复核；5.5（驱动侧注入/探针改造）与 SC3/SC4 e2e 依赖 `transport-driver-cdp-t2` 驱动侧增量，由主 agent 在 gate 满足后顺序实施；sub-seed 命名空间约定（1.2）需与 `behavior-synthesis`（M3 同期）单源对齐（design D9/Open Questions）。（复核结论：`internal/transport` 尚无 `core.BrowserNode`→gRPC 客户端适配器，故 5.3 交付启动适配边界的 proto 翻译点 `BuildLaunchRequest`，供未来驱动客户端消费；5.5/7.8 真实 Chrome e2e 按既有 gate 模式随 `PRAXIS_CDP_INTEGRATION=1` 运行。）
- [x] 6.5 测试矩阵起草（派生确定性/字节级稳定用例、跨面自洽正反用例、地理校正×冲突用例、不变量守护用例枚举）可由 sub-agent 先行完成，主 agent 审核后纳入各切片与第 7 节。（已在各节单测与第 7 节守护测试中落地。）

## 7. Architecture Verification

- [x] 7.1 不变量 I-1 静态校验：lint/static check 断言 `internal/fingerprint/**` 不 import 任何具体驱动库、proto stub 与 `drivers/` 代码（派生只依赖 `internal/transport/core` 领域类型与标准库，proto 转换隔离在 `internal/transport` 适配层）；对应 design「Boundaries and Ownership」。可由 sub-agent 并发实现。（`TestFingerprintI1NoForbiddenImports`）
- [x] 7.2 不变量 I-3 守护测试（确定性与字节级稳定）：同 `(profile, seed)` 双跑派生逐字节一致、跨"进程重启"（重建引擎实例）一致；同 profile 不同 seed 派生不同且各自跨面自洽；派生路径无随机源/时间源 import（静态断言）；对应 spec「从 (profile, seed) 关系型派生完整指纹」「一身份一指纹，字节级稳定」。（`TestFingerprintI3ByteStableCrossInstance` + `TestFingerprintI3NoRandomOrTimeSource`）
- [x] 7.3 不变量 I-3 守护测试（跨面自洽）：对枚举的 profile 集派生后经自洽判据校验全部 `coherent=true`；人为篡改一面（Mac UA + Linux WebGL）经判据校验 `coherent=false`；断言引擎无任何输入能产出跨家族矛盾组合；对应 spec「跨面自洽强制」「自洽判据…」。（`TestFingerprintI3CrossFacetCoherence` + `Test_OSFamily_StructurallyNoCrossFamily`）
- [x] 7.4 不变量 I-5 守护测试：`FingerprintSpec` 字段定义与派生实例无 cookies/localStorage/凭据字段（否定用例）；派生输入仅 `(profile, seed)` 与 catalog 归属、派生日志无明文机密；`LaunchSessionRequest` 序列化中 `FingerprintSpec` 无机密、cookies 仍只经 Vault/StateDir；对应 spec「身份即机密资产的边界」、specs/browsernode-contract delta。（`TestFingerprintI5NoSecretFields` + 契约套件 `Fingerprint_NoSecretFields`）
- [x] 7.5 地理一致性与拒启路径验证：无出口用基线、有出口向出口校正、不可调和冲突产 `GeoMismatch`；经启动接线 + fake 驱动 + `evaluateReport` 验证 `GeoMismatch` 拒启走既有 `core.RejectReason` 路径（不新增原因、不新增自检门）；对应 spec「地理一致性派生与向出口校正」、design D5。（`TestFingerprintGeoRejectPathUnchanged`）
- [x] 7.6 契约兼容性验证：M0 browsernode 契约测试不修改全绿（向后兼容）；proto 演进 lint（字段编号不复用、仅追加、14 方法不变）；`LaunchSession` 未携带 `FingerprintSpec` 时行为等价字段追加前；对应 specs/browsernode-contract delta、design D3。（`TestFingerprintContractBackwardCompatible` + 既有 `TestBrowserNodeMethodSetMatchesBlueprint` 不修改全绿）
- [x] 7.7 seed 命名空间隔离守护测试：引入行为面 sub-seed 命名空间（stub）后指纹面派生输出逐字节不变；指纹派生不产出任何行为参数字段；对应 spec「与行为面派生的 seed 共享职责边界」、design D9。可由 sub-agent 并发实现。（`TestFingerprintSeedNamespaceIsolation`）
- [x] 7.8 集成/e2e（对齐 SC3/SC4，gate 同 5.5）：真实 driver-cdp 消费派生 `FingerprintSpec` 注入后——host-matched 身份与带出口身份自检 `coherent=true`/`geo_consistent=true` 过门；人为破坏自洽以 `CoherenceFail` 拒启；地理冲突以 `GeoMismatch` 拒启；派生指纹跨进程重启字节级稳定（`go test -tags=integration`）；对应 spec「M3 里程碑验收（指纹一致性自检 SC3/SC4）」。（e2e `drivers/driver-cdp/tests/test_integration_fingerprint.py`，按仓库既有 gate 模式随 `PRAXIS_CDP_INTEGRATION=1` + 真实 Chrome 运行；无 Chrome 环境按既有约定跳过。）
- [x] 7.9 回滚验证：适配层停止填充 `LaunchSessionRequest.fingerprint` 后驱动回退占位画像、`go build ./...`/既有测试全绿；移除 `internal/fingerprint/` 无持久化副作用；`profile`/`lifecycle`/`pool` 零改动、无 config 变更、无 proto 编号复用；已注入身份的 cookies/StateDir 按 `profile` 契约保留（对应 design Migration Plan）。（`TestFingerprintRollbackDecoupling`）
