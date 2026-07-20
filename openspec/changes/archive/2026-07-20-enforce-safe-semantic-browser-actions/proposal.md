## Why

真实 eBay → 1688 实测暴露出动作层存在不可接受的副作用风险：元素 `ref` 无版本/epoch 约束，目标失效时 driver 可能回落到 viewport 中心点击；`select.option` 没有真正参与执行；scroll 被压成固定距离；click/type/scroll 返回后无法区分“收到请求”“已注入输入”“发生导航”“页面稳定”或“后置断言通过”。外部 Agent 因而不能可靠判断一步是否成功，也无法在页面变化、遮罩、焦点漂移或超时时安全停止。

在可信 `PageState` 契约冻结后，需要把动作升级为“带页面前置条件、真实语义参数、拟人执行和可验证完成状态”的安全事务。任何 stale/unknown/occluded ref 都必须在零输入事件下 fail closed，动作结果必须足以让 Agent、自愈和 0 Token replay 做确定性分流。

## What Changes

- 新增 `semantic-action-safety` capability，统一 click/type/select/scroll/wait/navigate 的前置条件、执行阶段、完成状态、后置条件与失败语义。
- 元素动作必须携带或绑定 `snapshot_id/epoch`；stale、unknown、occluded、offscreen、disabled 或被 blocker 覆盖的目标在注入前拒绝，删除 viewport-center 等猜测式 fallback。
- 保持 BrowserNode 14 RPC 不变，以 additive fields 表达 ref lease、语义 scroll/select intent、completion/outcome 与可选 postcondition；不暴露裸 click/type 或逐帧轨迹。
- `select` 必须按 option value/label/index 真实改变控件并触发应有事件；scroll 必须保留 direction、distance、container、scroll_into_view 与阅读/停顿意图。
- 动作结果明确区分 `accepted`、`input_started`、`input_completed`、`navigation_started`、`stable`、`asserted`、`timeout`、`cancelled`、`rejected`，禁止把输入已发送等同于业务成功。
- type/click/select 在执行前后校验目标、焦点和 document epoch；取消、超时、焦点漂移和页面替换停止剩余输入并返回结构化 outcome。
- 探索与回放复用同一语义动作执行器和 behavior-synthesis，时序/轨迹每次重采样但控制流与后置条件确定；正常路径保持 0 Token。

## Capabilities

### New Capabilities

- `semantic-action-safety`: 定义语义动作的页面前置条件、参数完整性、输入副作用边界、完成状态和可验证后置条件。

### Modified Capabilities

- `browsernode-contract`: additive 扩展 ref epoch、select/scroll intent 与 action outcome，不改变 14 RPC 和拟人原语边界。
- `explore`: `act` 必须消费可信 PageState/ref、执行真实语义参数并返回分阶段 outcome。
- `agent-tools`: MCP/REST 等价暴露动作前置条件、completion/postcondition 与结构化拒绝。
- `mcp-server`: 统一映射 stale/blocked/focus/timeout/cancel 等动作错误与 outcome。
- `replay-interpreter`: 回放节点等待声明的完成/断言状态，定位失败和动作失败进入既有 self-heal hook。
- `behavior-synthesis`: 语义 scroll/select/click/type 继续按身份采样轨迹与停顿，不接受固定逐帧数据或生产加速语义。
- `driver-cdp`: 删除中心点击 fallback，执行真实 select/scroll 参数并返回可核验输入/导航/稳定状态。

## Architecture Impact

- 依赖 `harden-browser-perception-state` 的 `snapshot_id/epoch`、blocker 和 candidate safety 契约；没有可信 epoch 时安全敏感元素动作必须 degraded/rejected。
- 复用 BrowserNode、`internal/orchestrator/act.go`、`internal/interpreter`、`internal/behavior` 和既有 wait/assert/self-heal 接口，不新建第二套动作引擎。
- 控制面拥有语义 intent、策略、deadline 与 postcondition；driver 拥有最终 target revalidation、输入注入、焦点/导航信号和停止剩余输入的责任。
- 该 change 不实现 OS input backend；`cdp_fallback` 可作为诚实降级运行，T2 第③层/高隐身声明必须等待 `deliver-native-input-backend`。
- 不拥有感知 schema/blocker 分类、自愈算法、production daemon 总装或跨站业务决策。

## Impact

- 主要代码：`api/proto/**`、`internal/orchestrator/act.go`、`internal/agenttools/**`、`internal/mcpserver/**`、`internal/interpreter/**`、`internal/behavior/**`、`drivers/driver-cdp/driver_cdp/{session.py,humanize.py,server.py}`。
- 测试：静态无中心 fallback 守卫、契约测试、动作副作用计数、受控真实 Chrome select/scroll/focus/navigation/postcondition 测试、MCP/REST 等价测试。
- API：仅 additive fields；旧 driver 不能证明 ref epoch 或 completion 时必须标 degraded，调用方不得把旧空响应视为成功。
- 安全：取消/超时/阻断/焦点漂移后不再注入；日志与轨迹不含 secret 或逐帧生物特征；确定性动作路径 0 Token。
