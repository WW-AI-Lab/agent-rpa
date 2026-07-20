# mcp-server Specification

## Purpose
TBD - created by archiving change mcp-agent-interface. Update Purpose after archive.
## Requirements
### Requirement: inbound MCP Server 组件与占位替换

`mcp-server` SHALL 以真实组件替换 `internal/cognition/mcpstub.go` 的 `MCPServerStub` 骨架桩（其文件头注释明文的"可整体替换边界"）：组件名保持 `mcp-server`、实现 `daemon.Component`（`Name`/`Start`/`Stop`）并在 daemon 装配点占位替换接入，MUST NOT 修改 `daemon-runtime` 的组件生命周期机制。`Start` MUST 完成监听（默认 loopback HTTP，可配置 UDS）并注册全部工具后才返回成功；监听失败 MUST 返回错误（由 daemon 按既有语义中止启动）。`Stop` MUST 关闭监听、终结全部在场 MCP 会话并清空会话表。配置 MUST 消费 M0 `config` 预留的 `adapters` 顶层占位段（如 `adapters.mcp` 子段：启用开关与监听端点），MUST NOT 新增 config 顶层段；监听端点默认约束为 loopback/UDS，非本机监听属 M6 `service-mode-multinode` 范围。显式禁用（`adapters.mcp.enabled: false`）时组件 MUST 照常注册且 `Start` 成功但不监听，`praxisd` 全部确定性能力不受影响。

#### Scenario: 默认启动监听并注册工具

- **WHEN** `praxisd` 以缺省配置启动
- **THEN** `mcp-server` 组件在 loopback 端点完成监听，MCP 工具清单可被 client 枚举，`GET /statusz` 的 `components` 列表中 `mcp-server` 状态为 `running`

#### Scenario: 禁用时确定性能力不受影响

- **WHEN** 配置 `adapters.mcp.enabled: false` 并启动 `praxisd`
- **THEN** 进程正常启动、`mcp-server` 组件不监听任何端点，回放/批量等确定性能力照常可用（I-6）

#### Scenario: 监听失败中止启动

- **WHEN** 配置的监听端点被占用导致 `Start` 失败
- **THEN** daemon 按既有语义记录错误、逆序停止已启动组件并以非零退出码退出

#### Scenario: Stop 释放监听与会话

- **WHEN** `praxisd` 收到 `SIGTERM` 进入优雅停止
- **THEN** `mcp-server` 关闭监听、终结在场 MCP 会话并清空会话表，无资源泄漏

### Requirement: 工具注册单一入口与可发现性

`mcp-server` SHALL 提供工具注册的单一入口：`agent-tools` 定义的全部工具（高层 `explore_task`/`run_skill`/`search_skills`/`get_skill`/`diff_skill`/`generate_template`/`run_batch` 与低层 `open_session`/`close_session`/`observe`/`act`/`extract`/`approve`）MUST 经同一注册点注册，每个工具 MUST 携带对 Agent 可见的元数据：工具名、语义描述（何时使用）、输入参数 JSON schema、返回形状描述。MCP 协议面（tools/list、tools/call）与本地 REST 程序化面 MUST 消费同一注册表（工具语义单源），两面暴露的工具集合与参数 schema MUST 一致；新增/修改工具语义 MUST 只发生在 `agent-tools` 侧，`mcp-server` MUST NOT 内嵌任何业务逻辑。

#### Scenario: 工具清单对 Agent 可发现

- **WHEN** MCP client 连接后请求工具清单
- **THEN** 返回全部 13 个工具，每个含工具名、语义描述与输入参数 JSON schema，Agent 可据此语义决定调用哪个工具

#### Scenario: 双面工具集合一致

- **WHEN** 分别经 MCP tools/list 与本地 REST 面枚举工具
- **THEN** 两面返回的工具集合、参数 schema 与语义描述一致（同一注册表产物）

#### Scenario: mcp-server 不内嵌业务逻辑

- **WHEN** 审查 `internal/mcpserver` 的代码路径
- **THEN** 工具调用全部转发到 `agent-tools` 的语义实现，`mcp-server` 内不存在对 orchestrator/interpreter/registry/batch 的直接调用

