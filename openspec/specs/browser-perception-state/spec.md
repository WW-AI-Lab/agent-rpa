# browser-perception-state Specification

## Purpose
定义浏览器页面感知的可信事实边界：以同一 `snapshot_id/epoch` 对齐多模态通道，确定性分类阻断并过滤不安全候选，同时对受限 schema 抽取返回稳定诊断与字段 provenance。该能力不负责登录、挑战绕过、站点业务决策或 LLM 推理。

## Requirements
### Requirement: 对齐且可追踪的页面事实信封
系统 MUST 将一次感知表示为不可变 `PageState`，至少携带 `snapshot_id`、单调 `epoch`、URL、title、document identity、采集时间、各通道状态、blockers、modal/conflicts 与候选安全摘要；同一响应内所有 AX、DOM、screenshot、OCR、候选和字段 provenance MUST 引用同一 `snapshot_id/epoch`。

#### Scenario: 同一快照内通道对齐
- **WHEN** `observe` 成功返回 AX、DOM 与 screenshot
- **THEN** 三个通道、候选列表和 `page_state` 引用相同 `snapshot_id/epoch`，且 URL/title 属于该 document identity

#### Scenario: 导航后 epoch 递增
- **WHEN** 页面发生 document replacement 或导航提交并再次采集
- **THEN** 新 `PageState.epoch` 大于旧值，旧快照事实不会被标记为当前页

#### Scenario: 通道缺失不伪装成功
- **WHEN** 调用方请求 DOM 但 driver 返回 unsupported、timeout 或 error
- **THEN** `missing_channels` 记录稳定原因码，响应不得用空 DOM 表示完整成功

### Requirement: 确定性页面阻断分类与安全升级
系统 MUST 以零 LLM 的确定性规则分类 `login_required`、`captcha`、`challenge`、`global_modal`、`page_error`、`loading`、`conflict` 与 `unknown`；阻断当前任务的状态 MUST fail closed，并按既有统一信封返回 `NEEDS_HUMAN` 或结构化不可操作原因。

#### Scenario: 登录遮罩升级人工
- **WHEN** 登录 modal 覆盖主要交互区且当前会话无可用授权状态
- **THEN** `page_state` 标记 `blocked=true`、`reason=login_required`，工具返回 `NEEDS_HUMAN`，不自动绕过或输入凭据

#### Scenario: 截图与 AX 冲突时失败关闭
- **WHEN** screenshot 检出全局遮罩而 AX/DOM 仍只暴露背景控件
- **THEN** `page_state` 标记跨模态 `conflict`，背景候选不进入可执行列表且不会自动产生输入事件

#### Scenario: 分类全程零 Token
- **WHEN** 任意页面状态被分类或重新分类
- **THEN** 底座侧 LLM 调用计数与 `token_cost` 增量均为 0

### Requirement: 候选动作安全性与可解释排除
系统 MUST 在排序前按视口、几何有效性、可见性、遮罩、disabled 状态、可操作 role 与 blocker 关系过滤候选；返回候选 MUST 携带 `ref`、`epoch`、source channels 和安全理由，被排除项 MUST 可通过聚合诊断说明原因。

#### Scenario: 被遮罩背景候选被抑制
- **WHEN** 全局 modal 遮挡背景搜索框
- **THEN** 搜索框不出现在可执行候选列表，诊断将其计入 `occluded_by_modal`

#### Scenario: 离屏或无效几何不成为点击候选
- **WHEN** AX 节点没有有效 bbox、完全离开 viewport 或不可操作
- **THEN** 节点不成为点击候选，且不会被赋予可执行安全状态

### Requirement: 结构化抽取结果具有诊断与字段 provenance
系统 MUST 对受限 schema 的 object/list/scope/text/attribute/regex/basic-type/required 语义做确定性执行；每个成功字段 MUST 关联 snapshot、schema path、source locator/ref、channel 与转换信息，不支持语义、必填缺失或类型失败 MUST 返回稳定诊断，禁止把输入 schema 回显为数据。

#### Scenario: 列表作用域和类型转换成功
- **WHEN** schema 指定商品列表容器，并抽取 title、price number 与 href attribute
- **THEN** 返回类型符合 schema 的列表，且每个字段 provenance 指向对应容器、ref/locator、source channel 与同一 snapshot

#### Scenario: 必填字段缺失失败关闭
- **WHEN** required 字段在声明 scope 内不存在
- **THEN** 返回 `EXTRACTION_REQUIRED_FIELD_MISSING` 与字段路径，不把 schema 文本或空字符串当作成功值

#### Scenario: 不支持 schema 被拒绝
- **WHEN** schema 请求任意 JavaScript 或未声明操作
- **THEN** 返回 `EXTRACTION_SCHEMA_UNSUPPORTED`，不执行脚本且无浏览器副作用

#### Scenario: 抽取全程零 Token
- **WHEN** 执行任意受支持 schema extraction
- **THEN** 底座侧 LLM 调用计数为 0，结果只来自确定性定位、取值与转换
