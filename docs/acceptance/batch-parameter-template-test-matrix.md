# batch-parameter-template 测试矩阵

> 对应 OpenSpec change `batch-parameter-template` 任务 7.4。本文先冻结故障模型、边界值、期望行为和证据落点，再由第 8 节及各实现切片逐项自动化。它不是“已全部通过”的验收报告；`待补` 和 `受 gate` 项必须在完成对应测试后才能转为通过。

## 1. 范围与判定口径

- 真理源：`openspec/changes/batch-parameter-template/specs/{parameter-template,batch-execution}/spec.md`、`design.md`、`docs/blueprint/11-batch-execution.md`。
- 数据边界：模板列只来自当前 `published` 技能的 `io.inputs`；`output_schema` 只用于结果列；机密只允许以 `%vault:...%` 占位或 `_identity` 别名出现。
- 执行边界：batch 只经注入端口消费 Work Queue、Run 和 heal 事实，不直连 Cognition、解释器、Vault 解引用或驱动。
- Token 口径：`Run.token_cost` 是回放账目，必须为 0；`HEAL_EVENT.token_cost` 只进入 heal 账目。两者不得混账。
- 状态说明：`已有` 表示已有自动化落点；`待补` 表示实现或测试尚未落地；`受 gate` 表示依赖第 6 节真实装配或 SC10 契约路径。

## 2. 导入破坏矩阵

| ID | 破坏方式 | 格式/前置 | 期望行为 | 自动化落点 | 状态 |
|---|---|---|---|---|---|
| IMP-01 | 删除 `#` 规则注释行 | CSV/XLSX，表头与数据未改 | 正常解析；注释仅用于人读，不是语义锚点 | `internal/batch/import_test.go` 增补“无注释”变体 | 待补 |
| IMP-02 | 保留 `#` 注释行 | CSV/XLSX | 注释不产生数据行，物理行号仍可追溯 | `TestParseImportIgnoresCommentRows` | 已有 |
| IMP-03 | 表头重排 | CSV 或无 `_schema` XLSX | 按稳定列名解析，值不串列 | 导入表头对照用例 | 待补 |
| IMP-04 | 删除可选列 | CSV 或无 `_schema` XLSX | 兼容；校验时按 default 填充，无 default 则空值 | 导入 + `ValidateRows` 联测 | 待补 |
| IMP-05 | 删除必填列 | CSV/XLSX | 返回结构化 `DriftError.MissingRequired`，零可入队行 | `TestParseImportDetectsTemplateDrift` | 已有 |
| IMP-06 | 增加未知列 `foo` | CSV/XLSX | 返回 `UnknownColumnError`，不得静默丢列 | `TestParseImportRejectsUnknownColumn` | 已有 |
| IMP-07 | 将已声明列改名 | CSV/XLSX | 旧名按未知列报错；若同时缺必填列，仍不得产生行 | 未知列/漂移组合用例 | 待补 |
| IMP-08 | 剥离 `_schema` sheet | XLSX | 降级到表头对照；兼容表头继续解析，不宣称仍能检测同名类型漂移 | `TestParseImportXLSXWithoutSchemaDegrades` | 已有 |
| IMP-09 | 篡改 `_schema.fingerprint` | XLSX | 返回结构化“模板过期”，提示重生成 | XLSX 指纹漂移用例 | 待补 |
| IMP-10 | `_schema` 同名列类型变化 | XLSX | 返回 `DriftError.TypeChanged`，不按旧类型执行 | `_schema` 精确漂移用例 | 待补 |
| IMP-11 | `_schema` 枚举/范围变化 | XLSX | 返回 `DriftError.ConstraintChanged` | `_schema` 精确漂移用例 | 待补 |
| IMP-12 | `_schema` marker/JSON 损坏 | XLSX | 明确报格式错误，不静默忽略损坏的元数据 | `ReadSchemaSheet`/导入组合用例 | 待补 |
| IMP-13 | Excel 把前导零字符串改成数值 | XLSX，声明 `string` | 按单元格实际值读回；若原值已被 Excel 破坏则不可恢复，文档提示使用文本格式 | XLSX 改型用例 + 用户提示 | 待补 |
| IMP-14 | Excel 把字符串日期化 | XLSX，声明 `string` | 不猜测恢复原值；报告实际读回值，避免静默改义 | XLSX 改型用例 + 用户提示 | 待补 |
| IMP-15 | 数值单元格改成文本 `abc` | CSV/XLSX，声明 `int/number` | 行级类型错误，其他行继续校验 | `TestValidateRowsTypeError` | 已有 |
| IMP-16 | 尾部空行/空列 | CSV/XLSX | 空行不产生批次行；空表头尾列不成为未知列 | 编解码边界用例 | 待补 |
| IMP-17 | 表头/数据含前后空格 | CSV/XLSX | 表头 trim 后对照；字符串数据 trim 后规范化 | `TestValidateRowsRangeAndTrim` + 导入联测 | 部分已有 |
| IMP-18 | 重试报告携带 `_row_id/_error` | CSV | `_row_id` 用于合并，`_error` 忽略；修正行可增量重传 | `TestErrorReportCorrectAndRetry` | 已有 |

