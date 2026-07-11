# browser-lifecycle Specification

## Purpose
TBD - created by archiving change browser-runtime-lifecycle. Update Purpose after archive.
## Requirements
### Requirement: 会话生命周期状态机
单个会话 SHALL 由一个显式状态机管理，包含状态 `Idle`、`Launching`、`Warming`、`Ready`、`Busy`、`Recovering`、`Draining`、`Parked`、`LaunchFailed`、`Failed`。合法转移 SHALL 限定为：`Idle→Launching`（收到会话请求）、`Launching→Warming`（进程起 + 注入完成）、`Warming→Ready`（一致性自检通过）、`Warming→LaunchFailed`（启动/自检失败）、`Ready→Busy`（开始执行动作）、`Busy→Ready`（动作完成）、`Busy→Recovering`（崩溃/断连/无响应）、`Recovering→Ready`（从持久化状态重建成功）、`Recovering→Failed`（重试超限）、`Ready→Draining`（空闲超时/被回收）、`Draining→Parked`（保存状态完成）、`Parked→Ready`（命中复用）、`Parked→Idle`（达 TTL 关闭进程）、`LaunchFailed→Idle`、`Failed→Idle`。任何未列出的转移 SHALL 被拒绝并记录为错误。每次状态转移 SHALL 输出含 `session_id`、`from`、`to`、`reason` 字段的结构化日志。

#### Scenario: 会话请求触发按需启动
- **WHEN** 池调度器为一个当前无空闲会话可复用的请求申请会话
- **THEN** 会话从 `Idle` 进入 `Launching`，经 `Warming` 自检通过后到达 `Ready`，全过程状态转移被逐条记录

#### Scenario: 非法转移被拒绝
- **WHEN** 尝试从 `Parked` 直接转移到 `Busy`（未经 `Ready`）
- **THEN** 转移被拒绝，会话状态保持不变，并输出一条 error 日志说明非法转移

#### Scenario: 动作执行进入 Busy 并返回 Ready
- **WHEN** 处于 `Ready` 的会话开始执行一个动作
- **THEN** 会话进入 `Busy`；动作完成后回到 `Ready`，可接受下一个动作或被回收

### Requirement: Warming 阶段一致性自检门（I-3）
会话在进入 `Ready` 之前 SHALL 处于 `Warming` 状态并调用 `BrowserNode.SelfCheck` 获取 `CoherenceReport`，仅当报告表明**指纹面自洽**（无 `navigator.webdriver`、无 `HeadlessChrome` 痕迹、跨面无矛盾）**且地理一致**（时区/语言/`navigator` 与出口 IP 地理对齐）时，才允许 `Warming→Ready`。任一项不通过 SHALL 转移到 `LaunchFailed` 并向池调度器返回结构化拒启原因（至少区分 `CoherenceFail` 与 `GeoMismatch`）。带矛盾的会话 SHALL NOT 被投入使用。

#### Scenario: 自检通过投入使用
- **WHEN** `Warming` 阶段 `SelfCheck` 返回 coherent=true 且地理一致
- **THEN** 会话转移到 `Ready` 并对池可见为可用

#### Scenario: 指纹不自洽拒启
- **WHEN** `SelfCheck` 报告存在跨面矛盾（例如 UA 声称 macOS 但 WebGL 渲染器为 Linux）或检测到 `navigator.webdriver`
- **THEN** 会话转移到 `LaunchFailed`，返回原因 `CoherenceFail`，且该会话不进入 `Ready`

#### Scenario: 地理矛盾拒启
- **WHEN** 出口 IP 地理与画像时区/语言不一致
- **THEN** 会话转移到 `LaunchFailed`，返回原因 `GeoMismatch`，交由池调度器换身份/换出口重试

### Requirement: 崩溃恢复与检查点续跑
当处于 `Busy` 的会话发生崩溃、断连或在可配置超时内无响应时，会话 SHALL 转移到 `Recovering`，并从持久化的 cookies/localStorage、最近记录的当前 URL、以及最近的回放进度检查点重建会话续跑，而非从头开始。恢复 SHALL 重新经过 `Warming` 一致性自检门。重建重试次数 SHALL 受可配置上限约束，超限后转移到 `Failed`。恢复过程 SHALL NOT 丢失或明文落盘任何机密（机密仍只经 Vault 占位引用）。

#### Scenario: 从最近检查点续跑
- **WHEN** `Busy` 会话崩溃且存在一个回放进度检查点
- **THEN** 会话进入 `Recovering`，用持久化 cookies/URL 重建，从最近检查点之后继续执行，而非从技能起点重跑

#### Scenario: 重试超限判定失败
- **WHEN** 重建尝试次数达到配置上限仍未恢复
- **THEN** 会话转移到 `Failed` 并记录失败原因，最终回到 `Idle` 释放资源

#### Scenario: 恢复后重新自检
- **WHEN** `Recovering` 成功重建会话进程
- **THEN** 会话在投入续跑前再次经过 `Warming` 自检门，不通过则按拒启路径处理

### Requirement: 空闲回收不泄漏
处于 `Ready` 的会话在超过可配置空闲超时或被池主动回收时 SHALL 转移到 `Draining`，在 `Draining` 中经 `BrowserNode.SaveState` 持久化会话状态后转移到 `Parked`。达到可配置 TTL 仍未被复用的 `Parked` 会话 SHALL 转移到 `Idle` 并关闭底层浏览器进程，释放其占用的进程、句柄与临时资源。系统 SHALL 保证任何会话最终不会停留在占用进程却永不关闭的状态（无资源泄漏）。

#### Scenario: 空闲超时进入 Draining 并保存状态
- **WHEN** `Ready` 会话空闲时长超过配置的空闲超时
- **THEN** 会话进入 `Draining`，调用 `SaveState` 持久化后进入 `Parked`

#### Scenario: 达 TTL 关闭进程释放资源
- **WHEN** `Parked` 会话在 TTL 内未被复用
- **THEN** 会话进入 `Idle`，底层浏览器进程被关闭，相关句柄/临时目录被释放

#### Scenario: 无泄漏可验证
- **WHEN** 在一轮"启动→空闲→回收→关闭"周期结束后统计进程与句柄
- **THEN** 该会话不再持有存活的浏览器进程或未释放的资源句柄

