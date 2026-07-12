## Context

蓝图 11 定义了批量执行与参数模板的端到端流程：已发布技能（`io.inputs` schema）→ ① 生成参数模板（CSV/XLSX，含表头/规则注释/示例/校验）→ ② 下载 → ③ 填多行 → ④ 导入校验（有错返回逐行报告）→ ⑤ 入工作队列（每行 = 1 个 batch item）→ ⑥ 并行 0 Token 回放（身份分片 + 速率护栏）→ ⑦ 结果汇聚（统一 schema）→ ⑧ 导出（CSV/XLSX/JSON，含每行状态/结果/失败原因）。上游素材现状：

- M0 `skill-package`（已实现）：`pkg/skillpkg` 的 `IO{Inputs, Secrets, OutputSchema}`/`InputSpec{Type, Required, Default, Desc}` 是模板列的唯一来源；其 spec「io 变量层」冻结了类型集合 `string|int|number|bool|array|object` 与 `required: true` 禁 `default` 规则；「I-5 守护」冻结了机密只以 `%vault:...%` 占位出现。
- M0 `skill-registry`（已实现）：`GetSkill`/`GetVersion`/`ListVersions`/`TransitionStatus` 与状态机（`draft → trialing → published → deprecated`）提供 published 版本解析与技能文档读取；`RegisterVersion` 是版本唯一写入口（本 change 零写入需求）。
- M1 `replay-interpreter-zero-token`（提案完成、实现进行中，`internal/interpreter` 已有实质代码）：每行 = 一次 0 Token 确定性回放；`RunContext.TokenCost()` 是 I-4 计量抓手；其「技能包加载与输入校验」requirement（缺必填拒启动、default 填充）与模板导入校验同源于 `io.inputs`。
- M2 `self-heal-tiered`（同期提案）：L1→L2→L3 分级自愈、detached 经 cognition Router 路由 `default_healer`（缺省 `fable-5`）、修复回写升版与状态处置；其 design Risks 显式写明"批量场景的 Run 粒度与护栏配置化是 M4 batch-parameter-template/治理的显式输入，本 change 在接口上把护栏参数化（构造注入），M4 只改装配不改逻辑"。
- M4 `orchestration-governance`（同期提案）：Work Queue（item `{skill_ref, inputs, priority}` + 业务键幂等 + 指数退避 + 身份分片 + 连续失败健康信号，其 spec 边界句："本能力只提供队列/消费/结果汇聚基础设施，参数模板生成与 CSV/XLSX 导入本体不在本能力（属 `batch-parameter-template`）"）；Run Manager（工作项消费经其创建 Run 过准入门）；run-model（Run 记录含 `token_cost`/`heal_events`、HEAL_EVENT 持久化）；policy（速率/并发/禁行/高风险许可权威）；vault（`%vault:...%` 解引用与身份画像）；observability（`token_cost=0` 守门告警）。**当前 `internal/runmodel` 不存在、`internal/policy`/`internal/vault`/`internal/observability` 为占位、`internal/orchestrator` 仅有探索编排**——批量调度接线存在跨 change 实施 gate。
- `internal/batch/component.go` 为 23 行占位 Service（`Name/Start/Stop` 立即成功），本 change 从零设计该包并替换占位。

约束（不可违背）：

- **I-4**：回放/批量期底座零 LLM 调用。本 change 语境的准确表述：模板生成、导入解析、逐行校验、批量调度、结果汇聚导出全程零 LLM/Cognition 调用；每行回放 `token_cost` 恒为 0 且批次账目可断言；Token 只发生在某行触发认知级自愈时的 Agent 侧、经 cognition 审计计量并与回放账目分账。
- **I-5**：机密不进模板。技能含 `%vault:...%` 时模板不出机密列、以指向 Vault 的 `_identity` 身份别名列替代；模板/错误报告/汇聚/导出全部出口只见占位或别名；本包不解引用任何机密。
- **I-6**：人触发无需 Agent 在场即可批量 0 Token 执行；脱离模式自愈走 `default_healer`（缺省 `fable-5`）受预算约束；无驱动时认知级自愈需求经 human fallback 升级人工，不阻塞不崩溃。
- **I-1/I-2**：本包不直连驱动库（回放经编排链路）；不触碰回放期拟人（行为合成归 M3），模板与簿记不含任何轨迹/时序字段。
- **R12/R13**（蓝图 08）：批量自愈成本失控与批量副作用是本 change 必须机器强制的两条风险缓解——预算硬上限 + dry-run + 一次修复全批受益；业务键去重 + 幂等 + 高风险审批 + 部分失败隔离。