### Requirement: 真实会话表与 attached 在场性

`mcp-server` SHALL 维护真实会话表，落地 M0 冻结的 `cognition.CallerSessionSource`：每个 MCP client 会话建立/关闭 MUST 被登记/注销；经某会话的工具调用**直接发起**的每个 Run（`explore_task`/`run_skill`/`open_session` 等产生 `run_id` 的调用）MUST 登记 `run_id → 发起会话` 归属；`run_batch` 的行 Run 经 Work Queue 消费创建（非工具调用直接发起），MUST NOT 登记会话归属——批量行的认知级自愈按 `batch-execution` 既有契约走 detached `default_healer`。`SessionForRun(runID)` 对在场会话发起的 Run MUST 返回 `CallerSession{CallerID, AdapterName, Present: true}`（`AdapterName` 为该会话对应的 `mcp-server-inbound` 类型适配器注册名）；发起会话已关闭时 MUST 返回 `Present: false` 或 not found，使同 Run 后续认知需求按 detached 处理；未经任何会话发起的 Run（本地 REST 程序化调用、批量/定时触发）MUST 返回 not found。无任何 MCP 会话在场时，路由可观察行为 MUST 与 M0 骨架桩等价（一切按 detached，0 Token 路径不受影响，I-6）。会话表 MUST 并发安全，MUST NOT 持久化（进程内状态，`Stop` 清空）。

#### Scenario: 在场会话的 Run 可查得归属

- **WHEN** Agent A 经 MCP 会话调用 `run_skill` 发起 Run，且该会话未关闭时路由器查询 `SessionForRun(run_id)`
- **THEN** 返回 `Present: true` 的 `CallerSession`，`AdapterName` 指向该会话对应的适配器注册名，认知请求得以路由回 Agent A

#### Scenario: 会话关闭后回落 detached

- **WHEN** 发起 Run 的 MCP 会话已断开，同一 Run 触发认知需求
- **THEN** `SessionForRun` 返回不在场，路由器按 detached 模式路由到配置的默认驱动

#### Scenario: 程序化调用不登记归属

- **WHEN** 测试脚本经本地 REST 面调用 `run_skill` 发起 Run
- **THEN** `SessionForRun` 对该 Run 返回 not found，其认知需求按 detached 处理

#### Scenario: 无会话时与 M0 桩语义等价

- **WHEN** 无任何 MCP 会话在场时执行一次不触发自愈的 0 Token 回放
- **THEN** 回放正常完成且 `token_cost == 0`，路由行为与 `MCPServerStub` 时代逐一等价

### Requirement: 会话对象满足 inbound 与 outbound 双接口

会话表的会话对象 SHALL 同时满足两个接口（`agent-driver-adapters` design "Boundaries and Ownership" 约定的接线 gate）：inbound 侧的 `cognition.CallerSessionSource` 查询语义（M0 冻结，供路由器判在场）与 outbound 侧的 `CallbackSessionSource` 消费接口（`agent-driver-adapters` 拥有——按 `run_id` 取"能向该在场会话发起反向认知请求"的通道句柄，供 Cursor 回调适配器执行）。反向请求通道 MUST 基于同一条 inbound MCP 会话（server → client 请求语义）；client 未声明相应能力（sampling 类反向请求）时，通道句柄获取或调用 MUST 返回结构化错误（等价"会话不在场"，Router 据既有语义降级），MUST NOT 阻塞或崩溃。两接口 MUST 分离演进：本能力实现双接口，MUST NOT 修改 M0 冻结的 `CallerSessionSource` 类型，MUST NOT 自行定义或变形 `CallbackSessionSource`（接口定义权归 `agent-driver-adapters`）。

#### Scenario: 双接口契约测试通过

- **WHEN** 对会话表实例分别运行 `CallerSessionSource` 与 `CallbackSessionSource` 的契约测试
- **THEN** 同一会话对象两组断言全部通过：路由查询返回一致的在场性，回调通道句柄可对在场会话取得

#### Scenario: client 不支持反向请求时结构化降级

- **WHEN** 发起会话的 MCP client 未声明 sampling 类反向请求能力，outbound 回调适配器请求其通道句柄
- **THEN** 返回结构化错误而非阻塞，Router 按既有语义降级（等价会话不在场），进程不崩溃

