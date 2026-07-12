## Context

Agent-RPA 的范式对调核心是"Agent 探索一次 → 结晶为参数化技能 → 0 Token 确定性回放"（蓝图 README / 02）。M0 已冻结 `skill-package` 契约（技能包 schema/校验/skill-registry 状态机），M1 的 `explore-record-crystallize` 产出 `draft` 技能包，`browser-runtime-lifecycle` 提供隐身会话与 `BrowserNode` 传输。本变更实现 M1 的最后一环——**0 Token 回放解释器**与**发布前影子回放门禁**，从而首次让技能包"可执行"并可验证"能探索成功 ≠ 能确定性复现"。

约束（不可违背）：

- **I-4**：回放/批量期底座零 LLM 调用，`token_cost` 可计量且可断言为 0。
- **I-2**：技能包只存"做什么"；"怎么做"（轨迹/时序）回放时按身份画像重新采样，禁止逐帧复刻。
- **I-1**：交互经 `BrowserNode` 接口，不依赖具体驱动库。
- **I-5**：机密只解引用到运行内存，占位不落日志/结果。
- **I-6**：无 Agent 时底座仍能完成确定性回放。

stakeholders / 下游：`self-heal-tiered`（M2，注入自愈）、`behavior-synthesis`（M3，注入行为合成本体）、`orchestration-governance` / `batch-parameter-template`（M4）、`mcp-agent-interface`（M5）。本变更的接口边界质量直接决定这些下游能否零返工接入。

## Goals / Non-Goals

**Goals:**

- 实现纯确定性回放解释器：加载技能包、入口变量绑定（含 Vault 解引用到运行内存）、遍历 `action_graph`、执行全部节点原语（navigate/click/type/select/scroll/wait/extract/assert）与控制流（loop/branch/http）。
- 定位器有序束尝试、extract 字段抽取、output_schema 汇总、断言校验与 `on_fail` 分流。
- 冻结两个下游接口边界：`SelfHealHook`（自愈挂载点）、`BehaviorSynthesizer`（行为合成），并提供满足 I-2 的最小占位。
- 实现 `token_cost` 计量与零断言机制（守 I-4）。
- 实现影子回放门禁：用探索期输入做确定性回放，全断言通过才 `published`，失败产出报告并回退结晶。

**Non-Goals:**

- 不实现自愈 L1/L2/L3（属 `self-heal-tiered`）；本变更只留 `SelfHealHook` 接口与失败上下文契约。
- 不实现行为合成本体（Bezier/Fitts/lognormal/OS 级注入，属 `behavior-synthesis`）；只提供满足"重采样非复刻"的最小占位。
- 不实现批量执行、参数模板（M4）、MCP 接口（M5）。
- 不新增 RUN/HEAL_EVENT 持久化（留 M4 `orchestration-governance`）；本变更结果为进程内 RunContext。
- 不实现技能包 schema/校验/状态机本体（复用 `skill-package`）。

## Architecture Assessment

### Existing Design Reuse

- **`skill-package`（M0）**：直接复用其技能包结构契约（manifest/io/action_graph/locators/assertions/provenance）、节点原语集合、断言 kind、变量绑定语法（`${inputs.*}`/`${<loop-var>.*}`/`${steps.<id>.out.*}`/`%vault:...%`）与 skill-registry 状态机（draft→trialing→published→deprecated）。解释器 MUST NOT 定义契约外节点类型或断言 kind；影子回放的状态迁移 MUST 经其状态机执行，不自建状态字段。
- **`browser-runtime-lifecycle`（M1）+ `browsernode-contract`（M0）**：复用其隐身会话申请与 `BrowserNode` 拟人交互能力（humanClick/humanType 等，蓝图 04 §4）；解释器不直接依赖任何驱动库（守 I-1）。
- **Vault**：复用 M0/后续 vault 能力的解引用接口；本变更只保证"解引用仅入运行内存"的调用纪律，不实现 Vault 存储本体。
- **测试模式**：沿用 AGENTS.md 纯逻辑单测约定（变量绑定、控制流展开、定位器排序、断言判定必须有单测）与不变量守护测试。