stakeholders / 下游：M4 里程碑验收（SC10 直接载体）；`mcp-agent-interface`（M5，`generate_template`/`run_batch` 工具面直接调用本 change 的 Go 接口，蓝图 06 预留返回形状 `batch_id, summary, export_ref`）；`orchestration-governance`（M4 同期，Work Queue/Run/policy 的预期消费方即本 change，其健康信号/守门告警以批量为主要数据源）；`self-heal-tiered`（M2，其 detached 路径与参数化护栏的批量装配方即本 change）。

## Goals / Non-Goals

**Goals:**

- 实现模板生成：`io.inputs` → 列模型 → CSV（表头/`#` 规则注释/示例行）与 XLSX（数据校验/列注释/隐藏 `_schema` sheet/模板指纹）；机密技能生成 `_identity` 别名列（I-5）。
- 实现导入解析与校验：忽略注释行、`_schema` 精确解析、漂移检测（模板过期）、逐行严格校验与规范化（聚合报错）、可下载错误报告与增量重传、业务键去重、dry-run 放量门槛。
- 实现批量调度衔接：行 → Work Queue 工作项（业务键透传）、BATCH/BATCH_ROW 簿记与断点续跑、身份分片与护栏复用、自愈期流控（暂缓下发）与批次级自愈预算硬上限（R12）、硬风控暂停整批。
- 实现结果汇聚与导出：统一 schema（`output_schema` + `_row_id`/`_status`/`_heal`/`_error`/`_run_id`/`_duration`）、CSV/XLSX/JSON 导出、失败行重试模板闭环（SC10）。
- 机器强制 I-4/I-5/I-6 的批量半边（守护测试 + 静态校验）。

**Non-Goals:**

- 不实现工作队列、退避重试、幂等去重执行机制、Run 状态机/持久化、准入门、Vault、守门告警本体（属 `orchestration-governance`，本 change 是消费方）。
- 不实现自愈 L1/L2/L3 编排、回写升版、状态处置本体（属 `self-heal-tiered`，本 change 只做批量装配与流控）。
- 不实现 MCP 工具面 `generate_template`/`run_batch` 的 inbound 暴露（属 M5 `mcp-agent-interface`）；不做 cron/事件/Webhook 排程（属 orchestrator Scheduler）。
- 不做技能版本写入（零 `RegisterVersion` 调用）；不改任何 proto、不扩 `Registry`/`Port`/`Router`/`Component` 接口；不新增 config 顶层段（D9）。
- 不做批量文件的远端存储与多机分发（M6 服务化）。

## Architecture Assessment

### Existing Design Reuse

- **`skill-package`（M0 已实现）**：列模型直接消费 `skillpkg.IO`/`InputSpec` Go 类型——类型集合、required/default 规则、`Secrets` 判定全部单源复用，不复制 schema 定义；导入校验的类型转换语义与解释器输入校验对齐（同源 `io.inputs`，见 D11）。
- **`skill-registry`（M0 已实现）**：published 版本解析经 `GetSkill`/`ListVersions`（状态机语义已冻结：deprecated 保留可查但不是可执行版本）；技能文档读取经 `GetVersion`。零写入。
- **`orchestration-governance`（M4 同期提案）**：Work Queue 的 item 形状/业务键幂等/指数退避/身份分片/健康信号、Run Manager 准入执行链、run-model 的 Run 记录与 HEAL_EVENT 查询、policy 的 Site Policy 权威与高风险审批、vault 的身份别名解引用、observability 的 `token_cost=0` 守门——全部复用，本 change 零重复实现（其 spec 与本 change proposal 的边界句互为镜像）。
- **`self-heal-tiered`（M2 同期提案）**：detached 路由、`default_healer`（`fable-5`）、每 Run 护栏参数化注入点、heal token 计量（`HealTokens()` 可断言）、回写升版与「回写版本状态处置」（patch 版快速 published——"一次修复全批受益"的版本可见性前提）全部复用；本 change 只做批量侧装配（预算常量注入）与下发流控。
- **`replay-interpreter`（M1）**：`token_cost` 计量与零断言机制、输入校验语义复用；本 change 不直连解释器（经 Run Manager），复用其契约做行级 Token 断言的数据源。
- **存储模式**：BATCH/BATCH_ROW 复用 skill-registry 同一 SQLite + 自有版本化迁移（先例：`internal/locator` 的索引/统计表、run-model 的 RUN 表），Go 接口抽象、服务化换 Postgres 不改 schema（蓝图 05 §8）。
- **测试模式**：沿用 M0–M2 确立的纯逻辑单测、不变量守护测试（静态 import 校验 + 运行时断言）、fake/stub 依赖先行、内存 SQLite、契约测试锁跨 change 接口。

