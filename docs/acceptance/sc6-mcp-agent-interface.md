# SC6 三旅程经 MCP 跑通——M5 里程碑验收报告

> **所属 change**：`mcp-agent-interface`（本文档是 tasks 5.6 / 7.8 的验收资产，对应 spec「M5 里程碑验收（SC6 三旅程经 MCP 跑通）」）。
> **SC6 原文**（蓝图 `docs/blueprint/00-vision-and-scope.md` §5）：*外部 Agent（含本 AI）仅经 MCP 工具面完成三旅程——旅程 A 探索并结晶技能、旅程 B 换参 0 Token 复用、旅程 C 漂移自愈可见并恢复 0 Token；连同 `generate_template` → `run_batch` 批量姿势（SC10 的 MCP 呈现）构成 M5 验收。*
> **CI 边界**：自动化验收用「fake BrowserNode（bufconn 真实 gRPC）+ 进程内真实控制面组件 + 真实 MCP SDK client」，零真实浏览器、零真实网络、零 LLM。真实 Chrome 全链与 Cursor 真实 client 的验证见第 5 节遗留边界，不纳入 CI。
> **状态**：自动化侧验收通过（2026-07-12 实测，见第 2 节测试输出）。

---

## 1. SC6 判据表（scenario ↔ 测试 ↔ 断言要点）

测试落点：`test/integration/mcp_sc6_test.go`（`//go:build integration`），单一入口 `TestSC6MCPAgentJourneys`，四个顺序子测试（前序失败即中止，符合旅程依赖语义）。测试脚本扮演外部 Agent：**全部业务操作只经 `mcp.ClientSession.CallTool`**（streamable HTTP → `mcpserver.Component` → `agenttools` 注册表），装配与断言侧的 registry/run-model 直接读取属"底座运营位"操作，不在该约束内。

| spec scenario | 子测试 | 经 MCP 的调用序 | 断言要点 |
|---|---|---|---|
| 旅程 A 经 MCP 探索结晶 | `JourneyA_ExploreAndCrystallize` | `open_session(domain)` → `observe` → `act(navigate)` → `act(type)` → `act(click)` → `extract(schema)` → `close_session(save_as)` | observe 返回含 `ref` 的 AX 树与候选动作；extract 产出符合期望 schema 的 `{title}`；close_session 返回 `crystallized:true` + 确定性 `skill_ref`（`agent-low-level-session@shop.example`）+ 版本 `0.1.0` + `requested_name` 留痕 |
| 旅程 A（可检索性半边） | `JourneyA_PublishAndSearchHit` | `search_skills(query)` | 命中该 `skill_ref`（首位）；`io_schema.inputs` 含 `keyword`；序列化全文无 `action_graph`/`target_locators`（动作图对 Agent 不可见，蓝图 06 §3）。发布与参数化升版是装配侧操作（见第 3/4 节） |
| 旅程 B 经 MCP 0 Token 回放 | `JourneyB_ZeroTokenReplayThreeInputs` | `run_skill` × 3（inputs.keyword = 机械键盘 / 鼠标 / 显示器） | 三次全部 ok；`result` 同构（键集恒 `{title}`）且值随输入变化（输入真实流经回放链路）；`cost.tokens == 0`；`heal_events` 为空数组（非 null）；**附加断言（tasks 7.8）**：三次 `run_id` 对应 run-model Run 记录 `token_cost == 0` 且状态 `succeeded`（双向印证） |
| 旅程 C 经 MCP 自愈可见并恢复 0 Token | `JourneyC_DriftHealThenZeroTokenAgain` | 站点状态切换制造 AX 漂移（装配侧）→ `run_skill` → `run_skill` | 第一次：ok 且 `cost.tokens == 420 > 0`、`heal_events` 恰 1 条（`step` 指向失败节点、`level=L2`、`outcome=success`、`tokens=420`、`skill_change_ref` 含 `-> 1.0.1`）；HEAL_EVENT 持久化可查（run-model 侧复核）；修复版本 `1.0.1` 已回写并 `published`；第二次：ok 且 `cost.tokens == 0`、`heal_events` 空、Run 记录 `token_cost == 0`（漂移被修复版本吸收） |
| 批量姿势（SC10 的 MCP 呈现） | `BatchPosture_TemplateAndRunBatch` | `generate_template(skill_ref,"csv")` → 程序填三行参数写文件 → `run_batch(skill_ref,file)` | 模板文件存在且含输入列 `keyword`（`columns` 同）；`batch_id` 非空；`summary` = 3 行成功 / 0 失败 / 0 跳过 / 0 自愈行 / heal token 0（批量正常路径 0 Token，I-4）；`export_ref` 文件存在且含行状态 |

