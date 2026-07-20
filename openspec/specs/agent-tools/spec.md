# agent-tools Specification

## Purpose
TBD - created by archiving change mcp-agent-interface. Update Purpose after archive.
## Requirements
### Requirement: 高层工具 explore_task（零决策认知泵）

`agent-tools` SHALL 提供 `explore_task` 工具：入参 `intent`（NL 意图，必填）、`target?`（目标站点）、`output_schema?`（期望产出结构）、`constraints?`（`site_policy` / `budget_tokens` 预算）、`save_as?`（结晶技能名），返回 `result, skill_ref, run_id, cost`（蓝图 06 §2/§4.1）。实现 MUST 是零决策的机械泵：基于 `explore` 既有原语（探索 Run 创建 / observe / act / extract / MarkStep / Complete）逐步推进，每一步"做什么"的决策 MUST 经 `cognition.Router.Dispatch` 以既有信封（`plan` / `decide_step` / `validate`）取得结构化返回（`SubTasks` / `ActionDecision` / `VerdictWithReason`），每次 act/extract MUST 1:1 对应一条 Agent 返回的结构化决策；泵自身 MUST NOT 含任何目标拆解、元素选择或达成判定的启发式（I-6：思考在 Agent 侧）。路由复用既有在场性语义：attached（经 MCP 会话发起）回发起 Agent，detached 走 `cognition.default_explorer`；无任何驱动且发起会话不支持反向请求时 MUST 返回结构化错误（指引改用低层工具姿势），MUST NOT 阻塞。`save_as` 提供时 MUST 经既有 Complete → 结晶 → registry 入库链路产出 `skill_ref`；`constraints.budget_tokens` 达到上限时 MUST 停止泵送并返回 `BUDGET_EXCEEDED`（已完成部分与 `run_id` 一并返回）。`cost` MUST 汇总自 cognition 审计计量（Token 只发生在 Agent 侧，I-4）。

#### Scenario: 首次探索结晶技能（旅程 A）

- **WHEN** Agent 调用 `explore_task` 携带意图、`output_schema`、预算与 `save_as`，其决策经 Cognition Port 逐步返回并推进到目标达成
- **THEN** 返回符合 `output_schema` 的 `result`、结晶产出的 `skill_ref`、`run_id` 与非零 `cost.tokens`，且 `cost` 与 cognition 审计计量一致

#### Scenario: 泵的每步动作源自结构化决策

- **WHEN** 审计一次 `explore_task` 的完整轨迹
- **THEN** 每次 act/extract 调用均可回溯到一条经 `Router.Dispatch` 取得的结构化决策（`ActionDecision`），不存在泵自行发起的动作

#### Scenario: 无驱动时结构化拒绝而非阻塞

- **WHEN** `cognition.adapters` 为空且发起会话不支持反向认知请求，Agent 调用 `explore_task`
- **THEN** 返回结构化错误指引改用低层工具（`open_session`/`observe`/`act`/`extract`）姿势，不产生任何 LLM 调用、不阻塞

#### Scenario: 预算超限停止泵送

- **WHEN** 探索中认知消耗达到 `constraints.budget_tokens` 上限
- **THEN** 泵停止发起新的认知请求，返回 `BUDGET_EXCEEDED` 与 `run_id`，探索 Run 按放弃语义收尾（轨迹保留供审计）

### Requirement: 高层工具 run_skill（0 Token 承诺，I-4）

`agent-tools` SHALL 提供 `run_skill` 工具：入参 `skill_ref`（必填，可含版本）、`inputs{}`、`identity?`、`tier?`，返回 `result, run_id, heal_events, cost`（蓝图 06 §2/§4.2）。执行 MUST 经 `orchestrator` 的 Run Manager 发起 replay Run（准入 → 会话 → `replay-interpreter` 0 Token 回放），本工具 MUST NOT 直连解释器或驱动库。**0 Token 承诺 MUST 机器强制**：未触发自愈的回放返回 `cost.tokens == 0` 且 `heal_events` 为空数组；返回 `cost.tokens > 0` 时 MUST 附带非空 `heal_events`（每条含失败步、级别、修复说明与版本变化），两者的耦合 MUST 为可断言约束——`cost > 0` 而 `heal_events` 为空属实现缺陷，MUST 被守护测试拒绝。`skill_ref` 不存在返回 `SKILL_NOT_FOUND`；解析到的版本为 `deprecated` 时返回 `SKILL_DEPRECATED`（指引重探索）。`inputs` 校验语义复用 `replay-interpreter` 既有契约（缺必填拒启动、default 填充），校验失败 MUST 以结构化错误指明字段。