无法复用、需本变更新建的：解释执行引擎本身、RunContext、token 计量、两个下游 hook 接口、影子回放门禁编排——这些是回放能力的本体，蓝图无既有实现。

### Boundaries and Ownership

- **capability 归属**：`replay-interpreter`（解释执行引擎）、`shadow-replay`（发布门禁编排，薄层，复用解释器）。代码位置 `internal/interpreter/` 与 `internal/interpreter/shadow/`。
- **调用关系**：`shadow-replay` → `replay-interpreter` → (`browser-lifecycle` 会话 → `BrowserNode`) + (`BehaviorSynthesizer` 占位) + (`SelfHealHook`，可空)。回放路径与 `CognitionPort` **无调用边**（守 I-4）。
- **状态/数据所有权**：运行期状态（绑定变量、迭代变量、步输出、抽取累积、token_cost、断言结果）由进程内 `RunContext` 拥有，回放结束即释放（机密随之清除）。技能状态（status）所有权在 skill-registry，本变更只请求其状态机迁移。
- **失败/取消/超时/资源释放**：节点级失败依断言 `on_fail` 分流（fail 中止 / skip 跳过 / heal 移交 hook）；`wait` 节点超时即断言失败；会话与其资源在回放结束或中止时经 `browser-lifecycle` 释放；机密内存在 RunContext 结束时清零。并发：单次回放内 `action_graph` 顺序执行（含 loop 顺序迭代），跨回放实例互不共享 RunContext。

### Options and Rationale

- **解释器 vs 编译为可执行代码**：选择**树遍历解释器**。技能包是数据契约、需支持运行时自愈回写与热更新，编译方案会牺牲可 diff/可自愈性且增加构建复杂度。解释器天然确定性、易于插桩 token 计量、易于单测。
- **行为合成占位放在本变更 vs 等 M3**：选择**本变更定义 `BehaviorSynthesizer` 接口 + 最小占位**。若不占位，交互原语无处落地、I-2 无法在 M1 被测试；占位实现"每次从时序参数重采样"即可让"重采样非复刻"这一不变量在 M1 就有守护测试，M3 只替换实现不改接口。
- **自愈挂载点放在本变更 vs 等 M2**：选择**本变更只定义 `SelfHealHook` 接口 + 失败上下文契约**，不实现分级逻辑。理由：断言 `on_fail=heal` 是契约已存在的分流，解释器必须有落点；把接口边界与 M2 解耦可让 M2 独立实现 L1/L2/L3。未注册时退化为 `fail`，守 I-6 且不静默吞错。
- **token_cost 零断言的实现手段**：选择**运行时计量 + 回放路径不注入 CognitionPort 依赖**双保险。回放器构造时不接受 Cognition/LLM 依赖（编译期隔离），同时 RunContext 记录 token_cost 供运行时断言（防御未来误接）。相比"仅靠代码审查约定"，双保险让 I-4 可被自动化测试守护。

### Quality Attributes

- **可测试性**：所有节点原语、控制流、绑定、断言均为纯确定性逻辑，可离线单测（用 fake `BrowserNode`）；不变量（token_cost==0、重采样非复刻）转为断言测试。
- **可观测性**：RunContext 记录每节点执行结果、命中定位器、断言判定、token_cost，供影子回放失败报告与后续 M4 审计消费。
- **安全（I-5）**：机密解引用仅入运行内存；日志/报告/产出脱敏，只见 `%vault:...%`；RunContext 结束清零。
- **可靠性/性能**：0 Token 路径无网络 LLM 往返，回放延迟只受浏览器动作与重采样时序约束；`http` 节点仅走浏览器自身请求，不引入旁路 TLS 层（守蓝图 03 JA4 一致性）。
- **可维护性**：解释器与两个 hook 接口分离，下游 M2/M3 替换实现不改解释器主体。

