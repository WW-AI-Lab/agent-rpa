# Proposal: replay-interpreter-zero-token

## Why

Agent-RPA 的核心价值主张是"Agent 探索一次（花 Token）→ 结晶为参数化技能 → 之后 0 Token 确定性回放"（蓝图 README / 02 §4）。M0 已冻结技能包契约（`skill-package`），M1 的 `explore-record-crystallize` 产出 `draft` 技能包——但没有回放解释器，技能包只是静态数据：无法验证"能探索成功"是否等于"能确定性复现"，也无法兑现 0 Token 回放的承诺。回放解释器是 M1 垂直切片的最后一环，也是 M2 自愈（`self-heal-tiered`）、M4 批量执行（`batch-parameter-template`）、M5 MCP 接口（`mcp-agent-interface`）的共同上游。

同时，两条架构不变量必须由本组件在运行时机器强制，而非靠约定：**I-4**（回放/批量期底座零 LLM 调用，`token_cost` 可计量且可断言为 0）、**I-2**（技能包只存"做什么"，回放时轨迹/时序按身份画像重新采样——逐帧复刻固定时序本身就是机器人签名）。此外，蓝图 02 §1 / 07 §8 要求技能必须经 Draft→Trialing→Published 三态，其中 Trialing 的**影子回放自测**（用探索期输入做确定性回放、全断言通过才发布）是发布门禁，而这个门禁本身就是回放解释器的第一个消费者。

## What Changes

- **新增 0 Token 回放解释器**（`internal/interpreter/`）：纯确定性引擎，不含任何 LLM 调用——
  - 加载技能包、校验输入变量 schema、在入口一次完成**变量绑定**：`${inputs.*}` / `${<loop-var>.*}` / `${steps.<id>.out.*}`；`%vault:...%` 机密解引用仅注入运行内存，不落日志/结果（I-5）。
  - 遍历 `action_graph` 逐节点解释执行，覆盖全部节点原语：`navigate/click/type/select/scroll/wait/extract/assert` 与控制流 `loop`（over/as/body_entry/collect_into/limit）、`branch`（cond/then/else）、`http`（仅走浏览器自身请求已验证端点，不引入旁路 TLS 层）。
  - 定位按节点 `target_locators` 有序束依 rank 逐个尝试；`extract` 按字段 schema 抽取并累积输出；回放结束按顶层 `output_schema` 汇总产出。
- **拟人执行经行为合成接口占位**：交互原语（click/type/scroll）经 `BehaviorSynthesizer` 接口调用；本变更提供**满足 I-2 的最小占位实现**（回放期每次从时序参数**重新采样**、不复刻探索轨迹），行为合成本体（Bezier/Fitts/lognormal/OS 级注入）属 M3 `behavior-synthesis`，本变更只冻结接口边界并保证"重采样而非复刻"这一不变量可被测试。
- **断言校验 + 自愈挂载点**：每节点断言执行后判定；失败时按断言 `on_fail`（heal|skip|fail）分流。`on_fail=heal` 走 `SelfHealHook` 挂载点——本变更**只定义接口**（把失败步的多模态上下文与意图传出、接回修复后的定位器/判据），不实现 L1/L2/L3（自愈属 M2 `self-heal-tiered`）。无 healer 注册时 `heal` 行为退化为 `fail`（守 I-6：底座无 Agent 仍能完成确定性部分）。
- **新增影子回放门禁**（`internal/interpreter/shadow`）：对 `draft` 技能包用探索期输入做一次纯确定性回放，全部断言通过才把 `status` 迁移到 `published`；失败则回退结晶（补采/重探索），并产出可读的失败报告。这是 SC2/SC7 的可验证发布门禁。
- **新增 token 计量与零断言**：回放/影子回放全程记录 `token_cost`，回放路径不接任何 Cognition Port / LLM 调用；提供在回放完成后断言 `token_cost == 0` 的机制（守 I-4）。
- 不含：LLM 调用、自愈 L1/L2/L3 实现、行为合成本体、批量执行、MCP 接口——分别属 M2/M3/M4/M5 changes。

