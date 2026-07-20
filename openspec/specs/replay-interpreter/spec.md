# replay-interpreter Specification

## Purpose
0 Token 确定性回放解释器：技能包加载与变量绑定（含 Vault 解引用到运行内存）、`action_graph` 遍历与全节点原语执行、控制流（loop/branch/http）、定位器有序束尝试、extract 与 output_schema 汇总、断言校验与 `on_fail` 分流、拟人执行经行为合成接口（回放期重采样）、自愈挂载点接口、`token_cost` 计量与零断言。机器强制 I-4/I-2。（源自 change replay-interpreter-zero-token）
## Requirements
### Requirement: 技能包加载与输入校验

回放解释器 SHALL 加载 `skill-package` 契约定义的技能包，并在执行 `action_graph` 之前按 `io.inputs` 校验调用方传入的参数。缺失必填输入、类型不匹配或引用了未声明的输入时 MUST 拒绝启动回放并返回结构化错误，不得进入 `action_graph` 遍历。

#### Scenario: 必填输入缺失时拒绝启动

- **WHEN** 调用方发起回放但未提供某个 `required: true` 的输入
- **THEN** 解释器 MUST 在遍历任何节点前返回校验错误，指明缺失的输入名，且不产生任何浏览器动作

#### Scenario: 可选输入使用默认值

- **WHEN** 调用方未提供某个带 `default` 的可选输入
- **THEN** 解释器 SHALL 使用契约中声明的 `default` 值绑定该输入

#### Scenario: 输入类型不匹配时拒绝启动

- **WHEN** 调用方提供的输入值类型与 `io.inputs` 声明的 `type` 不一致
- **THEN** 解释器 MUST 返回类型校验错误并拒绝启动回放

### Requirement: 入口变量绑定与 Vault 解引用

回放解释器 SHALL 在入口一次性完成变量绑定，支持 `${inputs.*}`、`${<loop-var>.*}`（loop 迭代项字段）、`${steps.<id>.out.*}`（步间数据流）三类引用语法。`%vault:...%` 机密引用 MUST 仅解引用到运行内存，绝不写入日志、抽取结果、产出或任何持久化（守 I-5）。引用无法解析（未知输入/未执行步骤/未定义迭代变量）时 MUST 报错而非静默置空。

#### Scenario: 输入变量绑定到节点参数

- **WHEN** 节点参数含 `${inputs.query}` 且回放输入提供了 `query`
- **THEN** 解释器 SHALL 用该输入值替换占位后再执行节点动作

#### Scenario: 步间数据流引用上一步输出

- **WHEN** 后续节点参数引用 `${steps.n5.out.url}` 且 `n5` 已执行并产出 `url`
- **THEN** 解释器 SHALL 用 `n5` 的输出值绑定该参数

#### Scenario: 机密解引用只驻内存不落痕

- **WHEN** 节点 `type` 的文本为 `%vault:ecom-x.login%`
- **THEN** 解释器 SHALL 从 Vault 解引用到运行内存并注入输入，且执行日志、抽取结果与产出中 MUST 只见 `%vault:...%` 占位而非明文

#### Scenario: 无法解析的引用报错

- **WHEN** 节点参数引用了未声明的输入或尚未执行步骤的输出
- **THEN** 解释器 MUST 返回绑定错误并中止回放，不得以空值继续

### Requirement: action_graph 遍历与节点原语执行

回放解释器 SHALL 从 `action_graph.entry` 开始遍历节点，并支持 `skill-package` 契约定义的全部节点原语：`navigate`、`click`、`type`、`select`、`scroll`、`wait`、`extract`、`assert`。交互类原语（click/type/select/scroll）MUST 经 `BehaviorSynthesizer` 接口执行，不得使用瞬时机器式操作。解释器 MUST NOT 执行契约未定义的节点类型。

#### Scenario: 从 entry 顺序遍历到终止

- **WHEN** 加载一个 entry 为 `n1`、各节点通过 `next` 串联到终止的技能包
- **THEN** 解释器 SHALL 按 `next` 链路顺序执行每个节点直至到达终止节点

#### Scenario: 交互原语经行为合成执行

- **WHEN** 执行 `click` 或 `type` 节点
- **THEN** 解释器 SHALL 经 `BehaviorSynthesizer` 接口驱动该动作，而不是直接发出瞬时输入

#### Scenario: 遇到未知节点类型报错

- **WHEN** `action_graph` 含契约未定义的节点 `type`
- **THEN** 解释器 MUST 返回错误并中止，不得跳过或猜测执行

### Requirement: 控制流 loop 与 branch

