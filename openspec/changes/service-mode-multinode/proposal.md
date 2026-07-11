# Proposal: service-mode-multinode

## Why

蓝图从第一天就把"本地优先"与"服务化演进"设计成同一套接口的两种部署形态：蓝图 05 §8 明言"接口/schema 不变，仅换存储与传输"，蓝图 01 §6 明言未来服务化只是"把 UDS 换成 mTLS+TCP、把 NODES 扩成多台形状一致的执行节点"。这条演进路径的全部预留点已在 M0–M5 逐一冻结：`BrowserNode` 契约（`browsernode-contract`）把传输藏在接口之后（守 I-1）；`skill-registry` 的"存储 schema 可移植" requirement 已明文"服务化换 Postgres 时 schema 不变，SQLite 为参考实现"；`multimodal-sensing`/`orchestration-governance` 冻结的 `artifact://run_<id>/step<N>.png` URI 契约把 artifact 存储后端抽象在 URI 之后；`config` 已预留 `daemon.allow_remote` 作为远程监听的显式开关；`mcp-agent-interface` 把 inbound 工具语义与传输解耦并显式"把本地 UDS/loopback → mTLS 只换传输"留给本 change。本 change 就是把这些预留兑现为一次**最小演进**：让单机底座能演进为"控制面 + 多台形状一致执行节点"的服务化形态，而不重写任何能力本体。

本 change 属 **M6 服务化，蓝图明确标记为"可选/最后阶段"**（蓝图 08 路线图 M6、00 §N5 "v1 本地个人工具优先、架构预留服务化"）。因此它的第一原则是**克制**：只换承载与存储、不改能力语义，保持"接口/schema 不变"，随时可整体回退到本地模式。同时，几条架构不变量的"服务化半边"必须由本 change 机器强制而非靠约定：**I-1**——`BrowserNode` 与控制面↔执行节点的挂载从 gRPC over UDS 演进为 mTLS over TCP，契约 14 方法与领域类型**一字不变**、换承载后契约测试仍通过（这是本 change 的核心）；**I-3/R7**——每台执行节点必须各自形状一致（真实宿主 + 真实 Chrome + headful），机器**拒绝非形状一致节点**（如"一台 Linux 起一堆 headless"），形状一致自检（复用 `stealth-selfcheck` 的 `CoherenceReport`）作为节点准入门；**I-5**——mTLS 双向证书/私钥只进 Vault、只经 `%vault:...%` 占位引用；**I-4/I-6**——执行节点的回放/批量仍零 LLM 调用、Token 只在 Agent 侧且计量，无任何 Agent 时仍能跨节点 0 Token 回放/批量。

## What Changes

- **新增服务化演进能力（`service-mode`）**：把本地单机底座演进为"控制面 + 多形状一致执行节点"的服务化形态（蓝图 05 §8 / 01 §6），三条演进切片合为一个内聚边界：
  - **传输演进（守 I-1，核心）**：控制面↔执行节点的 `BrowserNode` 挂载从 gRPC over UDS 演进为可选的 **mTLS over TCP**；契约 14 方法与全部领域类型（`IdentitySpec`/`SessionHandle`/`Tier`/`LocatorBundle`/`CoherenceReport` 等）**不变**，只换承载与鉴权（mTLS 双向证书）；同一套 `browsernode-contract` 契约测试在两种承载下**均须通过**（守 I-1 驱动/传输可替换）。inbound MCP/gRPC/REST 从 loopback 演进为可远程——复用既有 `daemon.allow_remote` + mTLS，工具语义单源不变（复用 `mcp-agent-interface` 语义层）。
  - **多执行节点与形状一致准入门（守 I-3/R7）**：控制面调度多台"形状一致执行节点"（每台真实宿主 + 真实 Chrome + headful）；节点注册、健康心跳、故障转移；**机器强制拒绝非形状一致节点**——形状一致准入门复用 `stealth-selfcheck` 的 `SelfCheck`/`CoherenceReport`，`usable=false`（含 headless/webdriver 痕迹）即拒绝该节点接入调度，杜绝"Linux headless 集群"（R7）。
  - **存储演进（守 schema/URI 契约不变）**：控制面存储从 SQLite 演进为 Postgres、artifacts 从本地文件演进为对象存储（S3 兼容参考实现）；**schema 与 `artifact://` URI 契约不变**——经既有 Go 存储接口抽象切换后端（兑现 `skill-registry` "存储 schema 可移植" 与 `multimodal-sensing` 的 URI 契约），上层能力不感知后端、不改任何 requirement。
