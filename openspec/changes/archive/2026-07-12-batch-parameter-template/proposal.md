# Proposal: batch-parameter-template

## Why

M4 里程碑的验收主线之一是 SC10——"从技能生成参数模板→填 N 行导入→批量执行，正常路径 LLM 调用=0，产出统一 schema + 部分失败可重试"（蓝图 00 §5 / 11）。这是"探索一次、结晶为参数化技能"的经济性承诺兑现为规模化生产力的最后一环：单次换参复用已由 M1 `replay-interpreter-zero-token` 提供 0 Token 回放，但"同一技能 × 大量输入"的批量姿势（如"搜索一批不同类型、不同价位的商品"）至今无人承载——用户没有从 `io.inputs` 自动得到可填写模板的入口，填好的表格没有导入校验与逐行错误报告，多行执行没有身份分片/速率护栏/断点续跑的调度语义，结果没有统一 schema 汇聚与失败重试出口。素材已就位：`pkg/skillpkg` 的 `io.inputs`/`output_schema`/`secrets` 变量模型是模板列的唯一来源（M0 已实现）；同期 M4 兄弟 `orchestration-governance` 提供 Work Queue（item `{skill_ref, inputs, priority}` + 业务键幂等 + 指数退避 + 身份分片）、Run 记录/查询、Policy 速率/并发/高风险护栏与 detached healer 装配，其 orchestrator spec 已明文让渡边界（"参数模板生成与 CSV/XLSX 导入本体不在本能力，属 `batch-parameter-template`"）；M2 `self-heal-tiered` 把批量无人值守自愈的分级编排备好并显式把护栏参数化留给 M4（其 design Risks："批量场景的 Run 粒度与护栏配置化是 M4 batch-parameter-template/治理的显式输入"）。缺的正是把这些能力串成蓝图 11 端到端流程（模板生成→下载→填→导入校验→入队→并行 0 Token 回放→汇聚→导出）的批量本体。当前 `internal/batch/component.go` 仅为占位 Service。

同时多条架构不变量的"批量半边"必须由本 change 机器强制而非靠约定：**I-4**——模板生成、导入校验、批量回放的正常路径全程零 LLM 调用，Token 只发生在某行触发自愈时的 Agent 侧且被计量（蓝图风险 R12"批量自愈成本失控"要求预算硬上限在能力定义期就是可验证约束）；**I-5**——机密绝不进模板：技能含 `%vault:...%` 时模板不出机密列，改为指向 Vault 的身份别名列，绝不让用户把密码填进表格；**I-6**——人触发（无任何 Agent 在场）即可完成模板→导入→批量 0 Token 执行，脱离模式自愈走默认 healer（模型缺省 `fable-5`）且受预算约束。此外 R13（批量副作用：写动作类技能批量误执行）要求业务键去重/幂等/高风险审批成为可验证约束。

## What Changes

- **新增参数模板生成（`parameter-template` 生成侧）**（`internal/batch/`）：从已发布技能的 `io.inputs`/`output_schema` 自动生成 CSV/XLSX 模板——表头行=变量名（稳定键，与技能包一致）、`#` 规则注释行（类型/必填/默认/取值范围/枚举，导入时忽略）、示例数据行（自身必须能通过导入校验）；XLSX 增强：数据校验（枚举下拉、数值范围）、列注释、隐藏 `_schema` 元数据 sheet（列 schema + `skill_ref`/`version`/模板指纹，供回传精确解析与漂移检测）。技能含机密（`io.secrets` 非空）时模板不出任何机密列，以 `_identity` 身份别名列替代（指向 Vault 中的账户，I-5）。生成全程 0 Token。
- **新增导入解析与逐行校验（`parameter-template` 导入侧）**（`internal/batch/`）：解析 CSV/XLSX（忽略 `#` 注释行、读 `_schema`）、逐行严格校验（类型/必填/范围/枚举）与规范化（去空格/类型转换/默认值填充）、一次运行聚合全部行错误（不首错即停）、逐行错误报告（行号+列+原因）可下载、修正后增量重传合并、业务键去重（可指定列组合，同批重复行标记 skipped）、dry-run（先执行 1–3 行验证技能仍有效再放开全量）、模板漂移检测（技能 io 已不兼容变化时报结构化"模板过期"错误）。全程 0 Token。
- **新增批量调度与结果汇聚（`batch-execution`）**（`internal/batch/`）：把每个通过校验的行映射为一个工作项，经 `orchestration-governance` 的 Work Queue 入队（复用其业务键幂等/指数退避/身份分片/健康信号，MUST NOT 自建队列与重试机制）；工作项消费经 Run Manager 创建 replay Run 并过 policy 准入门（速率/并发/高风险审批）；新增 BATCH/BATCH_ROW 簿记持久化（自有版本化迁移复用 SQLite）支撑行↔`run_id` 关联与断点续跑；结果按行汇聚为统一 schema（`output_schema` 产出 + `_row_id`/`_status`/`_heal`/`_error`/`_run_id`/`_duration` 保留列，全出口脱敏）、导出 CSV/XLSX/JSON、部分成功、失败行一键导出可直接再导入的重试模板。
- **新增批量自愈边界与 Token 治理（`batch-execution`）**：某行失败先走 L1（0 Token）；脱离模式认知级自愈经 cognition Router 路由 `default_healer`（模型缺省 `fable-5`）、信封显式携带预算；批量级自愈 Token 总预算硬上限——超限后需认知级自愈的行直接标记 failed、不再发起认知请求（R12"超预算标记失败而非无限烧钱"）；一次修复全批受益——批量不 pin 版本、每行 Run 创建时解析当前 published 版本，某行修复回写升版发布后尚未开始的行用新版本回放；某行自愈进行中暂缓同技能后续行的执行启动（防并发行对同一漂移重复烧钱）；单行失败不阻塞其余行，命中站点级硬风控则暂停整批并升级人工。
- 明确不做（Non-Goals，边界见 design）：工作队列/Run 模型/Policy Engine/Vault/观测告警本体（属 `orchestration-governance`，本 change 是其 Work Queue 与 Run 基础设施的预期消费方）；自愈 L1/L2/L3 分级编排本体（属 `self-heal-tiered`，本 change 只消费其 detached 路径与参数化护栏注入点）；MCP 工具面 `generate_template`/`run_batch` 的 inbound 暴露（属 M5 `mcp-agent-interface`，本 change 提供其调用的底层 Go 能力面）；排程触发 cron/事件/Webhook（属 orchestrator Scheduler）；OCR/多模态采集（M2 已归档）；服务化多节点（M6）。
- 无破坏性变更：`internal/batch` 占位 Service 替换为真实实现（`daemon-runtime` spec 已预期"后续变更以替换实现的方式接入"）；不改任何 proto、不扩 `Registry`/`Port`/`Router` 接口、不新增 config 顶层段、不触碰 skill-registry 既有表。