无法复用、需本 change 新建的：列模型派生与 CSV/XLSX 模板生成、导入解析（注释行/`_schema`/漂移检测）、逐行校验与规范化与错误报告、业务键去重与 dry-run 门槛、BATCH/BATCH_ROW 簿记与断点续跑、行→工作项映射与自愈期流控、批次级预算账目、汇聚与三格式导出与重试模板——这些是"批量本体"，代码库除占位 Service 外无既有实现。

### Boundaries and Ownership

- **capability 归属**：`parameter-template`（生成/导入/校验/报告/去重/dry-run 判定）与 `batch-execution`（簿记/调度衔接/流控/预算/汇聚/导出）同落 `internal/batch/` 一个包（分文件），两 capability 是同一用户流程的两半（roadmap 指定同 change 两 capability），拆包会把"行"这一共享核心类型切成跨包契约、收益为零。
- **与 orchestration-governance 的边界（本 change 消费，不拥有）**：队列（入队/消费/退避/幂等执行/身份分片）、Run（创建/状态/记录/查询）、准入（速率/并发/禁行/高风险）、机密（解引用/身份画像）、守门告警归 orchestration；**本 change 拥有**：模板生成与导入校验、批次与行的簿记语义（`skipped`/校验失败/重试模板等行级语义队列与 Run 都不承载）、dry-run/暂缓下发/硬风控暂停的批量流控决策、批次级自愈预算账目、汇聚与导出。判别式：凡"对任意 Run/队列项都成立"的机制归 orchestration，凡"只有把多行当一个批次看才存在"的语义归本 change。
- **与 self-heal-tiered 的边界**：分级编排/回写/状态处置归 self-heal；本 change 只在装配层注入批量护栏参数（每 Run 预算）、在下发层做流控（自愈进行中暂缓同批下发）、在账目层累计批次 heal token 并执行批次级预算硬上限（超限的行不再被给予认知自愈机会——实现为该行 Run 装配"预算为零/禁用认知级"的护栏参数，self-heal 既有"超限直接升级人工"语义自然生效）。
- **与 mcp-agent-interface 的边界（M5）**：本 change 暴露进程内 Go 接口（生成模板 → 文件引用；导入 → 批次/错误报告；触发/查询/恢复批次；导出 → 文件引用），返回形状按蓝图 06 的 `generate_template`/`run_batch` 语义预留（`batch_id, summary, export_ref`）；MCP 工具的参数 schema、传输与鉴权归 M5。
- **调用关系**：`internal/batch` → { `pkg/skillpkg`（类型/规则）、`internal/registry`（读技能）、`internal/orchestrator`（Work Queue 入队/批次消费衔接）、`internal/runmodel`（行 Run 记录/HEAL_EVENT 查询）}。**无调用边**：`internal/batch` → `internal/cognition`/Agent 适配器/LLM SDK（I-4/I-6，静态校验守护）；`internal/batch` → `internal/interpreter`（回放经编排）；`internal/batch` → 驱动库（I-1）；`internal/batch` → `internal/vault` 解引用接口（只透传别名，解引用发生在回放链路内）。
- **数据/状态所有权**：BATCH/BATCH_ROW 簿记归本 change（复用 SQLite、自有迁移）；模板/错误报告/导出文件落文件系统（本地路径引用，治理对齐见 Open Questions）；队列项状态归 Work Queue；Run 记录归 run-model；技能版本归 registry。行状态的真理源是 BATCH_ROW（队列重入队/Run 重试不改变已终态行）。
- **失败/超时/取消/并发/资源释放**：导入校验失败不产生批次副作用（无行入队）；行执行失败按队列退避语义重试、超上限落 `failed`；批次取消/进程中断经簿记断点续跑恢复；簿记写入失败降级告警不改变回放结果（同构 run-model/self-heal 的"馈入失败不影响结果"）；单批次内下发决策顺序执行（流控单点），行执行并发度由身份分片与 policy 护栏决定；文件句柄与 SQLite 连接随组件 `Stop` 释放。