- **修改 `browsernode-contract`**：`BrowserNode gRPC 服务契约` requirement 中"该服务 MUST 通过 gRPC over UDS 暴露"这一承载绑定，演进为"MUST 通过 gRPC 暴露；本地默认经 UDS，服务化 MAY 经 mTLS over TCP 暴露给远程控制面"——14 方法集合、领域类型与"上层只依赖契约"约束**逐字不变**。这是 I-1 "只换承载、契约不变"的落点；论证见 design。
- **修改 `config`**：`配置结构与默认值` requirement 注册一个可省略、默认空（= 本地模式）的 `service` 顶层段（承载 mTLS 证书占位引用、节点集群、存储后端选择）。`config` 的"未知顶层字段报错"约束要求新增顶层段必须先注册，否则启动即失败——沿用 `orchestration-governance` 注册治理段、`agent-adapter-contract` 细化 `cognition` 段的既定模式（config 只注册顶层 key + 结构透传，段内详细 schema 归 `service-mode` 拥有）。
- 明确不做（Non-Goals，边界见 design）：
  - 控制面业务能力本体——orchestration/batch/mcp/self-heal 各归其 change，本 change 只把其**存储后端与传输承载**演进、不改其语义。
  - 隐身档位/指纹/行为本体（M3 `stealth-ladder-tiers`/`fingerprint-coherence`/`behavior-synthesis`）；本 change 只**消费** `stealth-selfcheck` 的一致性自检作为节点准入门，不改其能力。
  - 具体云厂商 Postgres/对象存储选型锁定——本 change 定义**后端抽象 + Postgres/S3 兼容参考实现**，不锁厂商。
  - AGPL 合规法律结论（R2）——本 change 标注"服务化分发需评估 nodriver AGPL 义务"作为**已知边界/Open Question**，不下法律结论。
- 无破坏性变更：`service` config 段可省略、缺省即本地模式（守 I-6/本地优先）；`browsernode-contract` 的 MODIFIED 是"放宽承载绑定"的向后兼容演进（本地 UDS 语义完全保留、14 方法不变），不改任何 proto message 与领域类型；不改 `skill-registry`/`daemon-runtime`/`session-pool`/`stealth-selfcheck` 的既有 requirement。

## Capabilities

### New Capabilities

- `service-mode`: 服务化演进能力——传输演进（`BrowserNode` 与控制面↔节点挂载 UDS → 可选 mTLS+TCP，14 方法与领域类型不变、契约测试跨承载复用；inbound MCP/gRPC/REST loopback → 远程经 allow_remote+mTLS）；mTLS 双向鉴权（证书/私钥只经 `%vault:...%`，I-5）；多执行节点（注册/健康心跳/故障转移）；形状一致准入门（复用 `SelfCheck`/`CoherenceReport` 机器拒绝非形状一致节点，守 I-3/R7）；存储演进（控制面 SQLite → Postgres、artifacts 本地 → 对象存储，经后端抽象、schema 与 `artifact://` URI 契约不变，兑现 `skill-registry`/`multimodal-sensing` 预留）；本地优先默认与整体回滚（`service` 段缺省即本地 UDS/SQLite/文件）；服务化保持 0 Token 回放不变量（执行节点回放/批量零 LLM、无 Agent 仍跨节点 0 Token，守 I-4/I-6）。落地 M6 里程碑验收（蓝图 05 §8）。

### Modified Capabilities

