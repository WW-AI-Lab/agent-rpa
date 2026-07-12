## 1. 包骨架与列模型（共享 gate，主 agent 顺序先行）

- [x] 1.1 建 `internal/batch/` 包骨架：核心共享类型（列定义、行、批次、行状态枚举 `pending|running|success|failed|skipped`、保留列常量 `_row_id/_status/_heal/_error/_run_id/_duration/_identity`、结构化错误类型）与依赖注入接口面（registry 读接口、Work Queue 入队/消费衔接、run-model Run/HEAL_EVENT 查询、self-heal 护栏参数注入——全部经接口注入，便于 fake 先行）；上下文输入：design D1/D2/D3、proposal「接口边界」；完成标准：`go build ./internal/batch/...` 通过，包不 import `internal/cognition`/`internal/interpreter`/任何 Agent 适配器与驱动库。作为其余切片的共享契约，不并发。
- [x] 1.2 实现列模型派生：`skillpkg.IO.Inputs` → 列定义（名称/类型/必填/默认/范围/枚举，类型集合与 skillpkg 单源不复制）、经 `registry.GetSkill`/`ListVersions` 解析 published 版本（无 published/仅 deprecated 拒绝生成）、`io.secrets` 非空判定 `_identity` 列、`output_schema` 不产生输入列、列 schema 确定性指纹；上下文输入：design「Existing Design Reuse」、spec parameter-template「模板列派生（io.inputs 唯一来源）」、`pkg/skillpkg/types.go`（`IO`/`InputSpec`）；完成标准：派生列/拒绝生成/无输入列/指纹确定性 四组 scenario 单测通过（内存 registry）。依赖 1.1。

## 2. 模板生成（并发切片 A，依赖 1 的 gate）

- [x] 2.1 实现 CSV 模板生成：表头行 + `#` 规则注释行（类型/必填/默认/范围/枚举）+ 示例数据行（探索输入预填可得时 + 列规则合成样例），标准库 `encoding/csv`；生成零 LLM/Cognition 调用；上下文输入：spec parameter-template「CSV 模板生成」、蓝图 11 §2 示例；完成标准：表头注释示例三段生成/示例行回传通过自身导入校验（与切片 B 联测，切片未就绪前用列模型直接校验）两组单测通过。可由 sub-agent 独立完成。
- [x] 2.2 实现 XLSX 模板生成：确认并锁定 `excelize` 版本与 license（design D10/Open Questions，落依赖清单）；枚举列下拉数据校验、数值列范围数据校验、列注释、隐藏 `_schema` sheet（逐列 schema + `skill_ref` + `version` + 模板指纹）；excelize 依赖隔离在编解码文件内；上下文输入：spec parameter-template「XLSX 模板生成与 _schema 元数据」、design D10；完成标准：数据校验落位/`_schema` 隐藏且含指纹/往返读回一致 三组单测通过。依赖 2.1 的生成骨架。
- [x] 2.3 实现机密技能的模板形态（I-5）：`io.secrets` 非空时不生成任何机密列、生成 `_identity` 别名列（规则注释说明取值为 Vault 身份别名）；生成路径零 `%vault:...%` 解引用；模板全文（表头/注释/示例/`_schema`/列注释）机密扫描否定用例；无机密技能不出 `_identity`；上下文输入：spec parameter-template「机密不进模板（I-5 身份别名列）」、design D5；完成标准：别名列生成/全文无明文扫描/无机密不出列 三组单测通过。依赖 2.1/2.2。

## 3. 导入解析与校验（并发切片 B，依赖 1 的 gate）