#### Scenario: 冻结接口零修改

- **WHEN** 检查本变更对 `internal/cognition/session.go` 的 diff
- **THEN** `CallerSession`/`CallerSessionSource` 类型定义零修改，本能力只提供实现

### Requirement: 本地程序化调用面（I-6）

`mcp-server` SHALL 在 loopback/UDS 提供本地 REST 程序化调用面（HTTP + JSON）：与 MCP 工具同一语义单源，覆盖全部 13 个工具；无任何 Agent 在场、无任何 MCP 会话、无任何 Agent 驱动配置时，程序化调用 MUST 可完成低层工具（`open_session`/`observe`/`act`/`extract`/`close_session`）与 `run_skill`/`run_batch`/`generate_template`/`search_skills`/`get_skill`/`diff_skill`/`approve` 的全部确定性语义（I-6：底座不内置 Agent，无 Agent 驱动时低层工具仍可程序化调用）；`explore_task` 在无驱动时 MUST 返回结构化错误（其语义本质需要认知，见 `agent-tools`）。REST 面 MUST 提供工具清单与服务器状态查询（监听端点、在场会话数、已注册工具数），MUST NOT 重复实现 `observability` 的 Run 查询/看板本体。gRPC 承载不在本能力（M6 服务化演进只换传输，工具语义单源不变）。

#### Scenario: 无 Agent 程序化完成 0 Token 回放

- **WHEN** `cognition.adapters` 为空、无任何 LLM 密钥、无任何 MCP 会话，测试脚本经 REST 面调用 `run_skill`
- **THEN** 回放正常完成并返回 `result` 与 `cost.tokens == 0`，全程零 LLM 调用

#### Scenario: 无 Agent 程序化驱动低层工具

- **WHEN** 无任何 Agent 驱动配置，测试脚本经 REST 面依次调用 `open_session` → `observe` → `act` → `extract` → `close_session`
- **THEN** 五个调用全部正常工作，底座不因缺少 Agent 而阻塞或报错

#### Scenario: 服务器状态可查询

- **WHEN** 经 REST 面请求服务器状态
- **THEN** 返回监听端点、在场会话数与已注册工具数，不含任何机密明文

### Requirement: 统一错误与升级语义信封

工具面的全部错误与升级 SHALL 使用统一结构化信封返回（蓝图 06 §6）：至少定义语义码 `SKILL_NOT_FOUND`、`SKILL_DEPRECATED`、`NEEDS_HUMAN`（附 `reason`，如 `captcha`）、`NEEDS_APPROVAL`（附待批动作描述）、`TIER_ESCALATED`（附 `from`/`to` 档位）、`BUDGET_EXCEEDED`，并在适用时携带 `run_id`（供 `approve` 回环与 Run 查询）。升级点（硬挑战/高风险动作/被拦升档）MUST 显式返回给 Agent 而非静默失败或无限等待：Run 进入 `NeedsHuman`/`NeedsApproval` 时工具调用 MUST 以对应语义码返回并附 `run_id`，Agent 或人处置后经 `approve` 恢复。底层能力的结构化错误（registry 哨兵错误、准入 Rejected、批量校验报告、被拦升档信号——源自 M3 `tier-selection` 的升档状态机经 Run 留痕/观测面呈现——等）MUST 映射到信封语义码或作为结构化明细透传，MUST NOT 折叠为不可编程的自由文本。信封 MUST 双面一致（MCP 面与 REST 面同一映射）。

#### Scenario: 技能不存在返回 SKILL_NOT_FOUND

- **WHEN** `run_skill` 传入不存在的 `skill_ref`
- **THEN** 返回 `SKILL_NOT_FOUND` 语义码，Agent 可据此改用 `explore_task` 重探索

#### Scenario: 硬挑战显式回环

- **WHEN** 一次 `run_skill` 回放命中图形验证码，Run 进入 `NeedsHuman`
- **THEN** 工具返回 `NEEDS_HUMAN(reason=captcha)` 并附 `run_id`，而非静默失败；人处置后经 `approve(run_id, decision)` 恢复该 Run

#### Scenario: 高风险动作待批显式返回

