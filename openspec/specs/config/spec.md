# config Specification

## Purpose
TBD - created by archiving change bootstrap-praxisd-skeleton. Update Purpose after archive.
## Requirements
### Requirement: 配置文件定位与解析
config 能力 SHALL 按以下优先级定位配置：`--config <path>` 命令行参数 > `PRAXIS_CONFIG` 环境变量 > 当前工作目录 `./praxis.config` > 用户目录 `~/.praxis/praxis.config`。配置文件为 YAML 格式；解析失败（语法错误、未知顶层字段、类型不匹配）SHALL 使进程以非零退出码退出并输出指明文件与出错位置的错误日志，SHALL NOT 以部分解析结果继续运行。

#### Scenario: 显式路径优先
- **WHEN** 同时存在 `--config /tmp/a.yaml` 参数与 `./praxis.config` 文件
- **THEN** daemon 加载 `/tmp/a.yaml`，忽略其余候选路径

#### Scenario: 配置语法错误快速失败
- **WHEN** 配置文件包含非法 YAML 或未知顶层 key
- **THEN** 进程启动失败，退出码非零，错误日志包含文件路径与错误说明

### Requirement: 配置结构与默认值
配置 SHALL 至少含以下顶层段，全部可省略并有内置默认值：`daemon`（`listen`，默认 `127.0.0.1:7420`；`shutdown_timeout`，默认 `10s`；`log.format` 默认 `text`、`log.level` 默认 `info`）、`cognition`（Agent 驱动段，默认空 = 未配置，**不是错误**）、`adapters`（inbound 适配器段，默认空）、`vault`（机密库段，默认空）、`orchestrator`（编排/调度/工作队列段，默认空）、`policy`（护栏/站点策略段，默认空）、`observability`（留痕/告警/artifact 治理段，默认空）、`service`（服务化演进段，默认空 = **本地模式**，**不是错误**）。以上各段中，尚未被任一 capability 消费的段 SHALL 仅做结构解析与透传（宽松映射保留原始内容），不实现任何行为；已被 capability 消费的段（如 `cognition` 由 agent-adapter-contract、`vault`/`orchestrator`/`policy`/`observability` 由 orchestration-governance、`service` 由 service-mode）其**详细 schema 与语义校验由对应 capability 的 spec 拥有**，config 能力只负责把该段注册为合法顶层 key（不触发"未知顶层字段"快速失败）、解析结构并透传给消费方。所有新增段默认空即"未配置"的合法状态（守 I-6）。`service` 段缺省即本地模式（控制面经 UDS 挂载本地驱动、SQLite 存储、本地文件 artifacts），是合法的默认状态（守 I-6 / 本地优先）。

#### Scenario: 空配置获得完整默认值
- **WHEN** 加载一个空的（0 字节）`praxis.config`
- **THEN** 解析结果等价于内置默认配置：`daemon.listen` 为 `127.0.0.1:7420`，`log.level` 为 `info`，`cognition`/`adapters`/`vault`/`orchestrator`/`policy`/`observability`/`service` 均为空（`service` 为空即本地模式）

#### Scenario: 占位段结构保留
- **WHEN** 配置中提供了 `cognition`/`adapters`/`vault` 段的任意合法内容
- **THEN** 内容被解析并保存在配置对象中供消费方消费，daemon 行为不因此改变

#### Scenario: 新增治理段被识别为合法顶层 key
- **WHEN** 配置中提供 `orchestrator`/`policy`/`observability` 段的任意合法内容
- **THEN** config 不因这些顶层 key 触发"未知顶层字段"快速失败，内容被解析并透传给对应 capability 消费

#### Scenario: 空治理段不视为错误
- **WHEN** 配置整体缺失 `orchestrator`/`policy`/`observability` 段
- **THEN** daemon 以内置默认（各段为空 = 未配置）正常启动，MUST NOT 报错（守 I-6）

#### Scenario: service 段被识别为合法顶层 key
- **WHEN** 配置中提供 `service` 段的任意合法内容（如 mTLS 证书 `%vault:...%` 占位引用、节点集群、存储后端选择）
- **THEN** config 不因该顶层 key 触发"未知顶层字段"快速失败，内容被解析并透传给 `service-mode` capability 消费

#### Scenario: 空 service 段即本地模式不报错
- **WHEN** 配置整体缺失 `service` 段
- **THEN** daemon 以内置默认（本地模式：UDS/SQLite/本地文件）正常启动，MUST NOT 报错（守 I-6 / 本地优先）

### Requirement: 配置校验
config 能力 SHALL 在启动时校验：`daemon.listen` 为合法的 host:port 且默认约束为 loopback 地址（非 loopback 需显式配置 `daemon.allow_remote: true`）；`log.level`/`log.format` 取值合法；`shutdown_timeout` 为合法的正时长。校验失败 SHALL 使进程以非零退出码退出并逐项列出错误。

#### Scenario: 非法监听地址被拒绝
- **WHEN** 配置 `daemon.listen: "0.0.0.0:7420"` 且未设置 `daemon.allow_remote: true`
- **THEN** 启动失败，错误信息指出监听地址非 loopback 且未显式允许远程

#### Scenario: 非法日志级别被拒绝
- **WHEN** 配置 `daemon.log.level: verbose`
- **THEN** 启动失败，错误信息列出合法取值集合

### Requirement: 机密只以占位符引用（I-5 入口约束）
配置中的机密类字段 SHALL 仅接受 `%vault:<key>%` 占位符引用，config 能力 SHALL NOT 在解析阶段解引用占位符；配置对象的日志化/序列化输出（含 `/statusz` 与错误日志）SHALL 原样保留占位符且 SHALL NOT 出现任何解引用后的明文。

#### Scenario: 占位符原样透传
- **WHEN** 配置某字段值为 `%vault:ecom.login%` 并启动 daemon
- **THEN** 配置对象中该字段保持字符串 `%vault:ecom.login%`，全部日志与 `/statusz` 输出中也仅出现该占位符

#### Scenario: 解析阶段不接触 Vault
- **WHEN** `vault` 段为空且配置中存在 `%vault:...%` 占位符
- **THEN** 配置加载与 daemon 启动照常成功（占位符解引用是运行期后续变更的职责，不属于配置解析）