### Options and Rationale

- **批量调度：消费 orchestration Work Queue vs 自建批量执行器**——消费 Work Queue。幂等/退避/身份分片/健康信号是队列基础设施的既有语义（其 spec 已为 batch 消费显式设计），自建会双写这套语义并制造两个幂等真理源；批量特有语义（dry-run/暂缓/硬风控暂停）全部收敛为"下发侧流控"——batch 决定"何时把哪些行放进队列"，队列决定"怎么可靠地消费"。否决自建：与 orchestration spec 的边界句直接冲突。
- **BATCH/BATCH_ROW 簿记：新增持久化实体 vs 复用队列项状态 vs 复用 Run 记录**——新增簿记实体。队列项是消费机制（重入队后旧项语义消失，不承载 `skipped`/校验失败/行序/模板来源）；Run 记录是执行事实（一行可对应多次 Run 重试，且校验失败/去重跳过的行根本没有 Run）；重试模板与断点续跑需要"以行为主键的批次视角"，两者都给不了。簿记是派生数据之上的批量语义层，行终态唯一真理源。
- **一次修复全批受益的实现：不 pin 版本（每行 Run 解析 published）vs pin 版本 + 自愈后手动刷新 vs 批次内广播新版本**——不 pin 版本。self-heal 的「回写版本状态处置」已保证 patch 版修复后快速 published，"下次回放解析到新版本"是其 spec 冻结语义；批量每行 Run 创建时走同一解析路径即自然受益，零新增机制。pin 版本会把"全批受益"退化为"全批重修"；批次内广播需要新增版本通知通道，speculative。配套流控（暂缓下发）防的是"新版本发布前并发行重复触发自愈"的窗口期烧钱（R12）。
- **自愈进行中暂缓下发的位置：batch 下发流控 vs 修改 Work Queue 加"批次暂停"语义 vs 不暂缓**——batch 下发流控。队列契约（orchestration spec）无批次概念，为此扩其 requirement 违反消费边界；不暂缓则 N 个并发行对同一漂移各自触发 detached 自愈，直接命中 R12。实现上 batch 分段入队（滑动窗口下发），暂缓 = 停止下一段入队，不触碰已入队项。
- **机密技能的模板形态：`_identity` 别名列 vs 模板含机密列（加密/遮罩）vs 拒绝含机密技能批量**——别名列。蓝图 11 §2 明文指定（"绝不让用户把密码填进表格"）；机密列无论怎么加密都把机密引入用户侧文件流转（I-5 破坏面扩大）；拒绝批量则登录类技能（最常见批量场景之一）不可用。别名列使"每行用哪个账户"成为普通输入语义，解引用留在回放链路内（vault 归 orchestration）。
- **漂移检测的锚点：模板指纹（`_schema`）+ 表头对照双层 vs 只对照表头**——双层。XLSX 经 `_schema` 指纹可精确检测"模板基于哪个版本的 io 生成"；CSV 无元数据侧道（用户可能用任意编辑器改），退化为表头列集合与当前 `io.inputs` 对照 + 逐列类型校验兜底。只对照表头无法区分"列同名但类型/枚举已变"的漂移，双层成本极低。
- **config 面：不新增顶层段 vs 新增 `batch` 段**——不新增（D9 详述）。批量行为参数（并行身份数、dry-run 行数、自愈预算）本质是**每批次请求参数**——不同批次合理取值不同（O6 开放问题也指向"按批权衡"），塞进全局 config 语义错位；站点级速率/并发是 policy Site Policy 的权威（已配置化）；仅剩的缺省值（预算/dry-run 行数常量）与 self-heal D5 的处境同构——为无需全局调节的缺省值动 config 契约不成比例。M5 MCP 工具面定型 `run_batch` 参数时，若出现真实的全局缺省诉求，届时按 orchestration D6 模式开段。
- **XLSX 能力：引入 `excelize` vs 只做 CSV vs 自研最小 XLSX 写入**——引入 excelize（D10 详述）。数据校验（下拉/范围）、隐藏 sheet、列注释是蓝图 11 §2 的明确要求且是"让用户看着填、填错即时可见"体验的本体；自研 OOXML 子集的维护成本远超一个成熟 BSD-3 依赖；只做 CSV 则模板校验体验与 `_schema` 精确解析全部落空。