### Complexity and Exceptions

- 新增两个接口抽象（`SelfHealHook`/`BehaviorSynthesizer`）属**当前真实复杂度**：断言 heal 分流与交互原语落点在 M1 就必须存在，非投机性未来设计。控制方式：接口保持最小面（healer 只收失败上下文/返修复结果；synthesizer 只收动作意图+behavior_hint/执行重采样动作）。验证方式：占位实现的守护测试 + 下游 change 的契约测试。回滚方式：接口未被外部消费前可整体撤除本变更目录，无持久化副作用。
- 不新增外部第三方依赖；不新增持久化存储；不新增跨进程协议（复用既有 `BrowserNode` gRPC 与 Vault 接口）。

## Decisions

- **D1：解释器为纯确定性树遍历引擎，构造期不接受任何 LLM/Cognition 依赖。** 替代方案：允许回放期可选调用 Cognition 做"轻推理"——否决，直接违反 I-4。
- **D2：`SelfHealHook` 与 `BehaviorSynthesizer` 作为接口在本变更冻结，本体留 M2/M3。** 替代方案：等 M2/M3 一起做——否决，会阻塞 M1 垂直切片闭环且 I-2 无法在 M1 被守护。
- **D3：未注册 healer 时 `on_fail=heal` 退化为 `fail`。** 替代方案：退化为 `skip`——否决，会静默吞错、掩盖回放不可复现问题；`fail` 更诚实且守 I-6。
- **D4：影子回放复用 `replay-interpreter` 而非独立引擎，状态迁移经 skill-registry 状态机。** 替代方案：影子回放自建轻量执行——否决，会造成"门禁通过的执行"与"真实回放"行为分叉，破坏 SC2 的验证意义。
- **D5：token_cost 采用编译期隔离 + 运行时计量双保险。** 替代方案：仅运行时计量——保留但不够，加编译期隔离防止未来误接 LLM 依赖。

## Risks / Trade-offs

- [占位行为合成过于简单，可能让 M1 e2e 在强检测站点被拦] -> M1 影子回放门禁只验证"确定性复现 + 断言通过 + token_cost=0"，抗检测强度验收在 M3；占位只需满足 I-2 重采样语义，不承诺过检测。
- [`SelfHealHook`/`BehaviorSynthesizer` 接口面在 M2/M3 实现时可能需要调整] -> 接口保持最小面并只传必要上下文；接口变更走各自 change 的 `design.md` 论证，本变更提供守护测试锁定语义契约。
- [Vault 解引用若被日志中间件意外记录会泄漏机密] -> 机密值包装为脱敏类型，日志/报告只输出占位；加 I-5 否定用例测试（断言产出/日志中不含明文）。
- [`http` 节点若被误用为旁路 TLS 请求会破坏指纹一致性] -> 限制 `http` 只经浏览器自身请求已验证端点，回放器不提供独立 HTTP client；文档与校验双重约束。
- [loop/branch 的确定性求值若引入非确定性来源（时间/随机）会破坏可复现] -> 控制流求值只依赖绑定变量与页面状态，随机仅允许出现在行为合成时序（且不影响断言结果）。

## Migration Plan

全新能力，无存量迁移。部署即随 `praxisd` 二进制包含 `internal/interpreter/`。回滚：本变更未被下游消费前，可整体移除 `internal/interpreter/` 与 `internal/interpreter/shadow/`，无数据库 schema 变更、无持久化副作用；技能包状态机由 skill-registry 拥有，回滚解释器不影响已存技能数据。

## Open Questions

- `wait` 节点的超时上限与 `behavior_hint.importance` 对重采样停顿的映射系数，M3 `behavior-synthesis` 明确前先用保守默认值，不阻塞本变更。
- 影子回放失败报告的持久化位置（进程内 vs 落 registry），M4 `orchestration-governance` 定义审计存储前，本变更先返回结构化对象，由调用方决定是否落盘。
