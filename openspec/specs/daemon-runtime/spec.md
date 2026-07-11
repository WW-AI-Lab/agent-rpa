# daemon-runtime Specification

## Purpose
TBD - created by archiving change bootstrap-praxisd-skeleton. Update Purpose after archive.
## Requirements
### Requirement: 单二进制守护进程启动
`praxisd` SHALL 构建为单个 Go 二进制（入口 `cmd/praxisd`），启动时完成：加载配置 → 初始化结构化日志 → 装配并按注册顺序启动组件 → 监听健康/状态端点，随后进入前台运行状态。启动完成后 SHALL 输出一条包含版本与监听地址的结构化日志。

#### Scenario: 默认启动成功
- **WHEN** 在存在有效 `praxis.config` 的目录下执行 `praxisd`
- **THEN** 进程在有限时间内（≤5s）完成启动，日志输出 `daemon started` 事件（含 version、listen address），且 `GET /healthz` 返回 `200`

#### Scenario: 无配置文件时以默认值启动
- **WHEN** 配置文件不存在且未指定 `--config`
- **THEN** 进程使用内置默认配置正常启动，并输出一条 warn 级日志说明使用了默认配置

### Requirement: 无 Agent 配置时仍可启动（I-6）
`praxisd` SHALL 在 `cognition` 配置段为空、未配置任何 Agent 驱动适配器、且环境中不存在任何 LLM API 密钥时正常启动，并对外提供全部确定性能力（健康/状态端点、已注册组件）。守护进程二进制 SHALL NOT 链接任何 LLM SDK 依赖。

#### Scenario: 空 cognition 配置启动
- **WHEN** `praxis.config` 中 `cognition` 段为空（或整段缺失），且未设置任何 LLM 相关环境变量
- **THEN** `praxisd` 正常启动，`GET /healthz` 返回 `200`，`GET /statusz` 中 `cognition.configured` 为 `false` 且不视为错误

#### Scenario: 依赖清单不含 LLM SDK
- **WHEN** 检查 `go.mod` 与 `go list -m all` 的模块依赖
- **THEN** 不存在任何 LLM/模型厂商 SDK 依赖（该检查在 CI/tasks 中固化为守护 I-4/I-6 的验证项）

### Requirement: 优雅停止与信号处理
`praxisd` SHALL 捕获 `SIGINT` 与 `SIGTERM`，收到信号后进入 shutdown：停止接受新请求、按组件注册的逆序调用 `Stop`、在可配置的超时（默认 10s）内完成退出并返回退出码 `0`；超时未完成 SHALL 强制退出并返回非零退出码。收到第二次信号 SHALL 立即强制退出。

#### Scenario: SIGTERM 优雅退出
- **WHEN** 运行中的 `praxisd` 收到 `SIGTERM`
- **THEN** 进程按注册逆序停止全部组件，输出 `daemon stopped` 日志，并以退出码 `0` 结束

#### Scenario: 组件 Stop 阻塞触发超时
- **WHEN** 某组件 `Stop` 超过 shutdown 超时仍未返回
- **THEN** 进程记录超时错误日志并以非零退出码强制退出

### Requirement: 组件注册装配点
daemon SHALL 提供组件生命周期接口 `Component`（含 `Name()`、`Start(ctx)`、`Stop(ctx)`）与集中装配点：控制面组件（orchestrator、registry、recorder、crystallizer、interpreter、selfheal、batch、locator、cognition、transport、policy、vault、observability）在装配点以显式顺序注册。本变更中所有组件为**空实现占位**（`Start`/`Stop` 立即成功），后续变更以替换实现的方式接入，SHALL NOT 要求修改生命周期机制。任一组件 `Start` 失败 SHALL 中止启动、逆序停止已启动组件并以非零退出码退出。

#### Scenario: 组件按顺序启动并可见
- **WHEN** `praxisd` 启动完成
- **THEN** 全部注册组件的 `Start` 按注册顺序被调用，且 `GET /statusz` 的 `components` 列表逐一呈现其名称与 `running` 状态

#### Scenario: 组件启动失败中止 daemon
- **WHEN** 任一组件 `Start` 返回错误
- **THEN** daemon 记录该组件名与错误、逆序停止已启动组件，进程以非零退出码退出

### Requirement: 健康与状态端点
daemon SHALL 在配置的本地监听地址暴露 `GET /healthz` 与 `GET /statusz`。`/healthz` 返回 `200` 表示进程存活且全部组件已启动；`/statusz` 返回 JSON，至少包含 `version`、`started_at`、`uptime_seconds`、`components`（每项含 `name`、`state`）与 `cognition.configured`。两个端点 SHALL 默认仅监听 loopback，且响应中 SHALL NOT 出现任何机密明文。

#### Scenario: healthz 存活检查
- **WHEN** daemon 全部组件启动完成后收到 `GET /healthz`
- **THEN** 返回 `200`；若尚在启动或正在 shutdown，返回 `503`

#### Scenario: statusz 状态汇报
- **WHEN** 收到 `GET /statusz`
- **THEN** 返回 `200` 与 JSON body，含 `version`、`started_at`、`uptime_seconds`、逐组件状态列表和 `cognition.configured` 布尔值

### Requirement: 结构化日志
daemon SHALL 使用结构化日志（`log/slog`）输出全部运行日志，支持 `text`/`json` 两种格式与 `debug|info|warn|error` 级别（由配置控制），每条日志含时间戳、级别、组件名字段。日志 SHALL NOT 输出机密明文；来自配置的 `%vault:...%` 占位符 SHALL 原样保留。

#### Scenario: JSON 日志输出
- **WHEN** 配置 `daemon.log.format: json` 并启动 daemon
- **THEN** 标准输出的每行日志均为合法 JSON，且包含 `time`、`level`、`msg` 字段

#### Scenario: 日志级别过滤
- **WHEN** 配置 `daemon.log.level: warn`
- **THEN** `debug`/`info` 级日志不输出，`warn`/`error` 级正常输出