### Quality Attributes

- **性能**：模板生成/导入校验为纯本地计算（万行级批次的解析与校验在秒级）；大文件流式解析、错误聚合有上限保护（超限截断并提示）；批量吞吐由身份分片与 policy 护栏决定（本包流控不额外串行化无关行）。
- **可测试性**：列派生/生成/解析/校验/去重/漂移检测/汇聚/导出/重试模板全部纯逻辑，fake 队列/Run/registry 离线单测；CSV/XLSX 往返（生成 → 导入）自洽性测试；跨 change 契约测试锁 Work Queue item 形状与 Run 记录读取。
- **可靠性**：断点续跑以 BATCH_ROW 终态为准（幂等恢复）；簿记/导出写入失败降级告警不影响执行结果；导入是全有或全无的批次创建（校验不过的行不入队，错误报告可增量修复）。
- **安全（I-5）**：模板/错误报告/汇聚/导出四类出口全部脱敏（复用解释器 `Redact` 语义 + 出口否定用例守护）；本包零解引用调用边；`_identity` 只承载别名。
- **可观测性**：批次/行状态可查询（M5 工具面数据源）；批次 Token 账目（回放/heal 分账）可断言；行连续失败经 Work Queue 健康信号馈入 observability（本包不自建告警）。
- **可维护性**：列模型是生成/校验/漂移检测/重试模板的单一共享核心，格式（CSV/XLSX/JSON）各为其上的编解码器，新增格式不动语义层。

### Complexity and Exceptions

- 新增 `internal/batch/` 本体属**当前真实复杂度**：SC10 是 M4 里程碑验收本体、roadmap DAG 的 M4 第二节点，蓝图 11 全篇为其独立成章；本包只做"批量语义层"，队列/Run/护栏/机密/自愈/回放全部消费上游 capability。控制方式：对外 Go 接口面限定为生成/导入/触发/查询/恢复/导出六类；核心共享类型（列模型/行/批次）单处定义。验证方式：不变量守护测试 + 三方契约测试（orchestration/self-heal/skillpkg）+ SC10 e2e。回滚方式：daemon 装配还原占位 Service、撤 `internal/batch/` 实现与其迁移——无 proto/接口/config 变更，已写 BATCH/BATCH_ROW 数据按存储契约保留可查。
- 新增第三方依赖仅 `excelize`（XLSX 读写，D10 论证）；不新增数据库引擎、跨进程协议、config 顶层段、认知/LLM 依赖。

## Decisions

