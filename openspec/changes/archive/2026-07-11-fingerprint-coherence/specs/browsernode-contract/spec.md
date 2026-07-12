## ADDED Requirements

### Requirement: LaunchSession 携带控制面派生的一致性指纹

契约 SHALL 支持在 `LaunchSession` 时可选携带一份控制面派生的 `FingerprintSpec`——`browsernode.proto` MUST 定义 `FingerprintSpec` message（承载跨面自洽的指纹面派生值：UA/UA-CH、WebGL/ANGLE、canvas/audio 噪声参数、screen/DPR/字体、时区/语言/地理），并作为 `LaunchSessionRequest` 的**可选**字段。驱动携带该字段时 SHALL 据其在 top-of-frame 注入指纹（`addScriptToEvaluateOnNewDocument` / 请求头 `Fetch.fulfillRequest`），避免源属性泄漏。

本演进 MUST 为 message 级向后兼容字段追加：`LaunchSessionRequest` 未携带 `FingerprintSpec`（字段缺省）时，`LaunchSession` 行为与既有契约完全一致（既有"绑定 `IdentitySpec + Tier + 可选 ProxySpec`"的语义不变，驱动按其占位画像处理）；`BrowserNode` 服务 MUST 保持恰好 14 个方法，不新增任何 RPC。`FingerprintSpec` MUST 只承载可观测指纹面派生值，MUST NOT 携带 cookies、localStorage 或任何凭据明文——机密身份资产（持久化 Profile/cookies）只经 Vault 以 `%vault:...%` 占位引用（守 I-5）。具体 `(profile, seed)` 派生本体属 `fingerprint-coherence` capability，本契约只冻结携带形状。

#### Scenario: 携带 FingerprintSpec 时驱动注入控制面派生指纹

- **WHEN** 控制面调用 `LaunchSession` 并在 `LaunchSessionRequest` 携带一份 `FingerprintSpec`
- **THEN** 驱动据该规格在 top-of-frame、任何页面脚本之前注入一致性指纹，而非使用其内置占位画像

#### Scenario: 未携带 FingerprintSpec 时保持既有语义

- **WHEN** 调用 `LaunchSession` 且不携带 `FingerprintSpec`（字段缺省）
- **THEN** `LaunchSession` 行为与字段追加前完全一致（绑定身份/档位/代理，驱动按占位画像处理），既有契约测试无需修改仍通过

#### Scenario: 14 方法不变且指纹规格无机密

- **WHEN** 编译演进后的 `browsernode.proto` 并检视 `FingerprintSpec` message
- **THEN** `BrowserNode` 服务仍恰好暴露 14 个方法；`FingerprintSpec` 只含指纹面派生值，无任何 cookies/localStorage/凭据字段