## 3. 逐行校验边界矩阵

| ID | 维度 | 输入边界 | 期望规范化/错误 | 自动化落点 | 状态 |
|---|---|---|---|---|---|
| VAL-01 | `string` | `"  q  "` | 规范化为 `"q"` | `TestValidateRowsRangeAndTrim` | 已有 |
| VAL-02 | `int` | `0`、负数、最大/最小边界、`1.0`、`abc` | 合法十进制转 `int64`；非整数/越界报类型或范围错误 | `TestValidateRowsTypeConversionMatrix` + 范围表驱动 | 部分已有 |
| VAL-03 | `number` | `min`、`max`、边界外、NaN/Inf 文本 | 闭区间边界通过；边界外与非有限数拒绝 | number 范围表驱动 | 待补 |
| VAL-04 | `bool` | `true/false`、大小写、`1/0`、任意文本 | 只接受冻结的 `skillpkg` 转换语义；非法值报错 | 类型转换契约用例 | 部分已有 |
| VAL-05 | `array` | `[]`、合法 JSON、对象/截断 JSON | 仅 JSON array 通过，结构错误或类型不符报错 | `TestValidateRowsTypeConversionMatrix` | 已有 |
| VAL-06 | `object` | `{}`、合法 JSON、array/截断 JSON | 仅 JSON object 通过 | `TestValidateRowsTypeConversionMatrix` | 已有 |
| VAL-07 | 必填 | 缺单元格、空串、纯空格 | 行级“缺必填”错误，不产生可入队绑定 | `TestValidateRowsMissingRequired` | 已有 |
| VAL-08 | 可选无默认 | 空串 | 合法，值为空/缺省，不制造伪值 | 可选空值用例 | 待补 |
| VAL-09 | 可选有默认 | 空串 | 填充 schema default，类型与声明一致 | `TestValidateRowsDefaultFill` | 已有 |
| VAL-10 | 必填 + default | 非法 schema | 应由 `skillpkg`/registry 入库前拒绝，不在 batch 自立规则 | skillpkg 契约测试 | 上游已有 |
| VAL-11 | 范围 | 恰等 min/max | 通过；只在 `< min` 或 `> max` 时报错 | 范围表驱动 | 待补 |
| VAL-12 | 单边范围 | `..max` / `min..` | 仅存在的一侧生效 | 范围表驱动 | 待补 |
| VAL-13 | 枚举 | 精确成员、大小写差异、首尾空格 | trim 后精确成员通过；大小写不隐式折叠 | 枚举表驱动 | 待补 |
| VAL-14 | 错误聚合 | 多行、多列同时错误 | 单次返回全部错误；达到 `MaxRowErrors` 后截断并标记 | `TestValidateRowsAggregatesErrors` + 上限用例 | 部分已有 |
| VAL-15 | 合法/非法混合 | 同一文件部分行失败 | 合法行保留；非法行绝不产出可入队绑定 | 聚合错误用例 | 已有 |

## 4. 预算与自愈边界矩阵