#### Scenario: 换参 0 Token 复用（旅程 B）

- **WHEN** Agent 调用 `run_skill("search-and-compare@ecom-x", {query: "机械键盘"})` 且回放未触发自愈
- **THEN** 返回与技能 `output_schema` 同构的 `result`、`run_id`、空 `heal_events` 与 `cost.tokens == 0`

#### Scenario: 自愈发生时 cost 与 heal_events 耦合（旅程 C）

- **WHEN** 回放中某步定位漂移触发自愈修复成功且产生 Agent 侧 Token 消耗
- **THEN** 返回的 `cost.tokens > 0` 且 `heal_events` 非空（含失败步、级别与修复说明），Agent 可见"为什么这次不是 0 Token"

#### Scenario: cost 与 heal_events 解耦被守护测试拒绝

- **WHEN** 守护测试构造"返回 `cost.tokens > 0` 但 `heal_events` 为空"的返回值
- **THEN** 断言失败并暴露该实现缺陷（I-4 可见性约束）

#### Scenario: deprecated 技能拒绝回放

- **WHEN** `run_skill` 解析到的技能版本状态为 `deprecated`
- **THEN** 返回 `SKILL_DEPRECATED` 语义码，指引 Agent 改用 `explore_task` 重探索

### Requirement: 技能检索与查看工具（Skills 对齐发现）

`agent-tools` SHALL 提供三个只读工具（全程确定性、零 LLM 调用）：**`search_skills`**——入参 `query`、`site?`，经 `skill-registry` 的枚举读接口取得技能清单，对 manifest 发现字段（`name`/`description`/`when_to_use`/`site`）做确定性关键词匹配，按匹配度与 `trust_score` 排序，返回 `[{skill_ref, desc, trust, io_schema}]`；结果 MUST 只含发现所需信息（manifest 摘要 + `io` schema），MUST NOT 含动作图/定位器内部细节（蓝图 06 §3"动作图对 Agent 不可见"）；语义理解归 Agent 侧（Agent 按 `description`/`when_to_use` 决定用哪个技能），底座只做确定性匹配。**`get_skill`**——入参 `skill_ref`、`version?`（缺省当前 published），经 registry `GetVersion` 返回技能定义供 Review。**`diff_skill`**——入参 `skill_ref` 与版本对，经 registry `GetDiff` 返回节点级结构化 diff。三个工具的全部返回值 MUST 脱敏：机密仅以 `%vault:...%` 占位出现（技能包契约已保证，出口 MUST 复核不引入明文）。

#### Scenario: 语义检索命中技能

- **WHEN** Agent 调用 `search_skills("电商比价 ecom-x")` 且注册表中存在 `search-and-compare@ecom-x`（其 `when_to_use` 覆盖比价场景）
- **THEN** 返回列表包含该技能的 `{skill_ref, desc, trust, io_schema}`，按匹配度与 `trust_score` 排序，且全程零 LLM 调用

#### Scenario: 检索结果不暴露动作图

- **WHEN** 检查 `search_skills` 返回的任一条目
- **THEN** 只含 manifest 摘要与 `io` schema，不含 `action_graph`/`target_locators` 等内部细节

#### Scenario: 查看技能定义与版本 diff

- **WHEN** Agent 依次调用 `get_skill(skill_ref)` 与 `diff_skill(skill_ref, "1.0.0", "1.0.1")`
- **THEN** 分别返回该技能当前 published 版本的定义与两版本间的节点级结构化 diff，全部机密仅以 `%vault:...%` 占位出现

#### Scenario: 检索不存在的站点返回空集

- **WHEN** `search_skills` 以无任何技能匹配的 `query`/`site` 调用
- **THEN** 返回空列表（而非错误），Agent 可据此转向 `explore_task`

### Requirement: 批量工具 generate_template 与 run_batch

`agent-tools` SHALL 提供批量双工具（蓝图 06 §2 / 11 §7），薄封装 `batch-parameter-template` 的进程内 Go 能力面，MUST NOT 重复实现模板生成/导入校验/批量调度本体：**`generate_template`**——入参 `skill_ref`、`format`（`csv | xlsx`），返回模板文件引用；技能含机密时模板不出机密列（由 batch 能力保证，本工具 MUST 透传该语义不削弱）。**`run_batch`**——入参 `skill_ref`、`file`（已填参数表格引用）、`identity_policy?`，返回 `batch_id, summary, export_ref`；导入校验失败时 MUST 把逐行错误报告作为结构化明细返回（行号+列+原因），MUST NOT 折叠为自由文本。批量正常路径 MUST 全程 0 Token（I-4/I-6）：`summary` MUST 含批量账目（成功/失败/跳过行数、发生自愈的行数与批次 heal token 汇总），使"自愈另计"对 Agent 可见。两工具 MUST 同样可经本地程序化面无 Agent 调用（人触发批量，I-6）。

