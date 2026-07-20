## ADDED Requirements

### Requirement: 回放节点等待语义动作完成与后置条件
解释器 MUST 通过共享 SemanticActionExecutor 执行动作节点，并按节点声明等待 stable/asserted 终态；input injected/input complete 不得推进 action_graph。stale/ref/action/postcondition failure MUST 以明确 failure class 进入既有 on_fail/self-heal hook，禁止解释器自动重复非幂等输入。

#### Scenario: 断言通过后才推进
- **WHEN** click 节点声明 element-visible postcondition
- **THEN** 解释器仅在 ActionOutcome.asserted 后进入下一节点；输入完成但断言失败则进入既有失败分流

#### Scenario: 响应未知不自动重复点击
- **WHEN** driver 返回 side_effect unknown 或导航超时
- **THEN** 解释器记录 outcome 并停止/升级，不以新 action_id 自动重放该点击

### Requirement: Select 与 Scroll 节点保留完整语义参数
解释器 MUST 把技能节点中的 select value/label/index 和 scroll direction/distance/unit/container/scroll_into_view 原样绑定为 ActionIntent；禁止把 select 简化为普通 click 或把 scroll 固定为常量距离。

#### Scenario: 换参回放选择正确 option
- **WHEN** 技能输入绑定到 select option value
- **THEN** ActionIntent 使用绑定后的真实 value，driver 验证 selected value 和 change event 后节点才成功