回放解释器 SHALL 支持 `loop` 与 `branch` 控制流。`loop` MUST 按 `over` 定位到的列表迭代（受 `limit` 约束），把每次迭代项绑定到 `as` 声明的变量，从 `body_entry` 执行子图，并把结果 `collect_into` 指定的输出集合。`branch` MUST 依 `cond` 求值选择 `then` 或 `else` 分支。控制流求值 MUST 是确定性的、不含 LLM。

#### Scenario: loop 遍历列表并收集输出

- **WHEN** `loop` 节点的 `over` 定位到 8 个列表项、`limit` 为 `${inputs.topN}=10`
- **THEN** 解释器 SHALL 对 8 个项依次执行 `body_entry` 子图，把每次迭代项绑定到 `as` 变量，并将结果累积到 `collect_into` 集合

#### Scenario: loop 受 limit 截断

- **WHEN** `over` 定位到 50 个项、`limit` 为 10
- **THEN** 解释器 SHALL 只迭代前 10 个项

#### Scenario: branch 依条件走 then 分支

- **WHEN** `branch` 节点的 `cond` 求值为真
- **THEN** 解释器 SHALL 执行 `then` 分支且不执行 `else` 分支

### Requirement: 定位器有序束尝试

对每个交互与抽取节点，回放解释器 SHALL 按 `target_locators` 的 `rank` 从高到低依次尝试定位；命中即用并停止尝试。全部定位器 miss 时 MUST 触发该节点断言/自愈流程，不得静默跳过。

#### Scenario: 高 rank 定位器命中即用

- **WHEN** 节点有 rank 0.9 的 `ax` 与 rank 0.6 的 `css` 定位器，且 `ax` 命中
- **THEN** 解释器 SHALL 使用 `ax` 定位结果并不再尝试 `css`

#### Scenario: 高 rank miss 后回退低 rank

- **WHEN** rank 0.9 的定位器 miss、rank 0.6 的定位器命中
- **THEN** 解释器 SHALL 回退使用命中的定位器继续执行

#### Scenario: 全部定位器 miss 触发失败流程

- **WHEN** 节点全部 `target_locators` 均 miss
- **THEN** 解释器 MUST 触发该节点的断言失败流程（依 `on_fail` 分流），不得静默跳过

### Requirement: 抽取与输出汇总

回放解释器 SHALL 按 `extract` 节点的字段级 schema（locator/type/regex/attr/scope）抽取值并累积。向 BrowserNode 发起抽取时，解释器 MUST 将技能包字段 schema 确定性投影为与探索路径一致的 extraction DSL v1：根节点包含 `version: "1"` 与 `type: "object"`，字段 `attr` 映射为 `attribute`，`int`/`bool` 映射为 DSL 的 `integer`/`boolean`，locator scope 与字段 locator 按受限 CSS 语义合成；不得依赖 fake BrowserNode 忽略 schema 校验。回放结束后 MUST 按技能包顶层 `io.output_schema` 汇总结构化产出，保证跨探索/回放结果结构一致。

#### Scenario: 按字段 schema 抽取并转换类型

- **WHEN** `extract` 字段声明 `type: number` 且带 `regex`
- **THEN** 解释器 SHALL 用 regex 提取后按声明类型转换，写入该字段

#### Scenario: 回放发送 extraction DSL v1

- **WHEN** 技能包 extract 字段含 CSS locator、`attr`、type alias 或 locator scope
- **THEN** BrowserNode 收到的 schema SHALL 含 `version: "1"`、`type: "object"` 与受限 DSL 字段，并使用 `attribute`、规范化类型和确定性 scope，不出现旧 `attr` key

#### Scenario: 输出按顶层 schema 汇总

- **WHEN** 回放遍历完成
- **THEN** 解释器 SHALL 按 `io.output_schema` 结构组装产出，结构与探索期一致

### Requirement: 断言校验与失败分流

回放解释器 SHALL 在节点动作后执行其 `assertions`，按 `skill-package` 契约的断言 kind 判定。断言失败时 MUST 依断言 `on_fail` 分流：`fail` 立即中止回放并报错；`skip` 跳过该节点继续；`heal` 交给自愈挂载点（见"自愈挂载点接口"）。

#### Scenario: 断言通过继续遍历

- **WHEN** 节点动作后其断言全部通过
- **THEN** 解释器 SHALL 继续遍历 `next` 节点

#### Scenario: on_fail=fail 中止回放

- **WHEN** 断言失败且其 `on_fail` 为 `fail`
- **THEN** 解释器 MUST 立即中止回放并返回包含失败节点与断言的结构化错误