预算判定在“准备发起认知级自愈”前执行。批次级与每 Run 级是两个独立硬上限，实际结果取先触者；L1 永远不消耗 heal token。

| ID | 批次剩余预算 | 每 Run 上限 | 本次需求/用量 | 期望行为 | 自动化落点 | 状态 |
|---|---:|---:|---:|---|---|---|
| BUD-01 | 充足 | 充足 | 仅 L1 | 允许；replay/heal token 均为 0 | budget/aggregate 单测 | 待补 |
| BUD-02 | 0 | 充足 | 需要 L2 | 装配 `DisableCognitive=true`；行 failed/升级人工；零认知请求 | budget 单测 + fake 调用计数 | 待补 |
| BUD-03 | 小于本次最小预算 | 充足 | 需要 L2 | 批次级先触；不发请求，账目不负数 | budget 边界单测 | 待补 |
| BUD-04 | 充足 | 0/禁用 | 需要 L2 | 每 Run 级先触；批次账目不误扣未发生用量 | self-heal 契约 + batch 装配测试 | 受 gate |
| BUD-05 | 充足 | 小于实际用量 | L2 超每 Run 上限 | self-heal 中止/升级；batch 只累计审计记录的实际 heal token | self-heal/batch 契约测试 | 受 gate |
| BUD-06 | 恰等本次用量 | 充足 | L2 成功 | 本次允许且余额变 0；下一次 L2 被拦截 | budget 表驱动 | 待补 |
| BUD-07 | 多行累计恰达上限 | 充足 | 下一行需 L2 | 前序审计完整；下一行不发认知请求 | budget + dispatch 联测 | 待补 |
| BUD-08 | 任意 | 任意 | heal 事件有 token、Run token 为 0 | heal 只入 `HealTokens`；`ReplayTokens` 恒为 0 | `TestAggregateTokenAccount` | 已有 |
| BUD-09 | 配置为负数/溢出风险 | 任意 | 创建批次 | 拒绝非法预算或安全归零，不允许绕过硬上限 | 构造参数校验 | 待补 |
| BUD-10 | 未声明批次预算 | 任意 | N 行 | 使用 `min(N,10) × per-step` 的封顶缺省，结果确定 | `DefaultHealBudget` 表驱动 | 待补 |

## 5. 断点续跑崩溃点矩阵

| ID | 注入崩溃/失败点 | 恢复时真理源与动作 | 不得发生 | 自动化落点 | 状态 |
|---|---|---|---|---|---|
| CRASH-01 | BATCH 已写，BATCH_ROW 尚未写完 | 导入事务回滚或显式拒绝执行半批次 | 缺行批次被静默执行 | store 事务测试 | 待补 |
| CRASH-02 | BATCH_ROW `pending` 已写，尚未入队 | 对账发现队列无 row，重新入队 | 丢行 | recover 测试 | 待补 |
| CRASH-03 | `Enqueue` 成功，尚未记录/确认队列状态 | 对账 + 业务键幂等兜底 | 重复副作用 | recover + fake queue 测试 | 待补 |
| CRASH-04 | 已消费，行仍 `pending` | 查询队列/Run 事实后恢复为 `running` 或等待回执 | 同行并行双跑 | 集成测试 | 受 gate |
| CRASH-05 | Run 已创建，`run_id` 尚未回填 | 适配层按 BatchID/RowID 对账回填 | 生成第二个独立副作用 Run | 集成测试 | 受 gate |
| CRASH-06 | Run 终态已落，BATCH_ROW 尚未终态 | 从 run-model 单源回填终态/版本/账目 | 已成功行重跑 | 集成测试 | 受 gate |
| CRASH-07 | BATCH_ROW 已终态，批次状态尚未完成 | 汇总全部行状态重算批次状态 | 终态行重入队 | store/recover 测试 | 待补 |
| CRASH-08 | 自愈中进程退出 | 恢复时先对账 HEAL_EVENT/Run，再决定恢复或人工升级 | 重复 detached 请求烧预算 | self-heal 集成测试 | 受 gate |
| CRASH-09 | 硬风控暂停后进程退出 | 保持 `paused`，人工处置前不下发；处置后仅恢复未终态行 | 自动越过风控 | dispatch 集成测试 | 受 gate |
| CRASH-10 | dry-run 行完成、放量前退出 | 重算 dry-run 终态；已执行行计入结果且不重复，满足后放量 | dry-run 行双跑 | dry-run + recover 联测 | 待补 |
| CRASH-11 | 簿记写失败但回放已完成 | 产生告警并保留执行结果；后续依 run-model 对账 | 为“补簿记”重做副作用 | failure-injection 测试 | 待补 |
| CRASH-12 | 导出写到一半退出 | 不登记未完成文件；重导覆盖/临时文件原子替换 | 返回截断文件引用 | export failure-injection | 待补 |

