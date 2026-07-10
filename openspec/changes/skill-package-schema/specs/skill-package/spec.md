# skill-package Specification

技能包格式契约：分层结构、动作节点原语、多模态定位器、断言、变量与数据流的 JSON Schema 定义与校验器。对应蓝图 07（技能包规范）、02 §6（变量模型），并机器强制不变量 I-2/I-5。

## ADDED Requirements

### Requirement: 技能包分层结构
技能包 MUST 是一个 JSON 文档，且顶层 MUST 恰好包含四个分层：`manifest`（发现/描述/版本/信任）、`io`（输入/机密引用/输出 schema）、`action_graph`（语义动作图）、`provenance`（溯源）。校验器 MUST 拒绝缺失任一分层或包含未知顶层字段的包。

#### Scenario: 完整分层通过结构校验
- **WHEN** 一个包含 `manifest`、`io`、`action_graph`、`provenance` 四个顶层字段且各层符合 schema 的技能包提交校验
- **THEN** 校验器返回通过

#### Scenario: 缺失分层被拒绝
- **WHEN** 技能包缺少 `io` 层（或任一其他顶层分层）
- **THEN** 校验器返回失败，错误信息指明缺失的分层名

#### Scenario: 未知顶层字段被拒绝
- **WHEN** 技能包顶层出现 schema 未定义的字段（如 `trajectory`）
- **THEN** 校验器返回失败并指明未知字段路径

### Requirement: manifest 清单字段
`manifest` MUST 包含 `skill_ref`（格式 `<name>@<site>`）、`version`（semver `MAJOR.MINOR.PATCH`）、`site`、`name`、`description`、`when_to_use`、`status`；`status` MUST 限定为枚举 `draft | trialing | published | deprecated`。`manifest` SHALL 支持可选字段 `trust_score`（0–1 浮点）、`default_tier`（`T0|T1|T2|T3`）、`default_identity_policy`（`sticky|rotate`）。

#### Scenario: 合法 manifest 通过校验
- **WHEN** manifest 含 `skill_ref: "search-and-compare@ecom-x"`、`version: "1.0.1"`、`status: "published"` 及其余必填字段
- **THEN** 校验器返回通过

#### Scenario: 非法 status 枚举被拒绝
- **WHEN** manifest 的 `status` 为 `"active"`（不在枚举内）
- **THEN** 校验器返回失败并列出合法枚举值

#### Scenario: 非法 semver 被拒绝
- **WHEN** manifest 的 `version` 为 `"v1.0"` 或 `"1.0"`
- **THEN** 校验器返回失败，指明 `version` 必须符合 `MAJOR.MINOR.PATCH`

### Requirement: io 变量层
`io` MUST 包含 `inputs`（映射：变量名 → `{type, required, default?, desc?}`，`type` 限定为 `string|int|number|bool|array|object`）、`secrets`（数组，元素 MUST 匹配 `%vault:<path>%` 占位格式）、`output_schema`（结构化输出契约）。输入变量声明 `required: false` 时 SHALL 允许 `default`；`required: true` 时 MUST 无 `default`。

#### Scenario: 合法 io 层通过校验
- **WHEN** `io.inputs` 声明 `query:{type:"string",required:true}` 与 `topN:{type:"int",required:false,default:10}`，`io.secrets` 为 `[]`，`output_schema` 非空
- **THEN** 校验器返回通过

#### Scenario: secrets 元素格式非法被拒绝
- **WHEN** `io.secrets` 含元素 `"ecom-x.login"`（缺 `%vault:...%` 包裹）
- **THEN** 校验器返回失败，指明 secrets 元素必须为 `%vault:<path>%` 占位格式

#### Scenario: 必填输入携带 default 被拒绝
- **WHEN** 某输入变量同时声明 `required: true` 与 `default` 值
- **THEN** 校验器返回失败

### Requirement: action_graph 动作图与节点类型
`action_graph` MUST 包含 `entry`（入口节点 id）与 `nodes`（节点 id → 节点定义映射）。节点 `type` MUST 限定为枚举 `navigate | click | type | select | scroll | wait | extract | assert | loop | branch | http | human`。每个节点 MUST 含 `intent`（语义意图描述）；交互类节点（`click|type|select|scroll`）MUST 含 `target_locators`；顺序节点 MUST 通过 `next` 指向后继节点 id 或终止标记。语义校验器 MUST 验证：`entry` 存在于 `nodes`、所有 `next`/`body_entry`/`then`/`else` 引用可解析、图中所有节点从 `entry` 可达。

#### Scenario: 合法动作图通过校验
- **WHEN** 动作图 `entry: "n1"`，节点 n1(navigate)→n2(type)→n3(click)→n4(loop{body: n5(extract)})，全部引用可解析
- **THEN** 校验器返回通过

#### Scenario: 未知节点类型被拒绝
- **WHEN** 某节点 `type` 为 `"drag"`（不在原语枚举内）
- **THEN** 校验器返回失败并指明节点 id 与非法 type