- **WHEN** 回放中的下单动作被 policy 判定需人工审批
- **THEN** 工具返回 `NEEDS_APPROVAL` 并附待批动作描述与 `run_id`，Agent 可呈报人类审批

#### Scenario: 预算超限返回 BUDGET_EXCEEDED

- **WHEN** `explore_task` 的认知消耗达到 `constraints` 声明的 Token 预算上限
- **THEN** 返回 `BUDGET_EXCEEDED` 语义码与已耗用量，Agent 可缩小范围或提高预算重试

#### Scenario: 错误信封双面一致

- **WHEN** 同一错误场景分别经 MCP 面与 REST 面触发
- **THEN** 两面返回相同的语义码与结构化字段

### Requirement: 工具入参机密守卫（I-5）

工具面 MUST 强制"机密永不出现在工具入参"（I-5）：涉及凭据/机密语义的参数位置 MUST 仅接受 `%vault:<path>%` 占位引用；工具入参 MUST 经机密扫描（复用 `skill-package` I-5 守护的特征模式：明文密码键值、Bearer/API token 特征串等），检出疑似明文机密时 MUST 拒绝该次调用并返回指明参数路径的结构化错误，MUST NOT 把该入参写入任何日志/留痕/审计。工具面的全部日志、审计与返回值出口 MUST 只见 `%vault:...%` 占位，MUST NOT 出现解引用后的明文；`mcp-server`/`agent-tools` MUST NOT 持有 Vault 解引用调用边（解引用只发生在回放/探索执行链路内部）。

#### Scenario: vault 占位入参被受理

- **WHEN** `act` 调用以 `secretRef: "%vault:ecom-x.login%"` 传递登录口令
- **THEN** 调用被受理，引用经既有 `secretRef` 通道透传，明文不出现在工具面任何日志与留痕中

#### Scenario: 疑似明文机密入参被拒绝

- **WHEN** 工具入参在凭据语义位置携带疑似明文口令（如 `password: "P@ssw0rd123"`）
- **THEN** 该调用被拒绝并返回指明参数路径的结构化错误，该明文不落任何日志/审计

#### Scenario: 工具面无解引用调用边

- **WHEN** 静态检查 `internal/mcpserver` 与 `internal/agenttools` 的 import 与调用点
- **THEN** 不存在对 Vault 解引用接口的调用边，机密解引用只发生在执行链路内部

### Requirement: 页面阻断与感知诊断进入统一错误信封
MCP Server MUST 将 `login_required`、`captcha`、`challenge`、`page_error`、`channel_missing`、`multimodal_conflict` 与 extraction errors 映射为稳定 semantic code 和结构化 details；需要人工时 MUST 使用既有 `NEEDS_HUMAN` 信封并携带 reason、run/session 与 snapshot 标识，MCP/REST 映射 MUST 一致。

#### Scenario: 登录阻断返回可编程信封
- **WHEN** 感知层判定页面因登录遮罩阻断
- **THEN** MCP 与 REST 均返回 `NEEDS_HUMAN(reason=login_required)`、run/session 和 snapshot 标识，不折叠为自由文本或超时

#### Scenario: 抽取失败不伪装成功
- **WHEN** extraction 出现 required missing 或 schema unsupported
- **THEN** 两面返回对应稳定 semantic code、field path 与 diagnostics，data 不包含 schema 回显

### Requirement: 动作 outcome 与副作用进入统一信封
MCP Server MUST 将动作拒绝、取消、超时、焦点漂移、postcondition failure 和 duplicate attempt 映射为统一结构化信封，保留 action_id、expected/observed epoch、阶段、side_effect_state、input path 与可重试性；MCP/REST MUST 使用同一映射。

#### Scenario: 超时不被折叠为普通错误
- **WHEN** 输入已注入且导航等待超时
- **THEN** 信封保留 input/navigation 状态与 unknown/partial side effect，`retryable=false` 或要求新 PageState，不返回无上下文 500

#### Scenario: 输入前拒绝可安全重规划
- **WHEN** 动作在 precondition 阶段以 stale/blocked 拒绝
- **THEN** 信封标记 `side_effect_state=none` 并建议重新 observe，而不是静默改用坐标 fallback