#### Scenario: 生成参数模板

- **WHEN** Agent 调用 `generate_template("search-and-compare@ecom-x", "xlsx")`
- **THEN** 返回按该技能 `io.inputs` 生成的模板文件引用，全程零 LLM 调用

#### Scenario: 批量执行返回统一形状

- **WHEN** Agent 以填好的表格调用 `run_batch`，全部行回放成功且无自愈
- **THEN** 返回 `batch_id`、含"N 行成功、0 自愈、heal token 为 0"账目的 `summary` 与结果导出引用 `export_ref`

#### Scenario: 导入校验失败返回逐行报告

- **WHEN** `run_batch` 的表格中存在类型错误与缺必填的行
- **THEN** 返回结构化逐行错误报告（行号+列+原因），不入队执行任何行

#### Scenario: 批量自愈账目可见

- **WHEN** 批量中某行触发认知级自愈
- **THEN** `summary` 的账目呈现发生自愈的行数与批次 heal token 汇总，正常行的回放计量仍为 0

### Requirement: 低层工具 open_session 与 close_session

`agent-tools` SHALL 提供显式会话管理双工具（蓝图 06 §2）：**`open_session`**——入参 `domain`、`identity?`、`tier?`，经 `explore` 既有探索 Run 会话模型创建低层会话（绑定隐身浏览器会话与录制上下文），返回 `session` 引用；后续 `observe`/`act`/`extract` 调用 MUST 归属该会话且进入其录制上下文。**`close_session`**——入参 `session`、`save_as?`：携带 `save_as` 时 MUST 走既有 Complete → 结晶链路（返回结晶产出的技能引用或结晶失败原因）；未携带时 MUST 按放弃语义收尾（不结晶、轨迹保留供审计、释放浏览器会话）。会话 MUST 显式释放浏览器资源；`mcp-server` 组件 Stop 时未关闭的低层会话 MUST 按放弃语义安全收尾。

#### Scenario: 打开会话并驱动原语

- **WHEN** Agent 调用 `open_session("ecom-x.example")` 后以返回的 `session` 调用 `observe`
- **THEN** `observe` 归属该会话执行并进入其录制上下文

#### Scenario: 关闭会话并结晶

- **WHEN** Agent 逐步驱动完成流程后调用 `close_session(session, save_as: "my-flow@ecom-x")`
- **THEN** 录制轨迹经既有结晶链路产出技能并返回其引用，浏览器会话被释放

#### Scenario: 无 save_as 关闭按放弃收尾

- **WHEN** Agent 调用 `close_session(session)` 未携带 `save_as`
- **THEN** 不触发结晶，轨迹保留供审计，浏览器会话被释放

### Requirement: 低层工具 observe、act 与 extract（explore 原语 inbound 暴露）

`agent-tools` SHALL 把 `explore` 既有三原语暴露为低层工具，MUST NOT 修改原语本体、MUST NOT 在暴露层附加任何决策逻辑：**`observe`**——入参 `session`、`instruction?`、`modalities?`，返回多模态上下文（截图 / AX-tree 含稳定 `ref` / DOM 摘要，可选 OCR/坐标通道）与候选动作列表，候选动作中的可变输入 MUST 以 `%变量%` 占位呈现（便于 Agent 安全审阅后再 `act`）；采集本身 MUST 0 Token（消耗 Token 的是 Agent 拿到上下文后的推理，发生在 Agent 侧，I-4/I-6）。**`act`**——入参 `session` 与 `ref`（observe 返回的元素引用）或语义动作描述，动作类型 MUST 限于既有拟人原语白名单，机密文本 MUST 经 `secretRef`（`%vault:...%`）传递，返回页面新状态摘要。**`extract`**——入参 `session`、`schema`，按 schema 确定性抽取结构化数据，MUST 0 Token。三工具经 MCP 面与程序化面行为 MUST 一致。

#### Scenario: observe 返回多模态上下文与占位候选

