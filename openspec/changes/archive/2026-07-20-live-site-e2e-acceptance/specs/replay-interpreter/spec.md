## MODIFIED Requirements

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
