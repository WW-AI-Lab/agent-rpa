# parameter-template Specification

## Purpose
TBD - created by archiving change batch-parameter-template. Update Purpose after archive.
## Requirements
### Requirement: 模板列派生（io.inputs 唯一来源）

`parameter-template` SHALL 从技能包 `io` 变量层派生模板列定义：每个 `io.inputs` 条目产生一列，列名 MUST 等于变量名（稳定键，与技能包逐字一致）；列规则（类型/必填/默认值/取值范围/枚举）MUST 从 `InputSpec{type, required, default, desc}` 派生，类型集合 MUST 与 `skill-package` 契约的 `string | int | number | bool | array | object` 单源一致，MUST NOT 另立类型体系。模板生成 MUST 以 `skill-registry` 中该技能的 `published` 版本为准（经既有读接口解析）；技能不存在、无 `published` 版本或仅有 `deprecated` 版本时 MUST 拒绝生成并返回结构化错误。`output_schema` MUST NOT 产生输入列（它是结果汇聚的统一 schema 来源，见 `batch-execution`）。

#### Scenario: 从 io.inputs 派生列定义

- **WHEN** 对 `io.inputs` 声明 `query:{type:"string",required:true}` 与 `topN:{type:"int",required:false,default:10}` 的 published 技能生成模板
- **THEN** 模板恰好含 `query` 与 `topN` 两个输入列，列规则分别为 `string(required)` 与 `int(default=10)`，列名与变量名逐字一致

#### Scenario: 无 published 版本拒绝生成

- **WHEN** 对一个仅有 `draft` 或 `deprecated` 版本的技能请求生成模板
- **THEN** 生成被拒绝并返回结构化错误（指明技能状态），不产生任何模板文件

#### Scenario: output_schema 不产生输入列

- **WHEN** 技能 `output_schema` 声明 `items` 输出结构
- **THEN** 生成的模板输入列中不出现 `items` 或任何 `output_schema` 派生列

### Requirement: CSV 模板生成

`parameter-template` SHALL 生成 CSV 格式模板（蓝图 11 §2）：第一行为表头行（列名）；第二行为以 `#` 开头的规则注释行，逐列标注类型、必填/可选、默认值、取值范围/枚举（导入时 MUST 被忽略）；随后为示例数据行——以结晶期探索输入预填（技能文档可提供时），并补充若干从列规则合成的样例，供用户删改。示例行 MUST 能通过本能力自身的导入校验（模板自洽）。生成过程 MUST 是纯确定性的本地计算，MUST NOT 发起任何 LLM/Cognition Port 调用（I-4）。

#### Scenario: 生成表头、规则注释与示例行

- **WHEN** 对示例技能（`query:string 必填`、`topN:int 默认 10`）生成 CSV 模板
- **THEN** 模板第一行为 `query,topN`，第二行为 `#` 开头的规则注释（含 `string(required)` 与 `int(default=10)` 语义），随后含至少一行示例数据

#### Scenario: 示例行通过自身导入校验

- **WHEN** 把刚生成的模板（未修改示例行）回传导入
- **THEN** 全部示例行通过逐行校验，无校验错误

### Requirement: XLSX 模板生成与 _schema 元数据

`parameter-template` SHALL 生成 XLSX 格式模板，在 CSV 语义（表头/规则注释行/示例行）之上叠加：枚举列的下拉数据校验、数值列的范围数据校验、列级注释（规则的悬浮说明）；并 MUST 写入一张隐藏的 `_schema` 元数据 sheet，至少含：逐列 schema（名称/类型/必填/默认/范围/枚举）、`skill_ref`、生成时依据的技能 `version`、模板指纹（列 schema 的确定性摘要）。导入 XLSX 时 MUST 优先读取 `_schema` 做精确解析与漂移检测。

#### Scenario: 枚举与范围落为数据校验

- **WHEN** 某输入列规则含枚举取值集合、另一数值列含范围约束，生成 XLSX 模板
- **THEN** 枚举列带下拉数据校验（选项等于枚举集合）、数值列带范围数据校验，非法值在表格软件中即时可见

#### Scenario: _schema sheet 隐藏且含指纹

- **WHEN** 生成任一 XLSX 模板
- **THEN** 工作簿含一张隐藏的 `_schema` sheet，其中记录逐列 schema、`skill_ref`、`version` 与模板指纹，用户正常填表视图不可见该 sheet