#### Scenario: on_fail=skip 跳过继续

- **WHEN** 断言失败且其 `on_fail` 为 `skip`
- **THEN** 解释器 SHALL 跳过该节点结果继续后续遍历

### Requirement: 自愈挂载点接口

回放解释器 SHALL 暴露 `SelfHealHook` 挂载点：当断言 `on_fail=heal` 或定位全部 miss 时，把失败步的意图、定位器束与可用多模态上下文传给已注册的 healer，并接回修复后的定位器/判据以重试该步。本变更 MUST NOT 实现 L1/L2/L3 自愈逻辑（属 `self-heal-tiered`）。未注册 healer 时 `heal` 行为 MUST 退化为 `fail`（守 I-6：底座无 Agent 仍能完成确定性部分且不静默吞错）。

#### Scenario: 已注册 healer 时移交失败上下文

- **WHEN** 断言 `on_fail=heal` 失败且已注册 `SelfHealHook`
- **THEN** 解释器 SHALL 把失败步意图与上下文传给 hook，并按其返回的修复结果重试该步

#### Scenario: 未注册 healer 时退化为 fail

- **WHEN** 断言 `on_fail=heal` 失败但未注册任何 `SelfHealHook`
- **THEN** 解释器 MUST 以失败中止（等价 `fail`），不得静默跳过或空转

### Requirement: 回放期时序重采样（非复刻）

交互原语的轨迹与时序 MUST 在每次回放时经 `BehaviorSynthesizer` 接口重新采样，不得复刻探索期记录的固定轨迹/时序（守 I-2）。技能包 MUST NOT 提供、解释器 MUST NOT 消费任何逐帧轨迹或固定时序数据；仅 `behavior_hint`（如 importance）可作为采样参数输入。本变更提供满足该不变量的最小占位实现。

#### Scenario: 两次回放的时序不同

- **WHEN** 对同一技能包同一输入连续回放两次
- **THEN** 两次交互动作的采样时序 MUST 不是逐帧复刻的相同固定序列（体现重采样）

#### Scenario: 拒绝消费固定轨迹字段

- **WHEN** 技能包节点意外携带逐帧轨迹/固定时序字段
- **THEN** 解释器 MUST NOT 按其复刻执行（该字段违反 `skill-package` 契约，应被拒绝或忽略并报告）

### Requirement: token_cost 计量与零断言

回放解释器 SHALL 在整个回放过程记录 `token_cost`，回放路径 MUST NOT 发起任何 LLM / Cognition Port 调用。回放完成后解释器 MUST 提供可断言 `token_cost == 0` 的机制（守 I-4）。若回放路径检测到任何 LLM 调用，`token_cost` MUST 反映之，从而使零断言失败并暴露违规。

#### Scenario: 纯确定性回放 token_cost 为 0

- **WHEN** 一次不触发自愈的确定性回放完成
- **THEN** `token_cost` MUST 等于 0，且零断言 MUST 通过

#### Scenario: 回放路径隔离 LLM 调用

- **WHEN** 回放遍历执行任意节点
- **THEN** 解释器 MUST NOT 调用 Cognition Port 或任何 LLM，`token_cost` 保持为 0

### Requirement: 回放节点等待语义动作完成与后置条件
解释器 MUST 通过共享 SemanticActionExecutor 执行动作节点，并按节点声明等待 stable/asserted 终态；input injected/input complete 不得推进 action_graph。stale/ref/action/postcondition failure MUST 以明确 failure class 进入既有 on_fail/self-heal hook，禁止解释器自动重复非幂等输入。

#### Scenario: 断言通过后才推进
- **WHEN** click 节点声明 element-visible postcondition
- **THEN** 解释器仅在 ActionOutcome.asserted 后进入下一节点；输入完成但断言失败则进入既有失败分流

#### Scenario: 响应未知不自动重复点击
- **WHEN** driver 返回 side_effect unknown 或导航超时
- **THEN** 解释器记录 outcome 并停止/升级，不以新 action_id 自动重放该点击

### Requirement: Select 与 Scroll 节点保留完整语义参数
解释器 MUST 把技能节点中的 select value/label/index 和 scroll direction/distance/unit/container/scroll_into_view 原样绑定为 ActionIntent；禁止把 select 简化为普通 click 或把 scroll 固定为常量距离。

#### Scenario: 换参回放选择正确 option
- **WHEN** 技能输入绑定到 select option value
- **THEN** ActionIntent 使用绑定后的真实 value，driver 验证 selected value 和 change event 后节点才成功
