## Context

当前动作链把 Agent 的语义请求压缩为较弱的 driver 调用：`select.option` 丢失、scroll 固定化、元素失效可回落 viewport center、动作后立即 snapshot 且没有“输入已发生/导航中/稳定/断言通过”的区别。浏览器动作一旦注入通常不可回滚，因此安全边界必须放在第一个输入事件之前，并在响应丢失、取消、焦点漂移和页面替换时如实报告已发生的副作用。

本设计依赖 `harden-browser-perception-state` 提供 `snapshot_id/epoch`、blocker 与 candidate safety。它扩展现有 BrowserNode message、orchestrator、interpreter、behavior 与 driver，不新增 RPC 或第二套执行器。

## Goals / Non-Goals

**Goals:**

- stale/unknown/blocked/occluded/offscreen/disabled ref 在注入前 fail closed，零输入事件。
- click/type/select/scroll 保留完整语义参数，并通过同一拟人原语/行为合成路径执行。
- 返回可机器消费的 action state/outcome，区分前置校验、输入副作用、导航、稳定与 postcondition。
- 对响应丢失和重复提交提供 action attempt 去重，避免非幂等动作重复注入。
- 探索、回放、自愈重试复用同一 executor，正常路径和确定性判断 0 Token。

**Non-Goals:**

- 不实现 blocker classifier、schema extraction 或候选感知；依赖前置 change。
- 不实现 native input backend；只消费能力协商结果并如实标 `native_os`/`cdp_fallback`。
- 不实现 L1/L2/L3 算法或 production daemon 总装；只保留已有 self-heal hook 分流。
- 不承诺浏览器副作用的事务回滚；输入开始后必须报告 partial/unknown，而不是伪造回滚。
- 不自动审批下单、支付、发消息等高风险动作。

## Architecture Assessment

### Existing Design Reuse

- 复用 BrowserNode 的 `Navigate`、`Resolve`、`HumanClick`、`HumanType`、`HumanScroll`、`Assert` 和 14 RPC 方法集。
- 复用 `internal/orchestrator/act.go` 作为探索动作入口，`internal/interpreter` 作为回放动作入口，抽取共享 `SemanticActionExecutor` domain seam 而不是复制逻辑。
- 复用 `internal/behavior` 的 `(profile, seed)` 风格、轨迹/键入/滚动采样和 macro dwell；contract 仍只携带参数约束，不携带逐帧轨迹。
- 复用既有 wait policy、assertion、Run 失败分流、policy approval 与 self-heal hook。
- 复用 driver contract tests、受控 real Chrome pages 和输入事件 probe。

### Boundaries and Ownership

- 控制面拥有 `ActionIntent`、expected snapshot/epoch、deadline、wait policy、postcondition、risk/policy 结果与最终 Run 分流。
- driver 在输入前最后一次验证 session/page/epoch/ref/bbox/visibility/occlusion/focus，拥有输入事件注入、导航信号、页面稳定探测和 remaining-input cancellation。
- `SemanticActionExecutor` 只编排已有接口，不持有浏览器实现；探索和 interpreter 通过相同接口调用。
- 每个 page/session 的输入串行，`action_id` 在有界去重窗口内 at-most-once 注入。重复 ID 返回已有 outcome；不同 ID 不隐式重试。
- postcondition 由既有 Assert/页面状态原语执行；其失败与 input failure 分开记录，供 self-heal 决定是否重定位或升级。
- 资源释放仍归 session lifecycle；取消只保证停止尚未注入的后续事件，不承诺撤销已产生副作用。

### Options and Rationale

1. **expected epoch + driver final check。** 只在 Go 层检查存在 TOCTOU；只在 driver 检查又无法让 Agent理解 stale 原因。因此两层校验，driver 为最后权威。
2. **结构化 ActionOutcome，而非布尔 success。** 布尔值会把 input injected、page stable、business assertion 混为一谈。分阶段 outcome 支持确定性重试、自愈与审计。
3. **action_id 去重，而非自动重试。** click/select 非幂等，网络超时后自动重发会重复副作用。相同 ID 查询/重发只返回首个 attempt 状态。
4. **select/scroll 作为语义 intent 映射到现有 RPC。** 不新增 BrowserNode 方法；driver 可通过 additive request payload 或 executor 内受控序列实现，但整个序列只有一个 action_id/outcome。
5. **显式 scroll_into_view。** 目标离屏不自动猜测；调用方声明后，scroll 本身计入 side effect，随后重新采集/验证 epoch/ref，再执行目标动作。
6. **能力与注入路径诚实返回。** cdp fallback 可维持基础功能；只有 native backend 真实可用且被使用才能标第③层。

### Quality Attributes