### Requirement: 机密不进模板（I-5 身份别名列）

技能 `io.secrets` 非空（含任何 `%vault:...%` 引用）时，模板 MUST NOT 包含任何机密列——不得出现要求用户填写密码/token/凭据明文的列。模板 MUST 以一列身份别名列 `_identity` 替代：取值为指向 Vault 中身份/凭据资产的别名（如 Vault key 名），MUST NOT 是机密明文。模板生成 MUST NOT 解引用任何 `%vault:...%` 占位；模板全文（含规则注释、示例行、`_schema`、列注释）MUST NOT 出现任何机密明文，机密仅允许以 `%vault:...%` 占位或别名形态出现。`io.secrets` 为空的技能 MUST NOT 生成 `_identity` 列（该列为可选身份指定时另行显式请求，缺省不出现）。

#### Scenario: 含机密技能生成身份别名列

- **WHEN** 对 `io.secrets` 含 `%vault:ecom-x.login%` 的技能生成模板
- **THEN** 模板不含任何密码/凭据明文列，含一列 `_identity`（规则注释说明其取值为 Vault 身份别名），全文无解引用后的明文

#### Scenario: 模板全文机密否定用例

- **WHEN** 对含机密的技能生成 CSV 与 XLSX 模板并扫描全部产出内容（表头/注释/示例/`_schema`/列注释）
- **THEN** 不出现任何机密明文与疑似凭据特征串，机密仅以 `%vault:...%` 占位或别名形态出现

#### Scenario: 无机密技能不生成 _identity 列

- **WHEN** 对 `io.secrets` 为空的技能生成模板
- **THEN** 模板列恰为 `io.inputs` 派生列，不含 `_identity`

### Requirement: 导入解析与模板漂移检测

`parameter-template` SHALL 解析回传的 CSV/XLSX 文件：MUST 忽略以 `#` 开头的规则注释行；XLSX 存在 `_schema` sheet 时 MUST 依其做精确解析（列序/类型以 `_schema` 为准）；无 `_schema`（CSV 或被剥离）时 MUST 按表头行与当前技能 `io.inputs` 对照解析。解析 MUST 做漂移检测：模板指纹或列集合与当前 `published` 版本的 `io.inputs` 不兼容（列缺失/类型变化/新增必填列）时，MUST 返回结构化"模板过期"错误（指明差异），提示重新生成模板，MUST NOT 以旧列语义静默执行。未知列（既非 `io.inputs` 派生、亦非保留列）MUST 报错而非静默丢弃。

#### Scenario: 忽略注释行并按 _schema 解析

- **WHEN** 导入一个含 `#` 规则注释行与隐藏 `_schema` sheet 的已填 XLSX
- **THEN** 注释行不产生数据行，各列按 `_schema` 声明的类型解析

#### Scenario: 模板过期被检测

- **WHEN** 导入的模板基于技能 v1 生成，而当前 published 版本已新增一个必填输入
- **THEN** 解析返回结构化"模板过期"错误并指明缺失的必填列，不产生任何可入队的行

#### Scenario: 未知列报错

- **WHEN** 导入文件含一个 `io.inputs` 未声明且非保留列的表头 `foo`
- **THEN** 解析报结构化错误指明未知列 `foo`，不静默丢弃该列数据

### Requirement: 逐行严格校验与规范化

`parameter-template` SHALL 对解析出的每一数据行做严格校验：类型（依列 schema）、必填非空、取值范围、枚举成员。不合法的行 MUST 被标记（行号+列+原因）且 MUST NOT 进入批量执行；合法行 MUST 被规范化——去首尾空格、按声明类型转换、可选列空值以 `default` 填充。校验 MUST 一次运行聚合报告全部行的全部错误（不在首错即停）。校验与规范化 MUST 是纯确定性本地计算，零 LLM/Cognition 调用（I-4）。

#### Scenario: 类型错误行被标记

- **WHEN** 某行 `topN` 列值为 `"abc"`（声明类型 `int`）
- **THEN** 该行被标记校验失败（行号、列 `topN`、类型错误原因），不进入批量执行

#### Scenario: 缺必填行被标记

- **WHEN** 某行 `query` 列为空（声明 `required: true`）
- **THEN** 该行被标记缺必填错误，不进入批量执行

#### Scenario: 可选列空值填充默认值