## Capabilities

### New Capabilities

- `replay-interpreter`: 0 Token 确定性回放解释器——技能包加载与变量绑定（含 Vault 解引用到运行内存）、`action_graph` 遍历与全节点原语执行、控制流（loop/branch）、定位器有序束尝试、extract 与 output_schema 汇总、断言校验、拟人执行经行为合成接口（回放期重采样）、自愈挂载点接口、`token_cost` 计量与零断言。机器强制 I-4/I-2。
- `shadow-replay`: 发布前影子回放门禁——用探索期输入对 `draft` 技能包做确定性回放，全断言通过才迁移到 `published`，失败回退结晶并产出失败报告；`token_cost` 断言为 0。落地 Draft→Trialing→Published 三态门禁（蓝图 02 §1 / 07 §8）。

### Modified Capabilities

（无——`openspec/specs/` 当前为空，本变更全部为新增能力。）

## Architecture Impact

- **依赖（按 capability 名引用）**：
  - `skill-package`（M0，已提案）：本解释器消费其 `action_graph` / `io` / `locators` / `assertions` / 变量绑定语法契约，并调用其状态机迁移规则（draft→trialing→published）完成影子回放门禁。节点原语集合、断言 kind、变量语法必须与该契约逐字对齐，不得引入契约外节点类型。
  - `browser-lifecycle`（M1，已提案）：回放前经其申请隐身会话（身份/传输档），交互原语最终落到 `BrowserNode`（M0 `browsernode-contract`）的拟人交互能力。本变更依赖其会话生命周期与 `BrowserNode` 传输契约，不直接依赖具体驱动库（守 I-1）。
- **接口边界（为下游 change 预留挂载点）**：
  - `SelfHealHook`：自愈挂载点，供 M2 `self-heal-tiered` 注入 L1/L2/L3；本变更只定义接口与失败上下文传递契约。
  - `BehaviorSynthesizer`：行为合成接口，供 M3 `behavior-synthesis` 注入真实生物力学模型；本变更提供满足 I-2（重采样非复刻）的最小占位。
  - `CognitionPort`：本变更**不调用**；仅在文档层标注回放路径与其隔离，以静态/运行时手段保证回放期零 LLM（I-4）。
- **数据模型**：消费 `skill-package` / `skill-registry` 的 SKILL_VERSION.status；本变更不新增持久化实体，运行期结果（绑定后的变量、抽取输出、token_cost、断言结果）为进程内 RunContext，RUN/HEAL_EVENT 持久化留给 M4 `orchestration-governance`。
- **代码位置**：`internal/interpreter/`（解释器、RunContext、token 计量、hook 接口）、`internal/interpreter/shadow/`（影子回放门禁）；行为合成占位与自愈 hook 接口置于 `internal/interpreter/ports.go`（或对应包），本体实现留待下游。
- **测试模式**：纯逻辑单测（变量绑定解析、控制流展开、断言判定、定位器排序尝试）+ 不变量守护测试（`token_cost==0` 断言、重采样非复刻断言）+ e2e（探索→结晶→影子回放 0 Token，对齐蓝图 SC1/SC2）。

## Impact

- 新增代码：`internal/interpreter/`（解释器主体、RunContext、token 计量、`SelfHealHook`/`BehaviorSynthesizer` 接口与最小占位）、`internal/interpreter/shadow/`（影子回放门禁与失败报告）。
- 依赖：`skill-package`（技能包 schema/校验/状态机）、`browser-lifecycle`（会话/`BrowserNode`）。不新增外部第三方依赖（如需，在 design.md 论证）。
- 下游解锁：`self-heal-tiered`（M2，注入 SelfHealHook）、`behavior-synthesis`（M3，注入 BehaviorSynthesizer）、`orchestration-governance` / `batch-parameter-template`（M4）、`mcp-agent-interface`（M5）。
- 无破坏性变更（全新能力）。