- 安全：第一个输入事件前完成 blocker/ref/focus/policy 校验；零中心 fallback；取消后停止剩余按键/滚轮。
- 可靠性：page/session 内串行、action ID 去重、bounded waits、分阶段副作用状态。
- 人因真实性：轨迹/时序每 attempt 重新采样，非零延迟、阅读停顿和重要性 dwell 仍由行为合成器负责。
- 可测试性：input probe 可断言零事件或具体事件；controlled pages 覆盖 select、nested scroll、navigation、focus theft。
- 可观测性：记录 action_id、epoch、intent 摘要、注入路径、阶段时间与 postcondition，不记录 secret/逐帧轨迹。
- 兼容性：additive proto fields；旧 driver 输出为 degraded，不映射成 asserted success。

### Complexity and Exceptions

新增一个共享 domain seam 与 action outcome 类型是避免 explore/replay 行为漂移所必需；不新增服务、存储或第三方依赖。driver 的 action-id 缓存限 session 生命周期和固定上限。若旧协议无法携带 select/scroll intent，必须在 Wave 0 冻结兼容映射，不能以新增第 15 个 RPC 解决。

## Decisions

### D1. 动作状态机与终态

状态按 `accepted → precondition_validated → input_started → input_completed → navigation_started? → stable? → asserted?` 推进；终态为 `rejected`、`cancelled`、`timeout`、`failed`、`stable` 或 `asserted`。outcome 同时携带 `side_effect_state=none/partial/complete/unknown`，防止调用方把 timeout 当作未执行。

### D2. 零副作用拒绝门

expected epoch 不匹配、ref 未知/失效、目标被遮挡/disabled、blocker 存在、未获审批、deadline 已过时，必须在 `input_started` 前拒绝且 input probe 为 0。viewport-center 或任意坐标猜测 fallback 由静态守卫禁止。

### D3. Select 和 Scroll 具有一等语义

select 支持互斥 `value/label/index`，执行后验证实际 value/selected option 与 `input/change` 事件。scroll 支持 direction、distance/unit、container ref、scroll_into_view target 和 reading intent，执行后返回实际 scroll delta/container/position。

### D4. Completion 与 Postcondition 分离

输入完成不代表目标达成。没有 postcondition 时，声明的 wait policy 达到 stable 才可成功；有 postcondition 时必须 Assert 通过才标 asserted。导航开始但未稳定为 timeout/partial，不可标 success。

### D5. 探索与回放共享执行 seam

两条路径只负责来源不同的 intent 构建，所有安全校验、driver 调用、wait/outcome 和错误映射统一。self-heal 接收明确 failure class，不通过再次猜测 response text 判断。

## Risks / Trade-offs

- [严格 epoch 导致旧 driver 大量拒绝] -> capability negotiation 标 degraded，提供迁移期诊断，但不为安全动作乐观放行。
- [postcondition 使动作变慢] -> 调用方可选择合理 wait policy；不得以零等待换取虚假成功。
- [输入后页面崩溃，副作用未知] -> 返回 `side_effect_state=unknown` 和证据，不自动重试。
- [scroll_into_view 改变 epoch 或 ref] -> scroll 后重新 snapshot/resolve；不满足则停止目标动作。
- [action-id 缓存占内存] -> session-scoped 有界 LRU/TTL，关闭会话清理。
- [native 与 CDP 事件语义不同] -> contract 断言业务 outcome 和注入路径，native 细节由独立 change 验收。

## Migration Plan

1. 等待 `harden-browser-perception-state` 契约与实现通过并归档。
2. Wave 0 由主 Agent 冻结 ActionIntent/Outcome/error codes/action_id/epoch wire contract 和兼容测试。
3. Wave 1 分别实现 driver action semantics 与 interpreter/behavior shared executor；`humanize.py` 集成由主 Agent负责，避免与 native-input change 冲突。
4. Wave 2 接入 orchestrator/agenttools/mcpserver，共享错误和 outcome 映射。
5. Wave 3 在受控真实 Chrome 验证副作用、完成状态与时序，再交给 production loop/live-site changes。
6. 回滚时关闭新 semantic-action capability；旧 driver 只可在明确 degraded 策略下运行，禁止恢复中心 fallback。

## Open Questions

- action-id 去重窗口的 TTL/容量与“查询已有 outcome”是否需要沿用现有 Run Store；实现前以 session 内最小缓存冻结。
- 页面稳定默认组合应采用 network quiet + document ready + DOM quiet 的哪些阈值；需要 real Chrome benchmark 后配置化。
- 对 contenteditable/custom select 的 v1 支持范围应由 contract fixture 明确，原生 `<select>` 是最低门槛。
