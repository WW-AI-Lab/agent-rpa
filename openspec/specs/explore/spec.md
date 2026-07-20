# explore Specification

## Purpose
TBD - created by archiving change explore-record-crystallize. Update Purpose after archive.
## Requirements
### Requirement: 探索 Run 会话模型
底座 SHALL 提供探索 Run（explore run）会话模型：外部 Agent 可创建一个探索 Run，Run 绑定一个隐身浏览器会话（经 `BrowserNode` 契约申请）与一个录制上下文（recorder context）；Run 结束时底座 SHALL 把完整录制轨迹移交 Crystallizer。探索 Run 的生命周期（创建/进行中/完成/放弃）SHALL 由底座管理，Agent 只声明意图与目标达成/放弃。

#### Scenario: 创建探索 Run 并绑定会话与录制
- **WHEN** 外部 Agent 携带意图描述与目标站点创建探索 Run
- **THEN** 底座返回 `run_id` 与就绪的浏览器会话引用，且该 Run 的录制上下文已激活，后续 observe/act/extract 调用均归属该 Run

#### Scenario: Agent 声明目标达成后移交结晶
- **WHEN** Agent 声明探索 Run 目标达成并请求结束
- **THEN** 底座关闭录制上下文，把该 Run 的完整录制轨迹移交 Crystallizer，并返回结晶结果引用（draft 技能包引用或结晶失败原因）

#### Scenario: Agent 放弃探索 Run
- **WHEN** Agent 声明放弃探索 Run（探索失败/升级人工）
- **THEN** 底座 SHALL 不触发结晶，标记 Run 为失败并保留录制轨迹供审计，释放浏览器会话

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

### Requirement: act 原语（拟人单步执行）
底座 SHALL 提供 `act` 原语：在探索 Run 内消费当前可信 PageState 和带 epoch 的 ref，执行限定的语义 click/type/select/scroll/navigate/wait 动作。每步 SHALL 携带唯一 action_id、expected snapshot/epoch、deadline、wait policy 与可选 postcondition；执行前必须完成 blocker/ref/focus/policy 校验，失败时零输入副作用。动作 SHALL 映射到既有 BrowserNode 拟人原语并经 behavior synthesizer 采样，不得暴露裸 click/type 或逐帧轨迹。携带机密文本时 SHALL 仅使用 `secretRef`。结果 SHALL 返回分阶段 ActionOutcome 与新页面状态，输入完成不得自动等同于稳定或断言成功。

#### Scenario: 执行带 epoch 的拟人点击并等待断言
- **WHEN** Agent 以最新 `observe` 返回的 snapshot/epoch/ref 调用 `act`，声明 wait policy 与 postcondition
- **THEN** 底座验证租约后经 HumanClick 执行，返回 input/navigation/stability/assertion outcome 与新 PageState，该步进入录制上下文

#### Scenario: stale 或 blocked 目标零副作用拒绝
- **WHEN** ref epoch 已过期、目标被遮挡或 PageState blocked
- **THEN** `act` 返回稳定结构化错误和 `side_effect_state=none`，不执行任何鼠标、键盘或滚轮事件

#### Scenario: 机密以 secretRef 传入
- **WHEN** Agent 调用 `act` 输入登录口令并以 `%vault:site.login%` 引用传参
- **THEN** 底座把引用透传给 BrowserNode secretRef 通道，明文不出现在入参、outcome、录制轨迹或日志中

#### Scenario: 拒绝非拟人动作类型
- **WHEN** 调用方请求一个不在拟人原语/语义动作白名单内的动作类型
- **THEN** `act` 拒绝请求并返回错误，input event 数为 0

#### Scenario: 重复 action_id 不重复执行
- **WHEN** Agent 因响应不确定而以相同 action_id 重发 act
- **THEN** 返回既有 attempt outcome，不再次注入动作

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

### Requirement: 思考留在外部 Agent 侧（I-6 边界）
底座 SHALL NOT 在探索链路内实现或托管任何 Planner-Actor-Validator 推理循环、目标拆解或"选哪个元素/是否达成"的决策逻辑；这些认知职责属于外部 Agent。底座只提供 observe/act/extract 原语与录制，Agent 经 inbound 逐步驱动。底座在无任何 Agent 驱动配置时，SHALL 仍能创建探索 Run 并响应 observe/act/extract（供程序化/测试驱动），但不代替 Agent 做决策。

#### Scenario: 底座不内嵌决策循环
- **WHEN** 审查探索链路代码路径
- **THEN** 不存在由底座发起的"观察→决策→再动作"自动推理循环；每一步 act/extract 均由外部调用方显式发起

#### Scenario: 无 Agent 驱动时原语仍可用
- **WHEN** 未配置任何 Cognition Port Agent 驱动，测试脚本创建探索 Run 并调用 observe/act/extract
- **THEN** 三原语均正常工作，底座不因缺少 Agent 而阻塞或报错