I-4 耦合语义（`cost > 0` 必附非空 `heal_events`）在旅程 B/C 两侧同时得到正反断言；解耦构造的守护测试属 tasks 7.2，已在 `internal/agenttools` 单测层验收，此处不重复。

## 2. 运行方式与实测输出

```bash
go test -tags=integration -count=1 -run TestSC6 ./test/integration/
```

2026-07-12 实测（macOS，Go 1.26，`-v` 输出尾部）：

```text
--- PASS: TestSC6MCPAgentJourneys (0.07s)
    --- PASS: TestSC6MCPAgentJourneys/JourneyA_ExploreAndCrystallize (0.02s)
    --- PASS: TestSC6MCPAgentJourneys/JourneyA_PublishAndSearchHit (0.00s)
    --- PASS: TestSC6MCPAgentJourneys/JourneyB_ZeroTokenReplayThreeInputs (0.01s)
    --- PASS: TestSC6MCPAgentJourneys/JourneyC_DriftHealThenZeroTokenAgain (0.01s)
    --- PASS: TestSC6MCPAgentJourneys/BatchPosture_TemplateAndRunBatch (0.01s)
PASS
ok      github.com/WW-AI-Lab/Agent-RPA/test/integration
```

整包回归：`go test -tags=integration -count=1 ./test/integration/` 全绿（既有 SC7/SC9/SC10/SC11 等测试不受影响）。

## 3. 装配说明（真实件 / fake / 简化及理由）

进程内全链装配（单测试进程，无外部依赖）：

| 组件 | 形态 | 说明 |
|---|---|---|
| MCP 传输面 | **真实**（MCP Go SDK client + `mcpserver.Component` loopback HTTP） | 与 daemon 生产传输形态一致（streamable HTTP + 真实 `Mcp-Session-Id` 会话表接线），非 in-memory 短路 |
| 工具面 | **真实**（`agenttools.NewToolset` 全 13 工具） | 语义单源，与 daemon 装配同一注册表构造 |
| explore / recorder / crystallizer / registry | **真实**（`orchestrator.ExploreService` + `crystallizer.New` 流水线 + SQLite 内存注册表唯一写入口） | 结晶产物过 `skillpkg.Validate`；registry 与 run-model、batch 簿记共库（`registry.OpenSQLiteDB(":memory:")` 单连接） |
| run_skill 链路 | **真实**（`orchestrator.RunManager` + `agenttools.RunManagerBridge`：准入 → 会话租约 → 回放 → Run 记录/HEAL_EVENT 读取） | 准入门为放行一切的测试门（policy 语义属 orchestration-governance 已验收范围）；会话代理经 fake node 的 LaunchSession/CloseSession 提供真实租约生命周期 |
| 回放引擎 | **真实**（`interpreter.NewInterpreter` 0 Token 确定性回放，占位行为合成器） | 输入校验 / 定位器有序束 / 断言 / 产出汇总全部真实路径；`ReplayRunner` 端口由测试内 `sc6Runner` 适配（解析 published 版本 → interpreter.Run） |
| 批量链路 | **真实**（`internal/batch.Service` + `agenttools.BatchBridge`）+ **测试内简化队列** | 模板生成/导入校验/下发流控/汇聚导出全部真实；队列适配 `sc6Queue` 同步 Drain，但**每行经真实 `RunManager.Submit` 走与 run_skill 同一条准入→会话→解释器链路**，回执事实从 run-model Run/HEAL_EVENT 读取（不直接构造回执）；队列可靠性语义（重试/退避/幂等）归 orchestration，不在 SC6 验收面 |
| BrowserNode | **fake**（`drivers/fake.Server` 基线 + 可变站点状态，bufconn 真实 gRPC/protobuf 序列化） | fake 驱动是既有 BrowserNode 契约测试基线（I-1）；站点状态可切换（按钮 role/name/ref 变化）供旅程 C 制造真实的"定位器全 miss"漂移；键入值真实流经 HumanType → Extract，使换参复用可观测 |
| 旅程 C 自愈 | **简化闭环**（`sc6Runner` 内：真实回放失败 → stub L2 修复 → 修复版真实重放 → 回写升版 + HEAL_EVENT） | 见下 |