- [x] 3.1 实现导入解析与漂移检测：CSV/XLSX 解析（忽略 `#` 注释行）、XLSX 优先读 `_schema` 精确解析、CSV 退化表头对照、未知列结构化报错、模板指纹/列集合与当前 published `io.inputs` 不兼容时报"模板过期"（指明差异，不静默按旧语义执行）；上下文输入：spec parameter-template「导入解析与模板漂移检测」、design D6；完成标准：忽略注释/`_schema` 精确解析/模板过期/未知列报错 四组 scenario 单测通过。可由 sub-agent 独立完成。
- [x] 3.2 实现逐行严格校验与规范化：类型/必填/范围/枚举校验、去空格/类型转换/默认值填充、一次运行聚合全部行错误（不首错即停，超上限截断提示）、不合法行不产出可入队绑定；校验语义以 `skillpkg` 类型为单源（design D11，与解释器入口校验一致性契约测试见 8.10）；上下文输入：spec parameter-template「逐行严格校验与规范化」、`pkg/skillpkg/validate_bindings.go` 的类型语义、M1 spec「技能包加载与输入校验」；完成标准：类型错/缺必填/默认填充/多行聚合 四组 scenario 单测通过。依赖 3.1。
- [x] 3.3 实现错误报告与增量重传：可下载报告（行号+列+原因+原始内容，格式与模板同构、出口脱敏）、修正行按行标识合并进原批次、已通过行不需重提；上下文输入：spec parameter-template「逐行错误报告与增量重传」；完成标准：报告生成可修正重传/合并语义/报告脱敏 三组单测通过。依赖 3.2。
- [x] 3.4 实现业务键去重与 dry-run 判定：可选列组合业务键、同批重复标记 `skipped`（原因入行状态）、键值随行透传工作项、未指定不隐式去重；dry-run 声明（默认行数保守常量，design Open Questions 初值 3）、前 1–3 行终态判定放量/停批逻辑（纯判定逻辑，执行衔接在切片 C）；上下文输入：spec parameter-template「业务键去重」「dry-run 放量门槛」、design D7；完成标准：同批 skipped/键透传/不隐式去重/dry-run 通过放量/失败不放量 五组单测通过。依赖 3.2。可由 sub-agent 独立完成。

## 4. 批次簿记与调度衔接（并发切片 C，依赖 1 的 gate；真实队列接线 gate 见 6.1）

- [x] 4.1 实现 BATCH/BATCH_ROW 簿记存储：实体定义（design D3 字段）、复用 skill-registry 同一 SQLite、`internal/batch` 自有版本化迁移（幂等、不触 registry/run-model 既有表）、Go 接口抽象（不泄漏引擎细节）、按 `batch_id` 查全部行状态；上下文输入：spec batch-execution「批次簿记与断点续跑」、`internal/registry/migrate.go` 与 locator-repository 的同库迁移先例；完成标准：写入回查一致/迁移幂等不触既有表/接口无引擎泄漏 三组单测通过（内存 SQLite）。可由 sub-agent 独立完成。
- [x] 4.2 实现行→工作项映射与下发流控：校验通过行 → `{skill_ref, inputs, priority}` + 业务键工作项经注入的入队接口下发；滑动窗口分段入队；自愈进行中暂缓同批未下发段、终结恢复；硬风控信号暂停整批（停止下发、产生升级事件、可恢复）；本切片零自建重试/退避/幂等执行（fake 队列断言只入队不重试）；上下文输入：spec batch-execution「行到工作项映射与 Work Queue 消费边界」「失败隔离与硬风控暂停」、design D2/D4；完成标准：入队形状与键透传/暂缓与恢复/硬风控暂停升级/单行失败不阻塞 四组单测通过（fake 队列）。依赖 4.1。
- [x] 4.3 实现断点续跑与对账：簿记先行（入队前落 `pending`）、恢复时枚举非终态行对账（pending 且队列无对应项则重新入队，业务键幂等兜底）、终态行不重复执行、簿记写入失败降级告警不改变执行结果；上下文输入：spec batch-execution「批次簿记与断点续跑」、design Risks（崩溃窗口不一致）；完成标准：中断续跑不重复/对账重入队/写失败降级 三组单测通过。依赖 4.2。
- [x] 4.4 实现批次自愈预算账目与护栏装配：批次级自愈 Token 总预算账目（自注入的 heal 计量源累计，缺省保守常量可注入覆盖，design Open Questions 初值）、超限后该行装配"禁用认知级"护栏参数（经 self-heal 参数化注入点，行落 `failed` 原因预算耗尽）、每行 Run 版本解析不 pin（创建时解析 published）、行 Run 版本 io 与批次列 schema 兼容性防御校验（不兼容该行"模板过期"failed 并告警）；上下文输入：spec batch-execution「批量自愈边界与预算硬上限（R12）」「一次修复全批受益」、design D4/D8、self-heal-tiered design Risks（护栏参数化注入）；完成标准：预算耗尽不发认知请求且行 failed/未超限正常装配/版本不兼容防御 三组单测通过（fake heal 计量与 registry）。依赖 4.1。可由 sub-agent 独立完成。

## 5. 汇聚与导出（并发切片 D，依赖 1 的 gate）