- **D1：`parameter-template` 与 `batch-execution` 两 capability 同落一个 change、同包 `internal/batch/`（分文件切片）。** 理由：同一用户流程的两半（模板的 `_schema`/列模型直接决定导入与重试模板语义），行类型是共享核心；roadmap 已指定该拆分。替代方案：拆两个 change/两个包——否决，制造跨包契约与提案依赖，无独立演进诉求。
- **D2：批量调度全量消费 orchestration-governance 的 Work Queue/Run Manager/policy，本 change 零自建队列/重试/幂等执行/准入。** 判别式：对任意 Run/队列项成立的机制归 orchestration，只有批次视角才存在的语义归 batch。替代方案：自建批量执行器——否决，双写幂等/退避/分片语义，与其 spec 边界句冲突。
- **D3：新增 BATCH/BATCH_ROW 簿记实体（复用 skill-registry 同一 SQLite、`internal/batch` 自有版本化迁移），行终态唯一真理源。** 替代方案：复用队列项状态——否决，不承载 skipped/校验失败/行序/重试模板语义且重入队后旧项语义消失；复用 Run 记录——否决，一行可多 Run、无 Run 的行（校验失败/去重）无处落。
- **D4：一次修复全批受益 = 不 pin 版本（每行 Run 创建时解析当前 published）+ 自愈进行中暂缓同批下发（滑动窗口流控）。** 前者复用 self-heal「回写版本状态处置」的快速 published 语义零新增机制；后者堵住新版本发布前的并发重复自愈窗口（R12）。替代方案：pin 版本——否决，阻断全批受益；队列加批次暂停语义——否决，扩兄弟契约违反消费边界。
- **D5：机密技能模板以 `_identity` 身份别名列替代机密列；本包零解引用调用边，别名解引用留在回放链路（vault）。** 替代方案：模板含加密机密列——否决，机密进入用户文件流转、I-5 破坏面扩大；拒绝含机密技能批量——否决，砍掉登录类主场景。
- **D6：模板漂移检测双层——XLSX 经 `_schema` 指纹精确检测，CSV 退化为表头对照 + 类型校验兜底；不兼容一律结构化"模板过期"报错，不静默按旧语义执行。** 替代方案：只对照表头——否决，检不出同名列类型/枚举漂移。
- **D7：dry-run 失败不自动放量（停在 dry-run 阶段等用户处置）；dry-run 行是正常批量行（结果计入、不重复执行）。** 替代方案：失败自动继续——否决，dry-run 的存在意义就是防"技能已漂移却批量全败"的浪费（蓝图 11 §3）；dry-run 行单独沙箱执行——否决，双跑浪费且结果不可复用。
- **D8：批量自愈预算两级——每 Run 护栏经 self-heal 既有参数化注入点装配；批次级自愈 Token 总预算由本 change 账目累计并硬上限（超限后该行装配"禁用认知级"护栏，self-heal 既有升级人工语义生效，行落 failed）。** 替代方案：只靠每 Run 上限——否决，长批次逐行烧预算总量不可控（R12 的本体风险）；批次预算归 orchestration policy——否决，policy 是站点/Run 准入权威，批次账目是批量语义（D2 判别式）。
- **D9：不新增 config 顶层段。** 批量行为参数（并行身份数/dry-run 行数/批次自愈预算）为每批次请求参数 + 包内保守常量缺省；站点级速率/并发/高风险归 policy Site Policy（orchestration 已配置化）。论证对称于 self-heal D5：`config` spec 对未知顶层 key 快速失败，开段需 MODIFIED config——为请求级参数与两三个缺省常量动 M0 契约不成比例；与 orchestration D6 的反差在于其治理旋钮是全局长效配置而批量参数是每批权衡（蓝图 O6"批量默认并发与身份数上限"本就是按成本/吞吐/风控逐批取舍的开放问题）。替代方案：新增 `batch` 顶层段——否决（同上）；塞进 orchestrator 段——否决，批量语义不属编排基础设施配置，且本 change 不拥有该段 schema。
- **D10：XLSX 读写引入 `github.com/xuri/excelize/v2`（BSD-3-Clause）。** 必要性：数据校验（枚举下拉/数值范围）、隐藏 `_schema` sheet、列注释是蓝图 11 §2 的明确要求，Go 标准库无 OOXML 能力。控制：excelize 只在模板生成/解析与导出的编解码文件出现（单文件隔离），语义层零依赖；CSV 走标准库 `encoding/csv`。替代方案：只做 CSV——否决，砍掉蓝图明确要求的校验体验与 `_schema` 精确解析；自研最小 XLSX——否决，OOXML 子集维护成本远超成熟 BSD-3 依赖。license 与版本在实施首任务复核（Open Questions）。
- **D11：导入校验与解释器输入校验双层同源。** 模板导入校验（挡在入队前，逐行聚合报错、用户可修复）与 `replay-interpreter` 的入口校验（单行兜底、拒启动）同源于 `skillpkg.IO` 类型与规则——本 change 不复制 schema 定义、以 skillpkg 类型为单一来源，两层判定一致性以契约测试锁定（同一行数据导入校验通过 ⇒ 解释器入口校验必通过）。替代方案：只留解释器校验——否决，用户要在入队前拿到全量逐行报告而非逐行执行时零星失败。
- **D12：行级 Token 断言与 `_heal`/`_error` 回填以 run-model 的 Run 记录与 HEAL_EVENT 为数据源（经其查询接口），本 change 不自建 token/自愈事实存储。** 替代方案：batch 自记 token/自愈——否决，与 run-model 双账本必然漂移，I-4 守门归 observability 单点。

## Risks / Trade-offs