#### Scenario: 悬空节点引用被拒绝
- **WHEN** 某节点 `next` 指向不存在的节点 id `"n99"`
- **THEN** 语义校验返回失败，指明引用来源节点与悬空目标

#### Scenario: 不可达节点被拒绝
- **WHEN** `nodes` 中存在从 `entry` 出发沿 `next/body_entry/then/else` 均不可达的节点
- **THEN** 语义校验返回失败并列出不可达节点 id

### Requirement: loop 与 branch 控制流
`loop` 节点 MUST 包含 `over`（迭代来源定位器，支持 `limit`，limit 可为常量或 `${...}` 变量）、`as`（迭代变量名）、`body_entry`（循环体入口节点 id）；SHALL 支持可选 `collect_into`（结果累积目标，如 `output.items`）。`branch` 节点 MUST 包含 `cond`（条件表达式）与 `then`（节点 id），SHALL 支持可选 `else`。循环体内节点 SHALL 可通过 `scope: "${<as>}"` 相对迭代项定位。

#### Scenario: 合法 loop 节点通过校验
- **WHEN** loop 节点声明 `over:{kind:"ax",value:"role=listitem",limit:"${inputs.topN}"}`、`as:"card"`、`body_entry:"n5"`、`collect_into:"output.items"`，且 n5 存在
- **THEN** 校验器返回通过

#### Scenario: loop 缺失 body_entry 被拒绝
- **WHEN** loop 节点未声明 `body_entry`
- **THEN** 校验器返回失败

#### Scenario: 合法 branch 节点通过校验
- **WHEN** branch 节点声明 `cond` 与 `then`（引用存在的节点），未声明 `else`
- **THEN** 校验器返回通过

### Requirement: 多模态定位器束
定位器 MUST 包含 `kind`（枚举 `ax | css | xpath | attr | visual | text`）、`value`（非空表达式）、`rank`（0–1 浮点，回放优先级）；SHALL 支持可选 `scope`（相对容器定位）。交互类节点（`click|type|select|scroll`）的 `target_locators` MUST 为有序数组且 MUST 含 ≥2 个不同 `kind` 的定位器（支撑自愈与韧性排序）。

#### Scenario: 双定位器交互节点通过校验
- **WHEN** click 节点携带 `[{kind:"ax",value:"role=button,name~=搜索",rank:0.9},{kind:"css",value:"button[type=submit]",rank:0.5}]`
- **THEN** 校验器返回通过

#### Scenario: 单一定位器交互节点被拒绝
- **WHEN** type 节点的 `target_locators` 仅含 1 个定位器
- **THEN** 校验器返回失败，指明该节点需要 ≥2 个不同 kind 的定位器

#### Scenario: rank 越界被拒绝
- **WHEN** 某定位器 `rank` 为 `1.5`
- **THEN** 校验器返回失败，指明 rank 必须在 [0,1] 区间

### Requirement: 断言规范
断言 MUST 包含 `kind`（枚举 `url_matches | element_appears | element_visible | value_equals | text_contains | nonempty | count_gte | custom`）与 `expr`（判据表达式，可含 `${...}` 变量）；`on_fail` MUST 限定为 `heal | skip | fail`，且缺省时校验器 SHALL 将其解释为默认值 `heal`（断言是自愈触发器）。每个非控制流动作节点（`navigate|click|type|select|scroll|wait|extract`）MUST 至少携带一个断言（探索期强制生成成功判据）。

#### Scenario: 缺省 on_fail 解释为 heal
- **WHEN** 断言 `{kind:"element_appears",expr:"role=list,name~=结果"}` 未声明 `on_fail`
- **THEN** 校验通过且规范化输出中该断言 `on_fail` 为 `heal`

#### Scenario: 动作节点缺断言被拒绝
- **WHEN** 某 click 节点的 `assertions` 为空数组或缺失
- **THEN** 校验器返回失败，指明该节点必须至少有一个断言

#### Scenario: 非法 on_fail 值被拒绝
- **WHEN** 断言 `on_fail` 为 `"retry"`
- **THEN** 校验器返回失败并列出合法值 `heal | skip | fail`

### Requirement: 变量绑定与步间数据流
技能包内变量引用 MUST 使用统一语法：`${inputs.<name>}`（输入变量）、`${<loop-var>}` 与 `${<loop-var>.<field>}`（loop 迭代项）、`${steps.<node-id>.out.<field>}`（步间数据流：引用某步输出）；机密引用 MUST 使用 `%vault:<path>%`。语义校验器 MUST 验证每个 `${...}` 引用可解析：`inputs.*` 在 `io.inputs` 中声明、loop 变量在所处循环体作用域内、`steps.<id>` 引用存在的节点；MUST 验证每个 `%vault:...%` 引用已在 `io.secrets` 中声明。

#### Scenario: 合法变量绑定通过校验
- **WHEN** type 节点 `args.text` 为 `"${inputs.query}"` 且 `io.inputs` 声明了 `query`
- **THEN** 语义校验返回通过