**自愈简化的理由与效力边界**：SC6 的验收判据是 *MCP 面可见的 heal_events/cost 耦合语义与修复回写后再次回放 0 Token*，不是自愈内部实现——三级自愈闭环（L1 真实融合 / L2 认知重定位 / L3 子流程修补 + 影子回放真门禁）已由 SC7（`test/integration/selfheal_sc7_test.go`）独立验收。本测试的 `sc6Runner` 在 interpreter 报 `ErrLocatorsMiss` 时以确定性替身扮演"Agent 决策"（从漂移页快照按角色锚重取可命中定位器），heal token 以 HEAL_EVENT 模拟非零计量（L2 语义：Token 发生在 Agent 侧）；修复版经真实 interpreter 重放全绿后才走 `RegisterVersion` + `trialing→published`（patch 升版携带指向新版本的 `heal_history` 条目，registry semver 门禁真实生效）。因此旅程 C 断言的每个对外可见事实（heal_events 形状、cost 耦合、版本回写、二次回放 0 Token）都经真实组件产生。

**为什么 fake BrowserNode 不削弱验收效力**：MCP 工具面的验收对象是"工具语义 + 线格式 + Token 边界 + 状态机效应"，全部发生在 BrowserNode 契约之上（I-1：上层不依赖具体驱动库）；真实 Chrome 全链是 M1/M3 的发布 gate（daemon 真实 transport/replay 装配尚有占位），不属本 change 范围。fake/契约级 e2e **不得**表述为真实站点生产验收。

## 4. 实施期发现的实现缺陷（上报，不在本测试内修改实现）

1. **MCP 面无"意图参数"通道，结晶产物 io.inputs 恒为空**（**已于同日修复**）：验收实测时 `open_session` 不接受 `intent_params`、`explore_task` 的 `CreateRun` 调用不传 `IntentParams`，而结晶器只把 `intent_param` 来源提升为 `${inputs.*}`（`internal/crystallizer/parameterize.go`），纯经 MCP 结晶出的技能没有任何输入变量，旅程 A → 旅程 B 的"换参复用"参数化链路是断的。本测试以装配侧代偿：把 draft 0.1.0 的探索期键入值提升为 `${inputs.keyword}` 注册 1.0.0（必填输入签名变化 → major 档）并发布，旅程 B/C/批量全部跑在参数化版本上。**修复**：`open_session` 增加可选 `intent` + `intent_params` 入参、`explore_task` 增加可选 `intent_params` 入参，均透传 `CreateRunRequest.IntentParams`——act 键入命中参数值时经既有缺省推导标注 `intent_param` 来源，结晶期照常参数化（回归测试 `internal/agenttools/intentparams_test.go` 以真实录制链路断言）。装配侧代偿路径保留在本 e2e 中（它同时验证真实升版门禁），纯 MCP 参数化姿势由回归测试覆盖。
2. **`close_session` 的 `save_as` 不决定技能名**：结晶产物名由轨迹 meta（intent/site）推导，低层会话 intent 硬编码为 `"agent low-level session"`，故产物恒为 `agent-low-level-session@<site>`；`save_as` 只作"是否结晶"开关 + `requested_name` 留痕。代码已自述为 v1 边界（`session_tools.go`），但对 Agent 是可感知的语义弱化——`save_as: "search-titles@shop.example"` 得到的是另一个名字的技能。
3. （非缺陷，环境观察）本次实测时 `go build ./...` 在 `cmd/praxisd/web.go` 失败（`registry.Registry` 缺 `ListSkillsPage`，属并行会话 `web-management-api` 的进行中产物），与本 change 及本测试无关；`test/integration` 包编译与全部测试不受影响。

## 5. 遗留边界

- **Cursor 真实 client 的支持面待手动验证**：本验收的 MCP client 是 MCP Go SDK（能力面完整）；Cursor 等真实 client 对 streamable HTTP、`Mcp-Session-Id` 会话保持、sampling 反向请求（attached 认知路由 / `explore_task` 的 Cursor 姿势）的实际支持面需运行期实测（tasks 5.1d 的既定留白，client 未声明能力时按"等价不在场"结构化降级已实现并有测试）。
- **`explore_task` 姿势未纳入本 e2e**：spec 允许旅程 A 用"`explore_task` 或低层姿势"，本验收采用低层姿势保底路径（`explore_task` 的零决策泵语义已由 tasks 7.7 契约测试独立验收）；且受第 4 节缺陷 1 影响，`explore_task` 姿势同样无法产出参数化技能。
- **真实 Chrome / 真实站点全链**：不在本 change 范围（M1/M3 发布 gate）；本报告全部结论限定在 fake BrowserNode 契约层。
- **批量队列可靠性语义**（重试/退避/身份分片/审批挂起对账）归 orchestration 治理面，SC10 已验收，本测试的同步队列适配不覆盖也不替代。
