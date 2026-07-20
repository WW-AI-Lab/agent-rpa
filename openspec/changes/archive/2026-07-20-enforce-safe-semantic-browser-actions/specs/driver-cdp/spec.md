## ADDED Requirements

### Requirement: driver-cdp 对 ref 和焦点做输入前最终校验
`driver-cdp` MUST 在首个输入事件前验证 expected epoch、ref、bbox、visibility、occlusion、enabled 与目标焦点条件；校验失败 MUST 返回结构化 rejection 和零事件，MUST NOT 回落 viewport center、历史坐标或任意猜测位置。

#### Scenario: 未解析 ref 不点击中心
- **WHEN** HumanClick 的 ref 无法在 expected epoch 解析
- **THEN** driver 返回 `ACTION_STALE_REF` 或 `ACTION_TARGET_NOT_FOUND`，输入 probe 中鼠标事件为 0

#### Scenario: 静态守卫禁止中心 fallback
- **WHEN** 运行 driver action safety 静态检查
- **THEN** 生产代码不存在 unresolved target → viewport center input 的路径

### Requirement: driver-cdp 实现真实 Select 与 Scroll intent
`driver-cdp` MUST 按 value/label/index 执行原生 select 并验证最终 selected option 与 input/change 事件；MUST 按 direction/distance/unit/container/scroll_into_view 执行分段拟人滚动并返回实际 delta/position。未知或歧义参数 MUST 在输入前拒绝。

#### Scenario: 原生 select 真实改变值
- **WHEN** 对 `<select>` 指定唯一 option value
- **THEN** 控件值变为该 value、应有 input/change 事件触发，outcome 报告实际值和 asserted 状态

#### Scenario: 容器滚动不误滚页面
- **WHEN** scroll intent 指定嵌套容器 ref 与向下距离
- **THEN** 实际滚动发生在该容器，页面根 scroll position 不发生超出容差的变化

### Requirement: driver-cdp 返回分阶段 outcome 并停止剩余输入
driver MUST 报告 input、navigation、stability、postcondition 与 side-effect 状态；取消、deadline、focus loss 或 epoch 变化后 MUST 停止尚未注入的轨迹、按键和滚轮事件。相同 action_id MUST 不重复注入。

#### Scenario: 键入中取消停止后续按键
- **WHEN** HumanType 在注入部分字符后收到取消
- **THEN** driver 停止剩余按键并返回 partial side effect、已输入数量和 cancelled，不声称回滚

#### Scenario: 重复 action_id 只注入一次
- **WHEN** 同一 action_id 的 HumanClick 到达两次
- **THEN** 页面只收到一个点击事件，第二个响应复用首个 outcome
