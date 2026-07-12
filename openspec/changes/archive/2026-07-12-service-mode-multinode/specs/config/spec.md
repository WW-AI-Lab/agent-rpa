## MODIFIED Requirements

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
