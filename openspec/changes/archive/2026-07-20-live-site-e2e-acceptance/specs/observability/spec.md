## MODIFIED Requirements

### Requirement: Run Store 留痕

`observability` SHALL 提供 **Run Store**，为每个 Run 采集并持久化可审计留痕（蓝图 05 §6）：动作级 Trace（每步定位器命中/耗时/断言结果）、关键帧截图、网络摘要（域/状态码，默认脱敏）。真实回放路径 MUST 在动作图遍历前通过 BrowserNode network-only snapshot 显式启用会话级网络元数据监视，并在遍历结束后读取同一会话的 `NetworkSignal`，按 `request_id` 聚合为网络事件后交 Run Store；采集失败 SHALL fail-open 并如实留下空集，不得改变回放业务结局。留痕 MUST 关联其 `run_id`，MUST 支持按 `run_id` 回看整段执行（会话回放式 Review）。全部留痕出口 MUST 脱敏——只见 `%vault:...%` 占位、无机密明文（守 I-5，与 vault 脱敏协同）。截图/artifacts 落文件系统，其存储治理见"artifact 治理"requirement。

#### Scenario: 动作级 Trace 可回看

- **WHEN** 一个 Run 执行完成后按 `run_id` 查询其 Trace
- **THEN** 返回每步的定位器命中、耗时与断言判定，可据此回看整段执行

#### Scenario: 真实回放网络信号被采集

- **WHEN** 支持 network snapshot 的真实 BrowserNode 完成一次含导航的回放
- **THEN** 回放器 SHALL 在动作前启用监视、动作后读取信号并经 `ReplayTelemetry` 交 Run Store，使该 Run 的网络摘要非空

#### Scenario: 网络采集失败不改变回放结局

- **WHEN** BrowserNode 不支持 network snapshot 或采集返回错误
- **THEN** 回放业务结局保持由动作图执行决定，网络留痕为空且不得伪造事件

#### Scenario: 网络摘要默认脱敏

- **WHEN** Run Store 记录某步的网络摘要
- **THEN** 只记录域与状态码等元数据，不含 URL path、请求/响应 body 与凭据类 header 明文
