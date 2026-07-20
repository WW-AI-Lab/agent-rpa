## MODIFIED Requirements

### Requirement: act 原语（拟人单步执行）
底座 SHALL 提供 `act` 原语：在探索 Run 内消费当前可信 PageState 和带 epoch 的 ref，执行限定的语义 click/type/select/scroll/navigate/wait 动作。每步 SHALL 携带唯一 action_id、expected snapshot/epoch、deadline、wait policy 与可选 postcondition；执行前必须完成 blocker/ref/focus/policy 校验，失败时零输入副作用。动作 SHALL 映射到既有 BrowserNode 拟人原语并经 behavior synthesizer 采样，不得暴露裸 click/type 或逐帧轨迹。携带机密文本时 SHALL 仅使用 `secretRef`。结果 SHALL 返回分阶段 ActionOutcome 与新页面状态，输入完成不得自动等同于稳定或断言成功。

#### Scenario: 执行带 epoch 的拟人点击并等待断言
- **WHEN** Agent 以最新 `observe` 返回的 snapshot/epoch/ref 调用 `act`，声明 wait policy 与 postcondition
- **THEN** 底座验证租约后经 HumanClick 执行，返回 input/navigation/stability/assertion outcome 与新 PageState，该步进入录制上下文

#### Scenario: stale 或 blocked 目标零副作用拒绝
- **WHEN** ref epoch 已过期、目标被遮挡或 PageState blocked
- **THEN** `act` 返回稳定结构化错误和 `side_effect_state=none`，不执行任何鼠标、键盘或滚轮事件

#### Scenario: 机密以 secretRef 传入
- **WHEN** Agent 调用 `act` 输入登录口令并以 `%vault:site.login%` 引用传参
- **THEN** 底座把引用透传给 BrowserNode secretRef 通道，明文不出现在入参、outcome、录制轨迹或日志中

#### Scenario: 拒绝非拟人动作类型
- **WHEN** 调用方请求一个不在拟人原语/语义动作白名单内的动作类型
- **THEN** `act` 拒绝请求并返回错误，input event 数为 0

#### Scenario: 重复 action_id 不重复执行
- **WHEN** Agent 因响应不确定而以相同 action_id 重发 act
- **THEN** 返回既有 attempt outcome，不再次注入动作
