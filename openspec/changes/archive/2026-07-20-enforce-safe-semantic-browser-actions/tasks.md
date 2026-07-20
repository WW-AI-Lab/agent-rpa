## 1. 前置 Gate 与动作契约冻结（主 Agent 串行）

- [x] 1.1 确认 `harden-browser-perception-state` 已实现、验证并归档，PageState/snapshot/epoch/blocker/candidate safety 契约可供动作消费
- [x] 1.2 盘点 BrowserNode action messages、`orchestrator/act.go`、interpreter 节点、behavior inputs 与 driver action paths，记录 select/scroll 参数丢失和中心 fallback 的所有入口
- [x] 1.3 冻结 `ActionIntent`、`ActionOutcome`、action_id、expected epoch、side_effect_state、阶段/终态、wait/postcondition 与稳定 error codes
- [x] 1.4 additive 更新 proto/Go types/Capabilities 并生成绑定，静态守卫证明仍为 14 RPC、无裸输入方法、无逐帧轨迹字段
- [x] 1.5 增加新旧 client/driver 兼容测试：旧空响应只能映射 `unknown/degraded`，不得映射 stable/asserted

## 2. 共享 SemanticActionExecutor（可独立 sub-agent，限新 `internal/actionexec/**` 与专属测试）

- [x] 2.1 实现探索/回放共享 executor，编排 precondition → behavior → BrowserNode → wait → Assert → ActionOutcome，不依赖具体 driver
- [x] 2.2 实现 expected epoch/blocker/ref/policy/deadline 的输入前门禁，拒绝时 `side_effect_state=none`
- [x] 2.3 实现 bounded wait 与 completion/postcondition 分离，禁止 input complete 直接推进为 success
- [x] 2.4 实现 cancellation/timeout/unknown-side-effect 分流，非幂等动作不得自动生成新 action_id 重试
- [x] 2.5 增加纯 Go fake/input-probe 测试，覆盖 stale、blocked、postcondition fail、navigation timeout、cancel before input 与 duplicate outcome

## 3. Driver 动作语义（可独立 sub-agent；限 `session.py`/`server.py` 和专属测试，`humanize.py` 集成由主 Agent）

- [x] 3.1 实现输入前最终 epoch/ref/bbox/visibility/occlusion/enabled/focus 校验，删除 unresolved target → viewport center/history coordinate fallback
- [x] 3.2 实现 session-scoped 有界 action_id 去重与 outcome 查询，CloseSession 清理缓存
- [x] 3.3 实现原生 `<select>` 的 value/label/index 互斥解析、真实选中、input/change event 与 selected value 验证
- [x] 3.4 实现 direction/distance/unit/container/scroll_into_view 的分段拟人滚动与实际 delta/position 返回
- [x] 3.5 实现 input/navigation/stability/postcondition/side-effect 分阶段 outcome，取消、deadline、focus loss、epoch 变化后停止剩余输入
- [x] 3.6 增加 driver 单元/input-probe 测试，覆盖零事件拒绝、一次性注入、部分键入、nested scroll、歧义 option 与导航竞态

## 4. Interpreter、Behavior 与录制语义（目录切片可分派）

- [x] 4.1 更新 `internal/interpreter/**`，完整绑定 select/scroll 参数并仅在 stable/asserted 后推进 action_graph
- [x] 4.2 将 stale/action/postcondition failure class 接入既有 on_fail/self-heal hook，unknown side effect 停止而不自动重复输入
- [x] 4.3 更新 `internal/behavior/**` 使完整语义 intent 参与轨迹、滚动与 dwell 采样，但不改变 option/control flow/postcondition
- [x] 4.4 由主 Agent 窄改 `humanize.py` 集成新 intent/outcome，保留 injection path 标记并添加静态中心 fallback 守卫
- [x] 4.5 更新 recorder/skill node schema 保存语义参数、wait/postcondition 与安全 intent，继续禁止保存逐帧轨迹和固定时序

## 5. Orchestrator 与 Agent 工具（共享 adapter 由主 Agent 合并）

- [x] 5.1 更新 `internal/orchestrator/act.go` 消费最新 PageState/ref lease、生成 action_id 并调用共享 executor，返回新 PageState 与 ActionOutcome
- [x] 5.2 更新 `internal/agenttools` 入参/出参，完整暴露 select/scroll/wait/postcondition 和 side-effect/completion 字段
- [x] 5.3 复用单一 MCP/REST error/outcome mapper，覆盖 stale/blocked/not-actionable/focus-lost/cancelled/timeout/assertion-failed/duplicate
- [x] 5.4 增加 MCP/REST golden tests，证明同一动作 intent、outcome、semantic code、epoch 和 side-effect 状态等价
- [x] 5.5 增加 secretRef 与 evidence 脱敏测试，确保输入明文和逐帧行为不进入请求日志、outcome、录制或 artifact metadata

## 6. 分层验收

- [x] 6.1 运行 BrowserNode fake/driver contract tests，验证 additive fields、action-id 去重、14 RPC 与旧 driver degraded 语义
- [x] 6.2 以受控 headful 真实 Chrome 验证 stale/unknown/occluded/offscreen ref 零输入事件和静态无中心 fallback
- [x] 6.3 在受控页面验证 click/type/select/scroll：原生 option 实际改变并触发事件、nested container 距离/方向正确、scroll_into_view 后重新验证
- [x] 6.4 验证 action outcome 阶段：injected→navigation→stable→asserted，以及 timeout/cancel/focus drift/response lost/duplicate 的副作用状态
- [x] 6.5 以 production 时间尺度执行行为统计，证明非瞬移、非零键间延迟、分段滚动/阅读停顿与动作间 dwell；test-only 加速结果不得用于人类节奏声明
- [x] 6.6 通过真实 daemon 的 MCP/REST 分别执行安全动作序列，外部 Agent 无需内置浏览器/Computer Use 即可根据 outcome 确定继续、重观察或停止
- [x] 6.7 运行 `go test ./...`、`go build ./...`、相关 driver tests、`openspec validate --all --strict` 与 `git diff --check`
- [x] 6.8 记录能力声明：CDP 路径只能标 `cdp_fallback`/基础拟人动作；T2 第③层或 native input 必须等待 `deliver-native-input-backend`

## 7. Parallelization Plan

- [x] 7.1 Wave 0 只由主 Agent 冻结 proto、domain types、error/status 枚举和 contract tests
- [x] 7.2 Wave 1 可并行分派 `internal/actionexec/**`、driver `session.py/server.py`、interpreter/behavior 三个不重叠切片
- [x] 7.3 `humanize.py` 不得由本 change sub-agent 与 `deliver-native-input-backend` 同时修改；最终集成始终由主 Agent逐 hunk完成
- [x] 7.4 Wave 2 的 orchestrator/agenttools 可分目录进行，MCP/REST 共用 mapper、proto 合并和 recorder schema 由主 Agent串行
- [x] 7.5 Wave 3 的真实 Chrome/daemon 测试串行独占，结束后清理输入权限占用、Chrome、driver、UDS、端口、profile 与临时 evidence
