# crystallizer Specification

## Purpose
TBD - created by archiving change explore-record-crystallize. Update Purpose after archive.
## Requirements
### Requirement: 确定性四步结晶流水线
Crystallizer SHALL 把一条录制轨迹经四步流水线结晶为技能包：① 去噪、② 参数化、③ 定位器生成、④ 断言与抽取固化。四步的默认路径 SHALL 完全确定性——给定同一录制轨迹，多次结晶产出等价的技能包（字段与结构一致，不依赖随机性或 LLM）。流水线 SHALL 按此固定顺序执行，后一步以前一步产物为输入。

#### Scenario: 相同输入产出等价技能包
- **WHEN** 对同一条录制轨迹执行两次结晶（均不启用 Cognition Port 辅助）
- **THEN** 两次产出的技能包在动作图结构、变量 schema、定位器集合与断言集合上等价

#### Scenario: 四步按序执行
- **WHEN** 结晶一条录制轨迹
- **THEN** 依次经过去噪→参数化→定位器生成→断言固化，且定位器生成只作用于去噪后保留的节点

### Requirement: ① 去噪回溯最短成功路径
去噪步骤 SHALL 基于录制轨迹中 Agent 标记的步级成功/失败信息，回溯出通向目标达成的最短成功路径，剔除试错、回退与无效试探步骤，并合并等价的相邻步骤。去噪 SHALL 保留所有对最终产出有贡献的抽取步与其依赖的前置动作。

#### Scenario: 剔除试错与回退
- **WHEN** 录制轨迹包含一次误点后回退再重做的片段
- **THEN** 去噪后的动作图只保留成功路径上的有效步，误点与回退步被剔除

#### Scenario: 保留抽取依赖链
- **WHEN** 某抽取步依赖前置的导航与搜索步
- **THEN** 去噪 SHALL 保留该抽取步及其全部前置依赖步

### Requirement: ② 参数化与机密占位（I-5）
参数化步骤 SHALL 依据 Recorder 的输入来源标注，把"来自意图参数"的输入提升为 `${inputs.*}` 变量并产出变量 schema（名称/类型/是否必填/默认值），把"来自上一步抽取"的输入表达为步间数据流引用（`${steps.<id>.out.*}`）；机密类输入 SHALL 固化为 `%vault:...%` 占位。产出的技能包中 SHALL NOT 出现任何明文机密。

#### Scenario: 意图参数提升为输入变量
- **WHEN** 某步输入被标注为来自意图的可变关键词
- **THEN** 参数化把该输入替换为 `${inputs.query}` 并在变量 schema 中登记 `query`

#### Scenario: 机密固化为 vault 占位
- **WHEN** 某步输入被标注为机密来源
- **THEN** 技能包 `io.secrets` 中以 `%vault:...%` 占位引用，动作图对应位置引用该占位，全包无明文机密

### Requirement: ③ 每交互节点生成 ≥2 种定位器并按韧性排序
定位器生成步骤 SHALL 为每个交互节点从录制的定位器候选中固化至少 2 种不同 kind 的定位器，并按韧性梯度（`ax` ≥ `attr` > `css`/`xpath` > `visual`/`text`）初始化 `rank`。当某节点录制期被标记 `insufficient_locators` 且确定性手段无法补足 2 种时，Crystallizer SHALL 把该节点标记为需在影子回放前补采，不得静默产出不足定位器的节点。

#### Scenario: 交互节点固化多定位器且排序
- **WHEN** 结晶一个含 ax 与 css 候选的 click 节点
- **THEN** 该节点 `target_locators` 至少含 2 项，且 ax 的 `rank` 高于 css

#### Scenario: 定位器不足节点被标记
- **WHEN** 某交互节点候选定位器不足 2 种且无法确定性补足
- **THEN** Crystallizer 标记该节点为定位器不足，供发布门禁拦截，而非产出脆弱节点

### Requirement: ④ 断言与抽取固化
断言固化步骤 SHALL 把每个节点的断言候选写为可执行断言（`kind`/`expr`），交互节点默认 `on_fail=heal`；抽取节点 SHALL 固化字段级定位/类型/正则与顶层输出 schema，使产出结构跨探索/回放一致。每个交互节点 SHALL 至少固化一条断言。

#### Scenario: 交互节点固化 heal 断言
- **WHEN** 结晶一个提交搜索的 click 节点，其断言候选为"结果列表出现"
- **THEN** 该节点固化 `element_appears` 断言且 `on_fail=heal`

#### Scenario: 抽取节点固化输出 schema
- **WHEN** 结晶一个抽取商品字段的 extract 节点
- **THEN** 固化字段级定位/类型/正则，并汇总为技能包顶层 `output_schema`

### Requirement: 结晶无 Agent 亦可完成，Cognition Port 仅可选（I-6）
Crystallizer 的四步 SHALL 在未配置任何 Cognition Port Agent 驱动时完整完成并产出合法 draft 技能包；确定性默认策略（如基于意图/字段名的朴素参数命名、基于断言候选的默认判据）SHALL 覆盖全部四步。仅在去噪歧义判断、参数命名优化、断言补全等模糊处，Crystallizer MAY 经 Cognition Port 的 `AssistCrystallize` 请 Agent 辅助；辅助失败、超预算或未配置驱动时 SHALL 回退确定性默认策略而不使结晶失败。任何经 Cognition Port 的调用 SHALL 经计量审计（I-4）。

#### Scenario: 无 Agent 驱动完成结晶
- **WHEN** 未配置任何 Agent 驱动，对一条完整录制轨迹执行结晶
- **THEN** 四步全部完成并产出合法 draft 技能包，参数采用确定性默认命名

#### Scenario: 辅助失败回退默认策略
- **WHEN** 启用 `AssistCrystallize` 辅助命名但 Agent 调用超预算或失败
- **THEN** Crystallizer 回退到确定性默认命名并成功产出技能包，不因辅助失败而中止

#### Scenario: 辅助调用被计量
- **WHEN** 结晶期发生一次 `AssistCrystallize` Cognition Port 调用
- **THEN** 该调用的模型、token 用量与耗时被记录进审计

### Requirement: 产出符合 skill-package schema 的 draft 技能包
Crystallizer 的最终产物 SHALL 是 `status=draft` 的技能包，其结构完全遵循 `skill-package` capability 定义的分层（manifest/io/action_graph/provenance），并 SHALL 在写入注册表前通过 `skill-package` 的 validator 校验（含 I-2/I-5 的否定式校验）。校验不通过时 SHALL 返回结构化错误而非写入非法包。Crystallizer SHALL NOT 自定义技能包格式或绕过该 validator。

#### Scenario: draft 包通过 validator 后入库
- **WHEN** 结晶产出一个 draft 技能包
- **THEN** 该包先经 `skill-package` validator 校验通过，再以 `status=draft` 写入注册表

#### Scenario: 非法包被拒绝
- **WHEN** 结晶产物含时序字段或明文机密（违反 I-2/I-5）
- **THEN** validator 拒绝该包，Crystallizer 返回结构化校验错误，不写入注册表

### Requirement: 结晶产物不含时序/轨迹（I-2）
Crystallizer 产出的技能包 `action_graph` SHALL 只描述"做什么"（语义动作、定位器、断言、变量），不得包含任何鼠标轨迹、时序、节奏或行为采样数据。即使录制期误采集到此类数据，结晶 SHALL NOT 将其写入产物。

#### Scenario: 动作图无时序字段
- **WHEN** 审查结晶产出的 `action_graph` 全部节点
- **THEN** 不存在轨迹点、时间戳、按键节奏、停顿等时序字段