- `browsernode-contract`: `BrowserNode gRPC 服务契约` requirement 修改——承载绑定从"该服务 MUST 通过 gRPC over UDS 暴露"放宽为"MUST 通过 gRPC 暴露；本地默认 UDS、服务化 MAY 经 mTLS over TCP 暴露给远程控制面"；14 方法集合、领域类型与"上层只依赖契约、不依赖具体驱动私有能力"约束逐字不变（守 I-1）。取舍论证（为何 MODIFIED 而非在 `service-mode` 新增 requirement）见 design。
- `config`: `配置结构与默认值` requirement 修改——注册可省略、默认空（= 本地模式）的 `service` 顶层段（宽松映射透传，段内 schema 归 `service-mode` 拥有），使该顶层 key 不被"未知顶层字段"约束拒绝。取舍论证见 design（对称于 orchestration-governance 注册治理段）。

## Architecture Impact

- **依赖（按 capability 名引用）**：
  - `browsernode-contract`（M0，已归档）：本 change 的传输演进围绕其 14 方法契约展开——只换承载与鉴权，契约测试骨架（其"契约测试保证驱动可替换" requirement 提供的 fake 驱动 + 同一组行为约束）在 mTLS+TCP 承载下**须无修改即通过**，作为 I-1 的机器守护；本 change **MODIFIED** 其承载绑定这一句（唯一 spec 级行为变化）。
  - `driver-cdp`（M0，已归档）：其"作为受控子进程经 gRPC over UDS 挂载" requirement 描述驱动在**其所在执行节点本地**经 UDS 挂到节点运行时——该 node-local UDS 挂载在服务化下**保持不变**（驱动 + Chrome 始终与节点运行时同宿主共置，守 R7）；服务化插入的 mTLS+TCP 跳是**控制面↔节点**这一层，属 `browsernode-contract` 承载，不改 `driver-cdp`（论证见 design）。
  - `skill-registry`（M0，已归档）：其"存储 schema 可移植" requirement 已明文"服务化换 Postgres 时 schema 不变、SQLite 为参考实现"——本 change 实现 Postgres 后端是**兑现该预留**（非改契约，同构 self-heal 兑现 trust_score 预留），经其既有 Go 存储接口切换，故**不 MODIFIED skill-registry**（论证见 design）。
  - `multimodal-sensing`/`observability`（M2/M4）：artifacts → 对象存储沿用其冻结的 `artifact://run_<id>/step<N>.png` URI 契约，只替换存储后端，回读契约不变，不 MODIFIED。
  - `stealth-selfcheck`（M0，已归档）：节点形状一致准入门**复用**其 `SelfCheck`/`CoherenceReport`（`usable` 判定 + 无 webdriver/headless 痕迹探针）作为节点接入调度的门禁；本 change 是其消费方，不改其能力（守 I-3/R7）。
  - `session-pool`（M1，已归档）：服务化在其"按域并发与速率护栏"之上叠加**节点选择层**——控制面先选一台形状一致、健康的执行节点，再委派该节点本地的 session-pool 调度；session-pool 的会话调度契约（暖复用/LRU+TTL/护栏/代理）**不变**，不 MODIFIED（论证见 design）。
  - `daemon-runtime`（M0，已归档）：inbound 远程监听复用其既有 `daemon.allow_remote` 机制 + 本 change 的 mTLS 承载；健康/状态端点默认仍 loopback，不 MODIFIED。
  - `mcp-agent-interface`（M5，同期提案）：inbound 工具语义单源由其拥有，本 change 只把其传输承载从 loopback/UDS 演进为远程 mTLS+TCP（**接口语义零变化**，其 design 已把该演进边界显式留给 M6）；**协调点**：传输承载切换。
  - `orchestration-governance`（M4，同期提案）：控制面存储后端切换（SQLite → Postgres、artifacts 本地 → 对象存储）作用于其 run-model/observability 的存储层——其 design 已把"存储 schema 可移植/artifact URI 不变"作为 M6 演进边界预留；**协调点**：存储后端切换；本 change 与其**同时 MODIFIED `config` 的同一 requirement**（各自注册不同顶层段，additive 非冲突，archive 顺序 rebase）。