## Capabilities

### New Capabilities

- `parameter-template`: 参数模板能力——模板自动生成（`io.inputs` 唯一列来源：表头/`#` 规则注释行/示例行；XLSX 数据校验 + 列注释 + 隐藏 `_schema` 元数据 sheet + 模板指纹）；机密不出模板、`_identity` 身份别名列指向 Vault（I-5 否定用例守护，别名不是机密、明文永不出现）；导入解析（忽略 `#` 注释、读 `_schema`、表头对照、漂移检测）；逐行严格校验与规范化（类型/必填/范围/枚举、聚合报错）；逐行错误报告可下载与增量重传合并；业务键去重（同批 skipped + 键值透传工作项）；dry-run 放量门槛；模板生成与导入全程零认知调用（I-4/I-6）。
- `batch-execution`: 批量执行能力——行→工作项映射与 Work Queue 消费边界（复用 orchestration 幂等/退避/身份分片，零自建队列，回放只经 Run Manager 不直连解释器）；BATCH/BATCH_ROW 簿记持久化与断点续跑（已完成行不重复执行）；身份分片与速率/并发护栏复用（policy 为权威，无旁路）；批量正常路径每行 `token_cost == 0` 且批量汇总可断言（I-4）；批量自愈边界（detached `default_healer`、批量级预算硬上限超限标记失败、一次修复全批受益、自愈进行中暂缓下发，R12）；写动作安全（业务键幂等、高风险动作审批点、硬风控暂停整批，R13）；结果汇聚统一 schema（保留列 `_row_id`/`_status`/`_heal`/`_error`/`_run_id`/`_duration`，全出口脱敏）；导出 CSV/XLSX/JSON + 部分成功 + 失败行重试模板闭环；无 Agent 人触发全流程可用（I-6）。落地 SC10。

### Modified Capabilities

（无。`skill-package` 不改——模板列派生是对 `io.inputs`/`output_schema`/`secrets` 既有契约的只读消费，不新增包字段、不改校验语义；`orchestrator`（orchestration-governance 同期新增）不改——本 change 是其 Work Queue requirement 明文预期的消费方（其边界句："本能力只提供队列/消费/结果汇聚基础设施，参数模板生成与 CSV/XLSX 导入本体不在本能力"），消费兄弟 change 新增能力而非修改其契约；`self-heal` 不改——批量自愈复用其 detached 路由与"护栏参数化（构造注入）"既有接口面，其 design 已显式把批量场景护栏装配让渡给 M4，本 change 只改装配不改其逻辑；`skill-registry` 不改——published 版本解析与技能文档读取全部经既有 `GetSkill`/`GetVersion`/`ListVersions` 读接口；`config` 不改——不新增顶层配置段：批量行为参数（并发/身份分片数/dry-run 行数/自愈预算）为每批请求参数 + 保守常量默认，站点级速率/并发护栏归 policy 的 Site Policy 权威，论证见 design D9；`daemon-runtime` 不改——`batch` 组件名已在 M0 冻结的组件集合内，占位替换是其 spec 预期模式，无 requirement 行为变化。）

## Architecture Impact