- **WHEN** Agent 调用 `observe(session)`
- **THEN** 返回含截图、AX-tree（含 `ref`）、DOM 摘要的多模态上下文与候选动作列表，候选中的可变输入以 `%变量%` 占位表示，且底座侧 LLM 调用计数为 0

#### Scenario: act 以 ref 执行拟人动作

- **WHEN** Agent 以 `observe` 返回的 `ref` 调用 `act` 执行点击
- **THEN** 动作经既有拟人原语执行并返回页面新状态摘要，该步进入会话录制上下文

#### Scenario: act 拒绝白名单外动作

- **WHEN** `act` 请求一个不在拟人原语/语义动作白名单内的动作类型
- **THEN** 调用被拒绝并返回结构化错误，不执行任何浏览器操作

#### Scenario: extract 按 schema 抽取且 0 Token

- **WHEN** Agent 携带字段 schema 调用 `extract(session, schema)`
- **THEN** 返回符合 schema 的结构化数据，底座侧 LLM 调用计数保持为 0

### Requirement: 低层工具 approve（审批与升级处置回环）

`agent-tools` SHALL 提供 `approve` 工具：入参 `run_id`、`decision`（`approve | reject`）、`comment?`，经 `orchestration-governance` 的内部 approve/resume 机制处置处于 `NeedsHuman`/`NeedsApproval` 的 Run，MUST NOT 自建审批状态或绕过 Run 状态机：`approve` 决定使 Run 恢复执行（返回 `resumed: true`），`reject` 使 Run 终止（返回 `resumed: false` 与终态）；处置结果 MUST 落入对应 ESCALATION 审计（由 orchestration 能力承载）。对不存在或不处于待批状态的 `run_id`，MUST 返回结构化错误。`approve` MUST 可经本地程序化面无 Agent 调用（人直接处置，I-6）。

#### Scenario: 审批通过恢复 Run

- **WHEN** 某 Run 因硬挑战返回 `NEEDS_HUMAN` 后，人处理完验证码并调用 `approve(run_id, "approve")`
- **THEN** Run 恢复执行并返回 `resumed: true`，处置结果进入 ESCALATION 审计

#### Scenario: 审批拒绝终止 Run

- **WHEN** 对一个待批高风险动作调用 `approve(run_id, "reject")`
- **THEN** Run 迁移到失败终态并返回 `resumed: false`，会话资源被释放

#### Scenario: 非待批 Run 返回结构化错误

- **WHEN** 对一个已成功结束的 `run_id` 调用 `approve`
- **THEN** 返回指明该 Run 当前状态的结构化错误，不产生任何状态变更

### Requirement: 工具面 Token 边界（I-4）

工具面的 Token 边界 MUST 全景可断言：`run_skill`/`run_batch`/`search_skills`/`get_skill`/`diff_skill`/`generate_template`/`observe`/`act`/`extract`/`open_session`/`close_session`/`approve` 的执行路径 MUST 零 LLM/Cognition Port 调用；工具面中唯一允许经 `cognition.Router.Dispatch` 发起认知请求的调用点是 `explore_task` 的认知泵（自愈的认知调用点在 `self-heal` 能力内，不在本工具面）。`internal/agenttools` 对 `internal/cognition` 的依赖 MUST 收敛在 `explore_task` 实现单元，其余工具实现单元与 `internal/mcpserver` MUST 无该调用边（静态校验守护）。全部工具返回的 `cost` 语义 MUST 统一：`cost.tokens` 只计外部 Agent 侧经 cognition 审计的用量，底座自身组件恒为零。

#### Scenario: 除 explore_task 外零认知调用边

- **WHEN** 静态检查 `internal/agenttools` 各工具实现单元与 `internal/mcpserver` 的调用点
- **THEN** 经 `Router.Dispatch` 的调用点仅存在于 `explore_task` 泵实现单元，其余工具与 server 无任何 Cognition/LLM 调用边

#### Scenario: 确定性工具运行期零 Token

- **WHEN** 在无任何 Agent 驱动配置的环境依次调用 `search_skills`/`get_skill`/`diff_skill`/`generate_template`/`run_skill`（未触发自愈）
- **THEN** 全部调用正常完成，底座侧 LLM 调用计数为 0，各返回的 `cost`（如适用）为 0

### Requirement: M5 里程碑验收（SC6 三旅程经 MCP 跑通）