- **接口边界（为演进预留）**：存储后端抽象是 SQLite↔Postgres、本地文件↔对象存储切换的唯一接缝（复用既有 Go 存储接口，不新建并行数据面）；控制面↔节点的 mTLS gRPC 承载是本地 UDS 承载的替换点（契约不变）；节点准入门是 R7 的机器强制点（复用 `CoherenceReport`）。
- **数据模型**：不新增任何领域实体——存储 schema（SKILL/SKILL_VERSION/LOCATOR/RUN/… 与 `artifact://` URI）逐字复用，只换承载引擎（SQLite/Postgres）与 blob 后端（本地文件/对象存储）；节点注册/健康为控制面进程内 + 可选持久化的运行态，非领域数据。
- **配置**：新增可省略、默认空的 `service` 顶层段（mTLS 证书 `%vault:...%` 占位引用、节点集群/发现、存储后端选择、远程监听开关），缺省即本地模式（守 I-6/本地优先）；**MODIFIED config** 注册该段。
- **代码位置**：`internal/service/`（服务化装配：节点注册表/健康心跳/故障转移/形状一致准入门、mTLS 承载装配）、`api/proto/browsernode.proto`（承载注释与 mTLS 承载说明，proto message 不变）、`internal/transport/`（控制面侧 BrowserNode 客户端承载从 UDS dialer 扩为 mTLS+TCP dialer）、`internal/registry/`+`internal/locator/`（存储后端抽象扩 Postgres 实现，schema 不变）、`internal/sensing/artifact.go`（artifact 后端抽象扩对象存储实现，URI 不变）、`internal/config/`（`service` 段注册与解析）、`cmd/praxisd/main.go`（按 `service` 段装配本地/服务化两形态）。
- **测试模式**：沿用既有模式——契约测试（`browsernode-contract` 同一套测试跨 UDS/mTLS+TCP 承载复用，守 I-1）+ 不变量守护测试（I-3/R7 非形状一致节点被拒准入门否定用例、I-5 证书只经 Vault 否定用例、I-4/I-6 节点回放 token_cost=0 与无 Agent 跨节点批量）+ 存储可移植测试（同 schema 双后端读写一致、`artifact://` URI 跨后端回读）+ 集成（mTLS 双向鉴权握手、节点心跳/故障转移、整体回滚到本地）。

## Impact

- 新增代码：`internal/service/`（节点注册表/健康心跳/故障转移/形状一致准入门、mTLS 承载装配及其单测）；`internal/transport/` 控制面侧 BrowserNode 客户端承载扩展（UDS + mTLS+TCP dialer）；`internal/registry/`+`internal/locator/` 的 Postgres 存储后端实现（既有 Go 接口之下，schema 不变）；`internal/sensing/artifact.go` 的对象存储后端实现（URI 不变）；`internal/config/` 的 `service` 段解析。
- 修改代码：`api/proto/browsernode.proto`（承载注释扩 mTLS 说明，service/message 定义不变）；`internal/config/config.go`+`validate.go`（注册 `service` 顶层段）；`cmd/praxisd/main.go`（按 `service` 段装配本地/服务化两形态，缺省本地）。
- 依赖：mTLS 走 Go 标准库 `crypto/tls`（gRPC transport credentials）；Postgres 后端引入一个成熟 driver（选型在 design/Open Questions 收敛，仅在服务化装配时使用，不进本地默认构建路径）；对象存储走 S3 兼容 SDK（同上，参考实现不锁厂商）；不新增控制面认知/LLM 依赖（守 I-4/I-6）。
- 下游解锁：M6 里程碑验收（蓝图 05 §8 "多形状一致执行节点服务化"）；为 `orchestration-governance` 的控制面存储、`mcp-agent-interface` 的 inbound 承载提供 M6 演进落点。
- 已知边界（不下结论，见 Open Questions）：nodriver AGPL-3.0 在**服务化联网分发**下的开源义务须评估（R2）；具体云厂商 Postgres/对象存储选型不在本 change 锁定。
- 无破坏性变更：`service` 段缺省即本地模式；`browsernode-contract` MODIFIED 为向后兼容承载放宽（本地 UDS 保留、14 方法与领域类型不变）；可整体回退本地模式（撤 `service` 段 → 本地 UDS/SQLite/文件）。