- [x] 5.1 实现结果汇聚统一 schema：按 `output_schema` 组装成功行产出 + 保留列 `_row_id/_status/_heal/_error/_run_id/_duration`（`_heal`/`_run_id`/token 事实经注入的 run-model 查询接口回填，fake 先行）、部分成功共存一表、批次 Token 账目（回放/heal 分账、正常路径可断言为 0）、全出口脱敏；上下文输入：spec batch-execution「结果汇聚统一 schema」「批量正常路径零 Token（I-4）」、design D12；完成标准：保留列齐备/部分成功/自愈行标记/账目断言/出口脱敏 五组单测通过。可由 sub-agent 独立完成。
- [x] 5.2 实现三格式导出：CSV/XLSX/JSON 内容语义一致、流式写文件、文件引用入簿记、按批次清理接口；上下文输入：spec batch-execution「导出与失败行重试模板」、design Risks（文件堆积）；完成标准：三格式语义一致往返单测通过。依赖 5.1。
- [x] 5.3 实现失败行重试模板：仅 `_status == failed` 行的输入列 + 业务键、格式与参数模板同构（含表头/规则注释）、可被导入侧直接再导入形成重试批次（沿用原业务键）；上下文输入：spec batch-execution「导出与失败行重试模板」；完成标准：重试模板生成/再导入通过校验/键沿用 三组单测通过（与切片 B 联测）。依赖 5.1。

## 6. 跨 change 集成与装配（受实施 gate 约束，主 agent 顺序）

- [x] 6.1 【跨 change 实施 gate 清单】逐项确认并记录（2026-07-12 复核）：(a) M4 `orchestration-governance` ✅ 已实现并归档（2026-07-12）——`internal/runmodel`（Run/HEAL_EVENT/ESCALATION 持久化与查询）、`internal/orchestrator`（Run Manager 准入执行 + Work Queue 业务键幂等/指数退避/身份分片 + 审批回环）、`internal/policy`（Site Policy/高风险审批）、`internal/vault`（解引用/Redactor）全部真实落地；**残余子 gate**：daemon 装配的 `ReplayRunner` 仍为无驱动占位（真实浏览器回放待传输驱动装配），集成/e2e 以注入 fake/契约路径回放器验证接线语义（RunManager 端口可注入，同 e2e `replay_gate_test.go` 先例）。(b) M1 `replay-interpreter-zero-token` ✅ 已实现并归档（2026-07-11，`internal/interpreter` + `RunResult.AssertZeroTokens`）。(c) M2 `self-heal-tiered` ✅ 已实现并归档（2026-07-11，`internal/selfheal` detached 路由 + `WithBudgets` 护栏参数化注入点）。结论：6.2–6.6 全部解锁，按 fake 回放器/契约路径执行；接口衔接零偏差（Work Queue item 形状与消费边界与其 spec 冻结语义一致，行↔run_id 关联经装配层 RunFinishedListener + 身份分片串行 FIFO 回填，不改对方契约）。
- [x] 6.2 （gate: 6.1a）真实 Work Queue 与 Run 接线：入队接口/消费衔接/run-model 查询替换 fake，契约测试锁定 item 形状 `{skill_ref, inputs, priority}` + 业务键透传、消费经 Run Manager 过准入门、行↔`run_id` 关联回填；完成标准：入队→消费→Run 创建→行状态回填 集成测试通过（`go test -tags=integration`）。
- [x] 6.3 （gate: 6.1a）身份分片/护栏/审批集成：多身份并行每身份内串行、批次声明与 policy 权威取较严、`_identity` 别名透传为 Run identity（零解引用）、高风险行导向 `NeedsApproval` 且不阻塞其余行；完成标准：spec batch-execution「身份分片与速率护栏复用」「写动作安全（R13）」对应 scenario 集成测试通过。
- [x] 6.4 （gate: 6.1a+b+c）批量自愈边界集成：detached 路由 `default_healer`（缺省 `fable-5`）、批次预算硬上限真实生效、一次修复全批受益（回写升版发布后后续行新版本直接命中）、暂缓下发窗口、混版本行审计；完成标准：spec batch-execution「批量自愈边界与预算硬上限（R12）」「一次修复全批受益」对应 scenario 集成测试通过。
- [x] 6.5 daemon 装配替换占位：`internal/batch` 占位 `New()` 替换为真实实现并注入依赖（队列/run-model/registry），不改 `daemon.Component` 接口与注册机制；完成标准：`go build ./...` 通过、组件按序启动、`/statusz` 呈现 batch 真实状态。依赖 6.2。
- [x] 6.6 （gate: 6.1 全部满足）SC10 e2e：对一个 published 技能——生成模板（CSV 与 XLSX 各一）→ 填 N 行（含构造非法行/重复业务键行/`_identity` 行）→ 导入（非法行拦截、错误报告修正重传）→ dry-run → 批量执行（身份分片 + 断点续跑注入中断）→ 汇聚统一 schema → 人为使部分行失败 → 重试模板导出再导入重跑成功；全程逐行 `token_cost == 0` 断言 + 批次账目为 0；完成标准：spec batch-execution「M4 里程碑验收（SC10 批量闭环）」两个 scenario 全部通过（`go test -tags=integration`）。

