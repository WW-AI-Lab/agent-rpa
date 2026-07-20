## ADDED Requirements

### Requirement: driver-cdp 产出真实 DOM 与对齐页面事实
`driver-cdp` MUST 执行 Snapshot 请求的 channels，并从同一 document state 产出 URL/title、document identity、AX、DOM、screenshot/OCR 及通道状态；请求通道不可用时 MUST 返回稳定原因，禁止无诊断空 payload。

#### Scenario: 受控真实 Chrome 返回 DOM
- **WHEN** 对包含可见表单、列表和 modal 的受控真实 Chrome 页面请求 AX、DOM 与 screenshot
- **THEN** driver 返回可解析非空 AX/DOM、有效 screenshot 和相同 snapshot/epoch，内容对应同一 document

#### Scenario: 导航期间无法对齐时不拼接快照
- **WHEN** 采集过程中 document identity 发生变化
- **THEN** driver 重试受限次数或返回 `snapshot_unstable`，不把不同文档的通道拼为成功响应

### Requirement: driver-cdp 执行受限 schema extraction
`driver-cdp` 的 `Extract` MUST 真正执行 object/list/scope/text/attribute/regex/basic-type/required schema，返回值、字段 provenance 与结构化 diagnostics；MUST NOT 返回输入 schema 作为占位结果，MUST NOT 执行任意 JavaScript。

#### Scenario: 商品列表抽取返回真实值
- **WHEN** 受控页面包含多个商品卡片且调用方提交列表字段 schema
- **THEN** `Extract` 返回页面中的真实 title/price/href 值、正确类型和逐字段 provenance，而不是 schema 字符串

#### Scenario: 不支持 schema 无副作用拒绝
- **WHEN** schema 含任意脚本或未知 operator
- **THEN** driver 返回 `EXTRACTION_SCHEMA_UNSUPPORTED`，不执行脚本、不导航、不产生输入事件

### Requirement: driver-cdp 提供通用 blocker 原始信号
`driver-cdp` MUST 提供 modal 层级、可见性、遮挡几何、document/网络异常和 challenge/login 通用信号供确定性感知层分类；driver MAY 识别通用模式，但 MUST NOT 内置站点业务决策或自动绕过挑战。

#### Scenario: 登录 modal 信号覆盖背景控件
- **WHEN** 真实 Chrome 页面出现覆盖主要 viewport 的登录 modal
- **THEN** driver 标记 modal/occlusion 原始信号，使背景控件可被上层判为 blocked，且不尝试关闭或绕过该 modal