## 6. 架构不变量守护矩阵

| ID | 不变量 | 机器断言 | 证据落点 | 状态/缺口 |
|---|---|---|---|---|
| INV-01 | I-1 | `internal/batch/**` 不 import `drivers`、Playwright/Rod/chromedp/Selenium 或 `internal/transport` | `test/invariants/batch_isolation_test.go` | 已有 |
| INV-02 | I-4/I-6 | 不 import `internal/cognition`、Agent adapter、LLM SDK | 同上 + go.mod denylist | 已有 |
| INV-03 | I-4 | 不 import `internal/interpreter`；回放只经队列/Run Manager | 同上 + Work Queue 契约测试 | 静态已有，契约待补 |
| INV-04 | 端口隔离 | 不 import `internal/orchestrator`/`internal/vault`；队列/Run/heal 仅见 `ports.go` 注入接口 | 同上 + ports API 审阅 | 静态已有 |
| INV-05 | I-4 | 模板/导入 fake 认知调用计数为 0 | 任务 8.2 | 待补 |
| INV-06 | I-4 | 每行 `Run.token_cost == 0`，批次 `ReplayTokens == 0` | aggregate/SC10 | 单元已有，SC10 受 gate |
| INV-07 | I-4 | heal token 仅来自 HEAL_EVENT 且只进 `HealTokens` | aggregate 守护 | 已有 |
| INV-08 | I-5 | 含机密技能模板仅有 `_identity`，CSV/XLSX 全表面无明文 | `internal/batch/template_secrets_test.go` + `test/invariants/batch_i5_secrets_test.go` | 已有 |
| INV-09 | I-5 | 错误报告、汇聚、CSV/XLSX/JSON 出口对注入明文做脱敏 | `test/invariants/batch_i5_secrets_test.go` | 已有 |
| INV-10 | I-5 | 重试模板出口显式注入 `RedactFunc`，即使簿记输入被污染也不输出明文 | 同上 | 已有；`TestBatchI5RetryTemplateRedactsPlaintext` |
| INV-11 | I-5 | batch 无 Vault Resolve 调用边，`%vault:...%` 原样透传 | isolation 静态检查 + placeholder 运行时透传 | 已有 |
| INV-12 | I-6 | 无 adapter/LLM key 环境完整跑模板→导入→执行→导出；需 L2 时升级人工 | 任务 8.4/SC10 fake 契约路径 | 受 gate |
| INV-13 | I-2 | 模板/簿记 schema 无轨迹、时序、行为合成字段 | schema/静态检查 | 待补 |
| INV-14 | I-5 | 测试扫描必须先证明占位/替换值在场，避免“输入本来就无机密”的空断言 | batch I-5 守护 helpers | 已有 |

## 7. 当前阻塞与验收升级条件

1. CRASH-04～09、BUD-04～05 与完整 SC10 必须基于真实 Work Queue/Run Manager/self-heal 装配或明确标注的 fake BrowserNode 契约路径；不得把纯函数/fake 测试表述为真实 Chrome 或真实站点验收。
2. IMP-13/14 无法恢复已被表格软件破坏的原始值。完成条件是“拒绝猜测 + 给出可定位错误/文档提示”，不是伪造原值恢复。

完成某项时，须把本矩阵状态改为 `通过（测试名/报告引用）`，并同步勾选 `tasks.md` 对应任务；只有第 8 节与 SC10 的必需项全部通过，才能将本 change 归档。