## 7. Parallelization Plan

- [x] 7.1 主 agent 顺序完成第 1 节（包骨架 + 列模型）作为**包内共享 gate**：核心共享类型、注入接口面、保留列常量与列模型是四个切片的共同契约；gate 未冻结前不并发。不并发。
- [x] 7.2 gate 通过后并发派发四个独立切片：sub-agent A = 第 2 节（模板生成，内部 2.1→2.2→2.3）、sub-agent B = 第 3 节（导入校验，内部 3.1→3.2→3.3，3.4 可插空）、sub-agent C = 第 4 节（簿记与调度，内部 4.1→4.2→4.3，4.4 可插空）、sub-agent D = 第 5 节（汇聚导出，内部 5.1→5.2/5.3）；共享上下文文件：proposal.md、design.md、specs/{parameter-template,batch-execution}/spec.md、`pkg/skillpkg/types.go`、`internal/registry/registry.go`、orchestration-governance 的 specs/{orchestrator,run-model,policy}/spec.md、self-heal-tiered 的 specs/self-heal/spec.md、蓝图 11；允许编辑范围：A 限 `internal/batch/template*`、B 限 `internal/batch/import*`/`validate*`、C 限 `internal/batch/store*`/`dispatch*`/`budget*`、D 限 `internal/batch/aggregate*`/`export*`，均禁止改 1.1/1.2 冻结的共享类型与注入接口（需改先回主 agent 决策）；预期产出：实现 + 对应 scenario 单测（fake/stub 依赖）；主 agent 汇总方式：合并后统一 `go build ./... && go test ./internal/batch/...` 解决冲突，2.1↔3.1（模板往返自洽）与 5.3↔3.1（重试模板再导入）两处跨切片联测由主 agent 汇总补齐。
- [x] 7.3 跨 change 实施 gate（如实标注，与 6.1 对应；2026-07-12 复核：M1/M2/M4 均已实现归档，第 6 节全部解锁——真实浏览器驱动仍缺席，集成/e2e 以 fake BrowserNode/注入回放器走契约路径）：本 change 第 1–5 节纯逻辑切片**无 M1/M2/M4 实现依赖，可立即动工**（列模型/生成/解析/校验/簿记/流控/汇聚全部基于 M0 已实现的 skillpkg/registry + fake 队列/Run/heal 计量）；第 6 节按 gate 解锁——6.2/6.3 依赖 `orchestration-governance` 实现、6.4 additionally 依赖 `replay-interpreter` 与 `self-heal-tiered` 实现、6.6（SC10 e2e）依赖三者全部落地；gate 满足顺序不确定时按 6.2→6.3 先行、6.4 后接，6.5/6.6 由主 agent 顺序完成（涉及 daemon 装配与 e2e 环境，不并发）。
- [x] 7.4 测试矩阵起草可由 sub-agent 先行完成：导入破坏用例分类（删注释/改表头/剥 `_schema`/Excel 改型）× 期望行为、校验边界用例（类型×必填×默认×范围×枚举矩阵）、预算边界用例（批次级×每 Run 级先触）、断点续跑崩溃点枚举、不变量守护用例枚举；主 agent 审核后纳入各切片与第 8 节。

## 8. Architecture Verification

