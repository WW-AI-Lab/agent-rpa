## MODIFIED Requirements

### Requirement: observe 原语（多模态感知）
底座 SHALL 提供 `observe` 原语：在探索 Run 内按调用方声明的 `modalities/channels` 向 `BrowserNode.Snapshot` 发出真实通道请求，并返回同一 `snapshot_id/epoch` 下的 `PageState`、实际 payload、通道完整性、候选动作与诊断。默认响应至少包含截图、AX-tree（含稳定元素 `ref`）与 DOM 摘要；不可用通道 SHALL 返回稳定缺失原因，不得以空值伪装成功。候选中的可变输入 SHALL 以 `%变量%` 占位；阻断或跨模态冲突时 SHALL 抑制不安全背景候选并返回既有结构化升级语义。采集、融合与分类 SHALL 完全经 BrowserNode/确定性 sensing 执行且不产生任何 LLM 调用（0 Token）。

#### Scenario: observe 返回对齐页面状态与安全候选
- **WHEN** Agent 在探索 Run 内调用 `observe` 请求 screenshot、AX 与 DOM
- **THEN** 返回同一 snapshot/epoch 的 PageState、非空 payload 或逐通道缺失原因以及安全候选，候选变量以 `%变量%` 占位

#### Scenario: 多模态融合能力缺席时诚实降级
- **WHEN** `multimodal-sensing` 未部署且 Agent 调用 `observe`
- **THEN** `observe` 返回 BrowserNode 原始通道与 `degraded` 标记；若无法判定 blocker，则不乐观暴露安全敏感候选

#### Scenario: 页面阻断显式升级
- **WHEN** PageState 规则判定当前任务被登录或硬挑战阻断
- **THEN** `observe` 返回 `NEEDS_HUMAN` 与稳定 reason、run/session 标识，不执行任何输入动作

#### Scenario: observe 不产生 LLM 调用
- **WHEN** 一次探索 Run 内发生任意次 `observe` 调用
- **THEN** 底座侧 LLM 调用计数为 0，`observe` 的耗时与产物仅来自浏览器采集和确定性规则

### Requirement: extract 原语（按 schema 抽取）
底座 SHALL 提供 `extract` 原语：在探索 Run 内按受限 schema 从当前 `snapshot_id/epoch` 或指定容器作用域确定性抽取 object/list 字段，支持 text/attribute、可选 regex、required 与基础类型转换。成功结果 SHALL 携带字段 provenance；必填缺失、类型失败、过期快照或不支持 schema SHALL fail closed 并返回结构化 diagnostics，禁止回显输入 schema 冒充数据。抽取使用的定位、schema 与 provenance SHALL 进入录制上下文，且全程不产生 LLM 调用（0 Token）。

#### Scenario: 按 schema 抽取列表并记录 provenance
- **WHEN** Agent 携带商品容器 scope、字段定位、类型与 attribute schema 调用 `extract`
- **THEN** 返回符合 schema 的结构化列表和字段 provenance，并把 schema/定位/来源 snapshot 记录进录制上下文

#### Scenario: schema 或数据不满足时结构化失败
- **WHEN** required 字段缺失、类型转换失败、snapshot 已过期或 schema 含不支持操作
- **THEN** 返回稳定 error code 与字段路径，不回显 schema、不猜测值且不产生浏览器输入副作用

#### Scenario: extract 不产生 LLM 调用
- **WHEN** 探索 Run 内发生任意次 `extract` 调用
- **THEN** 底座侧 LLM 调用计数保持为 0