- [orchestration-governance 与 M1/M2 上游实现未落地，批量接线依赖悬空] -> 模板/导入/校验/汇聚/导出/簿记全部纯逻辑切片以 fake 队列/Run/registry 先行（tasks 明确 gate）；Work Queue item 形状与 Run 查询以其 spec 冻结语义为契约测试锚点，实现落地后只换装配；接线偏差回对方 change 流程，不单方面变形。
- [用户在表格软件中改坏模板（删注释行/改表头/剥离 `_schema`/Excel 自动改型如前导零丢失、日期化）] -> 注释行导入本就忽略（删除无害）；表头对照 + 未知列报错 + 逐列类型校验兜底；`_schema` 存在时优先精确解析；CSV 按声明类型解析而非猜测；错误报告给出行/列/原因让用户可修复。剩余风险（Excel 已破坏原始值）以文档与 XLSX 数据校验前置缓解。
- [批次执行中技能升版为 minor/major 导致行间 io/output 语义漂移（如 L3 修复新增可选输入）] -> patch 版不改 io/output（skillpkg semver 规则机器强制）；minor 新增仅可选能力（既有列绑定不受影响）；major（必填输入/output_schema 变化）需重 Trialing、不会被自愈自动 published——但防御性要求：行 Run 创建时校验解析到的版本 io 与批次列 schema 兼容，不兼容则该行以"模板过期"failed 并告警，不静默执行（写入 tasks 验证）。
- [批次级自愈预算与每 Run 预算叠加语义混淆（哪个先耗尽）] -> 账目单处实现：发起认知级自愈前先查批次账目，超限则该行装配禁用认知级的护栏；每 Run 上限由 self-heal 既有机制独立强制；两级取先触者，测试矩阵覆盖边界。
- [暂缓下发流控降低吞吐（自愈期间整批同技能行等待）] -> 只暂缓"同技能未下发行"（本 change 单批次单技能，即批内未下发段），已入队/在途行不撤回；自愈终结（成功/失败/升级）即恢复；相比 N 行并发重复烧 Token（R12），窗口期等待是正确取舍。
- [大批量（万行级）内存与错误报告膨胀] -> 流式解析、行校验错误聚合设上限（超限截断并提示分批导入）；汇聚导出流式写文件。
- [簿记与队列/Run 状态在崩溃窗口不一致（行已入队但簿记未落）] -> 入队前先落 BATCH_ROW（pending）再入队（簿记先行）；恢复时以簿记为准对账——pending 且队列无对应项则重新入队（业务键幂等兜底重复），保证不丢行不重复副作用。
- [导出/模板文件本地堆积] -> 文件引用入簿记、随批次可清理；完整配额/保留期治理对齐 observability 的 artifact 治理（Open Questions），本 change 先提供按批次清理接口。

## Migration Plan

全新能力 + 占位替换，无存量数据迁移。部署随 `praxisd` 二进制包含 `internal/batch/` 真实实现；BATCH/BATCH_ROW 表经自有版本化迁移在复用 SQLite 上幂等初始化（不触 registry/run-model 既有表）；daemon 装配层把占位 `New()` 替换为真实实现（注入 Work Queue/run-model 查询/registry 读接口），不改 `daemon.Component` 接口与注册机制；无新增配置（缺省即可用，守 I-6）。

回滚：daemon 装配还原 `internal/batch` 占位 Service、撤除真实实现与迁移引用——daemon 回到 M0 "占位启动"语义，无 proto/接口/config/既有表变更；已写 BATCH/BATCH_ROW 数据与已导出文件按存储契约保留可查（不损坏，仅停止产生新批次）。

## Open Questions

- 批次自愈 Token 总预算与 dry-run 行数的保守缺省值（初值：dry-run 默认 3 行；批次预算 = min(行数, 10) × `cognition.default_healer.budget_tokens_per_step`，封顶常量），实现期以构造批次校准后冻结为包内常量，不阻塞本 change；配置化诉求出现时按 orchestration D6 模式评估开段。
- `_identity` 列的别名命名空间与 Vault 身份资产的键约定（别名 = Vault key 还是经映射表），实施期与 orchestration vault 切片对齐（其 VAULT_SECRET 实体定型时确认），本 change 先按"别名即 Vault key 名"最小语义。
- 模板/错误报告/导出文件是否纳入 observability 的 artifact 配额/保留期治理（其 URI 契约为 `artifact://run_<id>/...`，批次文件无 run 归属），实施期与 orchestration observability 切片对齐；本 change 先落本地路径 + 按批次清理接口。
- `excelize` 具体版本锁定与 license/维护状态复核（BSD-3-Clause，活跃维护）：实施首任务确认并落依赖清单。
- 批次并行身份数的请求参数上限（O6：成本 vs 吞吐 vs 风控）：本 change 以 policy 权威取较严者兜底，请求参数缺省 1、上限常量保守取小，M4 治理复核。