#### Scenario: 未声明输入引用被拒绝
- **WHEN** 某节点引用 `${inputs.city}` 但 `io.inputs` 未声明 `city`
- **THEN** 语义校验返回失败，指明未声明的变量名与引用位置

#### Scenario: 步间数据流引用通过校验
- **WHEN** 节点 n6 引用 `${steps.n5.out.url}` 且节点 n5 存在并产生输出
- **THEN** 语义校验返回通过

#### Scenario: 未声明的 vault 引用被拒绝
- **WHEN** 某节点 `args.text` 为 `"%vault:ecom-x.login%"` 但 `io.secrets` 未含该引用
- **THEN** 语义校验返回失败，指明机密引用必须先在 `io.secrets` 声明

### Requirement: provenance 溯源
`provenance` MUST 包含 `explored_by`（`{model, at}`：探索模型与 RFC 3339 时间戳）；SHALL 支持可选 `page_fingerprint`（关键容器 AX 子树 hash 映射，用作缓存键/漂移检测）与 `heal_history`（数组，元素含 `at`、`step`、`level`、`change`、`version`，记录自愈回写）。

#### Scenario: 合法 provenance 通过校验
- **WHEN** provenance 含 `explored_by:{model:"fable-5",at:"2026-07-10T13:20:00Z"}` 与一条 heal_history 记录 `{at,step:"n2",level:"L1",change:"promote ax locator above css",version:"1.0.0 -> 1.0.1"}`
- **THEN** 校验器返回通过

#### Scenario: 缺失 explored_by 被拒绝
- **WHEN** provenance 未含 `explored_by`
- **THEN** 校验器返回失败

### Requirement: I-2 守护——技能包不含时序与轨迹
技能包 schema MUST NOT 定义任何执行时序/轨迹类字段（如鼠标轨迹点序列、逐步延时、按键间隔、录制帧）；校验器 MUST 在包的任意层级检测到时序/轨迹类字段名（含但不限于 `trajectory`、`mouse_path`、`delay_ms`、`keystroke_intervals`、`timing`、`recorded_frames`）时拒绝该包。节点 SHALL 仅可通过 `behavior_hint`（如 `importance` 语义档位）给行为合成器留提示，`behavior_hint` MUST NOT 含数值时序参数。

#### Scenario: 含鼠标轨迹字段的包被拒绝
- **WHEN** 某 click 节点携带 `mouse_path: [[10,20],[30,40]]`
- **THEN** 校验器返回失败，错误指明违反 I-2（技能包只存"做什么"）及违规字段路径

#### Scenario: 含逐步延时的包被拒绝
- **WHEN** 某 type 节点携带 `delay_ms: 120` 或 `keystroke_intervals: [80,95,110]`
- **THEN** 校验器返回失败并指明违反 I-2

#### Scenario: 语义化 behavior_hint 通过校验
- **WHEN** 某 click 节点携带 `behavior_hint: {importance: "normal"}`（无数值时序参数）
- **THEN** 校验器返回通过

### Requirement: I-5 守护——机密只以占位符出现
技能包全文中机密 MUST 仅以 `%vault:<path>%` 占位符形式出现。校验器 MUST 扫描包内全部字符串值：出现疑似明文机密模式（如 `password=<value>` 键值、Bearer/API token 特征串、`io.secrets` 之外的裸凭据字段）时 MUST 拒绝该包并指明位置；`%vault:...%` 占位本身 MUST 通过。

#### Scenario: vault 占位符通过校验
- **WHEN** 包内机密仅以 `"%vault:ecom-x.login%"` 形式出现且已在 `io.secrets` 声明
- **THEN** 校验器返回通过

#### Scenario: 明文密码字段被拒绝
- **WHEN** 某 type 节点 `args.text` 为明文 `"P@ssw0rd123"` 且该节点意图/目标匹配凭据输入特征（如 `intent` 或定位器指向 password 输入框）
- **THEN** 校验器返回失败，错误指明违反 I-5 与疑似明文机密的位置

#### Scenario: 疑似 token 特征串被拒绝
- **WHEN** 包内任意字符串值匹配常见 API token/Bearer 凭据特征模式
- **THEN** 校验器返回失败并指明位置

### Requirement: 校验器错误报告
校验器 MUST 一次运行聚合报告全部结构与语义错误（不在首错即停），每条错误 MUST 含：JSON Pointer 风格的字段路径、错误类别（structural | semantic | invariant-i2 | invariant-i5）、人类可读消息。校验器 MUST 提供 Go API（供 crystallizer/registry/interpreter 进程内调用）。

#### Scenario: 多错误一次性聚合报告
- **WHEN** 一个包同时存在"缺失分层"与"悬空节点引用"两处错误
- **THEN** 校验器单次运行返回两条错误，各含字段路径与类别

#### Scenario: 错误类别标注不变量
- **WHEN** 包内含 `mouse_path` 字段
- **THEN** 对应错误的类别为 `invariant-i2`