- [x] 8.1 不变量 I-4/I-1 静态校验：lint/static check 断言 `internal/batch/**` 不 import `internal/cognition`、任何 Agent 适配器、LLM SDK、`internal/interpreter`（回放经编排不直连）与任何驱动库；对队列/Run/heal 的调用点仅经 1.1 冻结的注入接口；对应 design「Boundaries and Ownership」无调用边清单。可由 sub-agent 并发实现。
- [x] 8.2 不变量 I-4 守护测试（Token）：模板生成与导入校验全程零 LLM/Cognition 调用（fake 计数器断言）；正常路径批次逐行 `token_cost == 0` 且批次账目断言为 0（gate 同 6.2，落地前以 fake Run 记录先行）；含 L2 自愈行的批次——heal token 只出现在 heal 账目（源自 cognition 审计计量）、全部行回放 `token_cost` 仍为 0、分账呈现；对应 spec parameter-template「模板与导入全程零认知调用（I-4/I-6）」、spec batch-execution「批量正常路径零 Token（I-4）」。
- [x] 8.3 不变量 I-5 守护测试（机密否定用例）：含 `%vault:...%` 技能的 CSV/XLSX 模板全文扫描无机密明文、只见 `_identity` 别名；错误报告/汇聚/三格式导出/重试模板出口扫描无明文；`internal/batch` 零解引用调用（静态 + 运行时断言）；对应 spec parameter-template「机密不进模板（I-5 身份别名列）」、spec batch-execution「结果汇聚统一 schema」脱敏 scenario。可由 sub-agent 并发实现。
- [x] 8.4 不变量 I-6 守护测试：`cognition.adapters` 为空且无任何 LLM 密钥环境——模板生成→导入→批量执行→汇聚导出全流程完整可用、LLM 调用次数为 0；需要认知级自愈的行经 human fallback 升级人工并标记、其余行照常、进程不崩溃（gate 同 6.4，落地前以 fake 先行）；对应 spec batch-execution「人触发无 Agent 全流程（I-6）」。
- [x] 8.5 业务键去重与幂等验证（R13）：同批重复键 `skipped`；键透传后跨重试/续跑/重入队无重复副作用（含写动作技能用例）；未指定键不隐式去重；高风险行导向审批且不阻塞其余行（gate 同 6.3）；对应 spec parameter-template「业务键去重」、spec batch-execution「写动作安全（R13）」。
- [x] 8.6 dry-run 验证：通过后放量且 dry-run 行不重复执行；失败不放量、停批产出报告；对应 spec parameter-template「dry-run 放量门槛」、design D7。可由 sub-agent 并发实现。
- [x] 8.7 断点续跑验证：注入中断/崩溃——已终态行不重复执行、pending 行对账重入队、无丢行、簿记写失败降级不影响结果、迁移不触既有表；对应 spec batch-execution「批次簿记与断点续跑」、design Risks（崩溃窗口）。
- [x] 8.8 部分失败与重试闭环验证：单行失败其余继续、部分成功汇聚、硬风控暂停整批升级人工且处置后可恢复、失败行重试模板导出→再导入→重跑成功（SC10 "部分失败可重试"）；对应 spec batch-execution「失败隔离与硬风控暂停」「导出与失败行重试模板」。
- [x] 8.9 一次修复全批受益验证（R12）：某行自愈回写升版发布后后续行解析新版本直接命中不再触发同漂移自愈；自愈进行中暂缓同批下发、终结恢复；混版本批次行级 `version` 审计可见；批次预算耗尽后续需认知自愈的行 failed 不发请求；版本 io 与批次列 schema 不兼容的防御路径（行"模板过期"failed 并告警）；gate 同 6.4，落地前以 fake heal/registry 先行；对应 spec batch-execution「一次修复全批受益」「批量自愈边界与预算硬上限（R12）」、design D4/D8/Risks。
- [x] 8.10 契约测试（跨 change 接口锁定）：Work Queue item 形状与业务键透传、消费经 Run Manager 过准入门（对齐 orchestration spec「Work Queue 批量基础设施」边界句）；run-model Run 记录/HEAL_EVENT 读取回填闭环（`_status`/`_heal`/`_run_id`/token 事实单源）；导入校验与解释器入口校验双层一致性（同一行导入通过 ⇒ 解释器校验必通过，design D11）；模板生成→导入往返自洽（示例行全过）；对应 design D2/D11/D12。可由 sub-agent 并发实现。
- [x] 8.11 回滚验证：daemon 装配还原 `internal/batch` 占位 Service 后 `go build ./...` 与既有测试全绿；撤除实现无 proto/接口/config/既有表副作用；已写 BATCH/BATCH_ROW 与导出文件按存储契约保留可查；对应 design Migration Plan。
- [x] 8.12 SC10 e2e 验收（gate 同 6.6）：spec batch-execution「M4 里程碑验收（SC10 批量闭环）」端到端与含自愈变体两个 scenario 全部通过，验收报告记录批次 Token 账目、行状态分布与重试闭环证据。