- **WHEN** 某合法行 `topN` 列为空（声明 `default: 10`）
- **THEN** 规范化后该行 `topN` 绑定为 `10`

#### Scenario: 多行多列错误一次聚合

- **WHEN** 导入文件第 3 行类型错、第 7 行缺必填、第 9 行枚举外
- **THEN** 单次校验返回三条错误（各含行号/列/原因），合法行不受影响

### Requirement: 逐行错误报告与增量重传

校验产生的逐行错误 MUST 汇成可下载的错误报告：每条含行号、列名、原因与该行原始内容，格式与模板同构（用户修正后可直接基于报告文件重传）。`parameter-template` SHALL 支持增量重传：用户修正错误行后再次导入，修正行 MUST 可合并进原批次（按行标识对齐），已通过校验的行 MUST NOT 要求重新提交。错误报告出口 MUST 脱敏（不含任何机密明文，I-5）。

#### Scenario: 错误报告可下载且可修正重传

- **WHEN** 一次导入产生 3 个错误行，用户下载错误报告、修正后重传该报告文件
- **THEN** 报告含 3 行的行号/列/原因/原始内容；重传后 3 行通过校验并合并进原批次，原有合法行无需重传

#### Scenario: 错误报告脱敏

- **WHEN** 错误行的某列值含疑似凭据内容
- **THEN** 错误报告出口对该值脱敏，不出现机密明文

### Requirement: 业务键去重

`parameter-template` SHALL 支持指定一列或多列组合为业务键（可选）：同一批次内业务键重复的行，MUST 只保留首个、其余标记 `skipped`（去重原因入行状态，结果汇聚可见）；业务键 MUST 随行透传给批量执行的工作项（供 `orchestrator` Work Queue 的业务键幂等去重消费，跨批次防重复副作用）。未指定业务键时 MUST NOT 隐式去重。

#### Scenario: 同批重复业务键标记 skipped

- **WHEN** 指定 `query` 列为业务键且导入文件中两行 `query` 值相同
- **THEN** 首行进入批量执行，第二行标记 `skipped`（原因为业务键重复），不入队

#### Scenario: 业务键透传工作项

- **WHEN** 指定业务键的批次入队
- **THEN** 每个工作项携带其行的业务键值，供 Work Queue 幂等去重消费

#### Scenario: 未指定业务键不隐式去重

- **WHEN** 未指定业务键且导入文件含两行完全相同的数据
- **THEN** 两行都进入批量执行，不发生隐式去重

### Requirement: dry-run 放量门槛

`parameter-template` SHALL 支持 dry-run（蓝图 11 §3）：批次可声明先执行前 1–3 行（可配行数，默认保守取小）验证技能仍有效，其余行暂不下发；dry-run 行全部成功后才放开全量执行。dry-run 行失败（含触发自愈仍失败）时 MUST NOT 自动放量——批次停在 dry-run 阶段并产出失败报告，等待用户处置（修正后重试或放弃）。dry-run 行本身是正常批量行（0 Token 正常路径、结果计入汇聚），MUST NOT 重复执行。

#### Scenario: dry-run 通过后放量

- **WHEN** 100 行批次声明 dry-run 3 行且 3 行全部成功
- **THEN** 其余 97 行放开下发执行，已执行的 3 行结果计入汇聚、不重复执行

#### Scenario: dry-run 失败不放量

- **WHEN** dry-run 行中有 1 行最终失败
- **THEN** 批次停在 dry-run 阶段、其余行不下发，产出失败报告供用户处置

### Requirement: 模板与导入全程零认知调用（I-4/I-6）

模板生成、导入解析、逐行校验、规范化、去重与错误报告 MUST 全程零 LLM 调用、零 Cognition Port 调用（I-4），MUST NOT 以任何 Agent 驱动在场为前提（I-6）：`cognition.adapters` 为空且无任何 LLM 密钥时，上述全部功能 MUST 完整可用、不产生任何外部依赖错误。

#### Scenario: 生成与导入零 LLM 调用

- **WHEN** 完成一次模板生成与一次含错误行的导入校验
- **THEN** 全程 LLM/Cognition Port 调用次数为 0

#### Scenario: 无 Agent 驱动时功能完整

- **WHEN** `cognition.adapters` 为空且无任何 LLM 密钥的环境中执行模板生成→导入→校验→错误报告全流程
- **THEN** 全部功能照常完成，进程不报外部依赖错误
