# semantic-action-safety Specification

## Purpose
TBD - created by archiving change enforce-safe-semantic-browser-actions. Update Purpose after archive.
## Requirements
### Requirement: 元素动作在输入前验证页面租约
每个元素动作 MUST 绑定 session/page、`action_id`、expected `snapshot_id/epoch` 与 element `ref`；系统 MUST 在首个输入事件前验证 epoch、ref、bbox、visibility、occlusion、enabled、blocker、focus/policy 与 deadline。任一安全前置失败 MUST fail closed，且 input event 数为 0。

#### Scenario: stale ref 零副作用拒绝
- **WHEN** 动作 expected epoch 小于当前 document epoch
- **THEN** 返回 `ACTION_STALE_REF`、`side_effect_state=none`，鼠标/键盘/滚轮事件计数均为 0

#### Scenario: 遮挡目标不回落中心点击
- **WHEN** ref 未解析到可见未遮挡 bbox 或目标被 modal 覆盖
- **THEN** 返回 `ACTION_TARGET_NOT_ACTIONABLE`，不点击 viewport center 或任何猜测坐标

#### Scenario: 显式 scroll into view 后重新验证
- **WHEN** 目标离屏且 intent 明确允许 `scroll_into_view`
- **THEN** 系统先把滚动记录为副作用，再采集并重新验证 epoch/ref；重新验证失败时不执行目标 click/type/select

### Requirement: 动作结果区分输入、副作用、稳定与断言
系统 MUST 返回结构化 `ActionOutcome`，至少包含 action_id、expected/observed epoch、阶段时间、input path、`side_effect_state`、navigation/stability/postcondition 状态和稳定 error code；输入已注入 MUST NOT 单独被视为目标成功。

#### Scenario: 输入完成但后置条件失败
- **WHEN** click 输入已完成且页面稳定，但声明的 URL/element postcondition 未满足
- **THEN** outcome 标记 input complete、stable、assertion failed 与完整 side effect，不返回 success

#### Scenario: 导航开始后超时
- **WHEN** click 触发导航但在 deadline 前未达到 wait policy
- **THEN** outcome 标记 navigation started、timeout 和 partial/unknown side effect，调用方不得自动重复注入

#### Scenario: 无后置条件时等待稳定
- **WHEN** 动作未声明 postcondition
- **THEN** 只有声明的 wait policy 达到 stable 才可返回成功终态，event injected 不是成功终态

### Requirement: 非幂等动作以 action_id 防重复注入
同一 session/page 内相同 `action_id` MUST 至多注入一次；重复请求 MUST 返回首个 attempt 的已有或当前 outcome，不重新产生输入。不同 action_id 的重试 MUST 由上层显式决定并重新验证当前 PageState。

#### Scenario: 响应丢失后重发不重复点击
- **WHEN** 首次点击已注入但响应丢失，调用方以相同 action_id 重发
- **THEN** driver 返回该 attempt 的 outcome，点击事件总数仍为 1

### Requirement: 取消、超时与焦点漂移停止剩余输入
系统 MUST 在长键入、分段滚动或轨迹执行期间观察取消、deadline、page epoch 和目标焦点；条件失效后 MUST 停止尚未注入的事件，并如实返回已发生副作用，MUST NOT 声称回滚。

#### Scenario: 键入中焦点被窃取
- **WHEN** HumanType 尚未完成且焦点离开目标元素
- **THEN** driver 停止剩余按键，返回 `ACTION_FOCUS_LOST`、已输入字符计数与 `side_effect_state=partial`

#### Scenario: 取消发生在首个输入前
- **WHEN** context 在 precondition validation 阶段取消
- **THEN** 返回 cancelled、`side_effect_state=none` 且输入事件计数为 0

### Requirement: 语义动作确定执行且零认知调用
click/type/select/scroll/navigate/wait/postcondition 的编排 MUST 只经 BrowserNode、behavior synthesizer、deterministic wait/assert 与 policy 执行；正常路径和 L1 之前不得调用 LLM，且不得在技能中保存逐帧轨迹。

#### Scenario: 相同控制流重采样拟人行为
- **WHEN** 对同一语义动作执行两次合法 attempt
- **THEN** 控制流与 postcondition 一致，轨迹/时序不逐帧相同，底座 LLM 调用为 0