本能力 SHALL 满足 M5 里程碑验收（蓝图 SC6）：外部 Agent（含本 AI）仅经 MCP 工具面完成三旅程——**旅程 A**（`explore_task` 或低层姿势探索并 `save_as` 结晶，产出符合期望 schema 的结果与技能）；**旅程 B**（`run_skill` 换参 0 Token 复用，`cost.tokens == 0`、结果同 schema）；**旅程 C**（构造页面漂移后 `run_skill` 触发自愈，返回 `cost` 与非空 `heal_events`，修复回写后再次 `run_skill` 恢复 0 Token）。连同 `generate_template` → `run_batch` 的批量姿势（SC10 的 MCP 呈现）构成 M5 验收报告。

#### Scenario: 旅程 A 经 MCP 探索结晶

- **WHEN** Agent 仅经 MCP 工具面完成一次探索并 `save_as` 结晶
- **THEN** 产出符合期望 `output_schema` 的结果与可检索的 `skill_ref`（`search_skills` 可命中）

#### Scenario: 旅程 B 经 MCP 0 Token 回放

- **WHEN** Agent 经 MCP 调用 `run_skill` 换三组输入复用旅程 A 的技能
- **THEN** 三次回放全部成功、结果同 schema，每次 `cost.tokens == 0` 且 `heal_events` 为空

#### Scenario: 旅程 C 经 MCP 自愈可见并恢复 0 Token

- **WHEN** 人为制造页面漂移后经 MCP 调用 `run_skill`（触发自愈修复并回写），随后再次调用 `run_skill`
- **THEN** 第一次返回非空 `heal_events`（cost 如实呈现），第二次返回 `cost.tokens == 0` 且 `heal_events` 为空

### Requirement: 低层感知工具双面等价投影可信状态
`agent-tools` MUST 将 `observe`/`extract` 的 `PageState`、snapshot/epoch、channel status、safe candidates、blockers、diagnostics 与 provenance 通过 MCP 和 REST 等价暴露，不得在 inbound 层重新分类、丢弃安全字段或附加决策逻辑。

#### Scenario: MCP 与 REST 感知结果等价
- **WHEN** 对同一会话快照分别经 MCP 与 REST 调用 `observe` 或 `extract`
- **THEN** 两面返回相同 snapshot/epoch、semantic code、page state、candidate refs、diagnostics 与 provenance，仅传输包装不同

#### Scenario: 外部 Agent 可只依赖工具结果停止动作
- **WHEN** `observe` 返回 `NEEDS_HUMAN(reason=login_required)` 或 `blocked=true`
- **THEN** 外部 Agent 无需访问内置浏览器或 Computer Use 即可识别阻断，响应中不存在被遮罩背景的可执行候选

### Requirement: 感知工具保持确定性 Token 边界
`observe`、`extract` 及其 MCP/REST 投影 MUST 不调用 cognition/LLM；响应 MUST 提供可断言的 `token_cost=0` 或等价计量证据。

#### Scenario: 多次感知与抽取仍为零 Token
- **WHEN** 外部 Agent 在同一 session 内多次调用 `observe` 和 `extract`
- **THEN** 底座 LLM 调用计数保持为 0，Run 计量不增加认知 Token

### Requirement: Agent 工具完整暴露语义动作与完成状态
`agent-tools` MUST 让外部 Agent 经 MCP/REST 提交 action_id、snapshot/epoch、click/type/select/scroll intent、deadline、wait policy 和 postcondition，并等价返回 ActionOutcome、PageState 与结构化错误；inbound 层不得丢弃 option/distance/container 或把 input complete 改写为 success。

#### Scenario: select option 双面等价
- **WHEN** 外部 Agent 分别经 MCP 与 REST 提交 `select(option.value="x")`
- **THEN** 两面传递相同语义 intent，并返回相同 selected value、input/change event、completion 和 postcondition 状态

#### Scenario: Agent 无需内置浏览器判断动作结果
- **WHEN** action outcome 为 navigation started 但 timeout、side effect unknown
- **THEN** MCP/REST 响应携带足够结构化字段让 Agent 停止自动重试，无需 Codex 内置浏览器或 Computer Use 辅助判断

### Requirement: 工具面动作错误稳定可编程
stale ref、blocked target、not actionable、focus lost、cancelled、timeout、postcondition failed 与 duplicate action MUST 具有稳定 semantic code、action_id、side_effect_state 与 observed epoch。

#### Scenario: stale ref 返回零副作用证据
- **WHEN** Agent 提交过期 epoch/ref
- **THEN** MCP 与 REST 均返回 `ACTION_STALE_REF`、当前 epoch、`side_effect_state=none` 和 input event count 0