- **依赖（按 capability 名引用）**：
  - `skill-package`（M0，已实现）：模板列唯一来源——消费 `IO.Inputs`/`InputSpec{type, required, default, desc}`/`Secrets`/`OutputSchema` 类型与 `io` 变量层 spec 语义（`required: true` 禁 `default` 等规则直接转为模板规则注释与导入校验）；导入校验的类型集合与 `skillpkg` 的 `string|int|number|bool|array|object` 保持单源一致。
  - `skill-registry`（M0，已实现）：经 `GetSkill`/`GetVersion`/`ListVersions` 读取技能文档、解析当前 published 版本（deprecated 拒绝生成模板）；不扩 `Registry` 接口、不触碰其表。
  - `orchestrator` / `run-model` / `policy` / `vault` / `observability`（M4，同期提案 `orchestration-governance`）：行入 Work Queue（幂等/退避/身份分片）；消费经 Run Manager 创建 Run 过准入门；行结果/`token_cost`/`heal_events` 经 run-model 的 Run 记录查询回填（`_status`/`_heal`/`_run_id`）；`_identity` 别名的解引用与身份画像归 vault；`token_cost=0` 守门告警归 observability。**实施 gate：批量调度接线依赖 orchestration-governance 实现落地**（当前 `internal/runmodel` 不存在、`internal/policy`/`internal/vault`/`internal/observability` 为占位、`internal/orchestrator` 仅有探索编排）；模板/导入/汇聚导出等纯逻辑切片可用 fake 队列/Run 先行。
  - `replay-interpreter`（M1，提案完成、实现进行中）：每行 = 一次 0 Token 确定性回放；本 change 不直连解释器（回放只经队列消费→Run Manager 发起），`token_cost` 计量与输入校验语义（缺必填拒启动、default 填充）复用其契约——模板导入校验与解释器入口校验同源于 `io.inputs`，双层一致。
  - `self-heal-tiered`（M2，同期提案）：批量某行自愈走其 L1→L2→L3 分级与 detached `default_healer`（缺省 `fable-5`）路径；批量按其参数化注入点装配每 Run 护栏；`_heal` 列与批量级预算累计消费其 heal token 计量与 HEAL_EVENT（经 run-model 落库后查询）。
  - `cognition-port`（M0，已实现）：detached 路由/审计计量为自愈路径既有编排，本 change 无直接调用边（批量本体零 Cognition import）。
- **接口边界（为下游预留）**：`internal/batch` 对外暴露模板生成、导入校验、批量触发/查询/恢复、结果导出的 Go 接口——是 M5 `mcp-agent-interface` 的 `generate_template`/`run_batch` 工具的直接落点（返回形状按蓝图 06 预留 `batch_id, summary, export_ref`）。**无调用边**：`internal/batch` → `internal/cognition`/Agent 适配器/LLM SDK（I-4/I-6）；`internal/batch` → `internal/interpreter`（回放经编排，不直连）；`internal/batch` → 驱动库（I-1）。
- **数据模型**：新增 BATCH / BATCH_ROW 持久化实体（批次元数据、行输入/业务键/状态/`run_id` 关联/实际使用版本），经 `internal/batch` 自有版本化迁移复用 skill-registry 同一 SQLite（先例：run-model/locator-repository），不触碰既有表；模板文件、错误报告与导出文件落文件系统。
- **配置**：不新增 config 顶层段；批量参数为请求级 + 包内保守常量（design D9）。
- **代码位置**：`internal/batch/`（列派生与模板生成、导入解析与校验、批量簿记与调度衔接、汇聚与导出）。
- **测试模式**：纯逻辑单测（列派生/生成/解析/校验/去重/漂移检测/汇聚/导出/重试模板）+ 不变量守护测试（I-4 零认知调用与 token 断言、I-5 模板与导出无机密否定用例、I-6 无驱动全流程）+ 契约测试（Work Queue item 形状与业务键透传、run-model Run/HEAL_EVENT 读取闭环、与 `skillpkg` io 列派生单源一致）+ 集成/e2e（断点续跑、部分失败重试、SC10）。

## Impact

- 新增代码：`internal/batch/`（列模型与模板生成 CSV/XLSX、导入解析与逐行校验、错误报告与去重与 dry-run、BATCH/BATCH_ROW 持久化与迁移、队列衔接与断点续跑、自愈边界流控、汇聚导出与重试模板，及全部单测）。
- 修改代码：daemon 装配层把 `internal/batch` 占位 `New()` 替换为真实实现并注入依赖（orchestrator Work Queue/run-model 查询/registry 读接口），不改 `daemon.Component` 接口与注册机制。
- 依赖：新增一个 XLSX 读写库（候选 `github.com/xuri/excelize/v2`，BSD-3-Clause，选型论证见 design D10）；CSV 走标准库 `encoding/csv`；不新增认知/LLM 依赖（守 I-4/I-6）、不新增数据库引擎（复用 SQLite）。
- 下游解锁：M4 里程碑 SC10 验收；`mcp-agent-interface`（M5，`generate_template`/`run_batch` 工具面直接调用本 change 接口）；trust_score/技能健康信号消费（批量连续失败经 Work Queue 健康信号馈入 observability）。
- 无破坏性变更。
