## Context

蓝图把"本地优先"与"服务化"设计为**同一套接口的两种部署形态**：蓝图 05 §8 的演进图把 `v1 本地(praxisd + SQLite + 本机 Chrome 驱动)` 到 `vN 服务化(控制面 Postgres+对象存储 + 多台形状一致执行节点)` 的箭头明文标注为"接口/schema 不变，仅换存储与传输"；蓝图 01 §6 明言未来服务化就是"把 UDS 换成 mTLS+TCP、把 NODES 扩成多台形状一致的执行节点"。本 change 属 **M6 服务化，蓝图明确标记为"可选/最后阶段"**（蓝图 08 M6、00 §N5 "v1 本地个人工具优先、架构预留服务化"）——它是**架构预留的演进能力，非 v1 必需**，因此第一原则是克制：只兑现已冻结的预留、只换承载与存储、不改任何能力语义，且随时可整体回退本地模式。

演进所需的预留点在 M0–M5 已逐一冻结：

- **M0 `browsernode-contract`（已归档）**：`BrowserNode` 14 方法契约把传输藏在接口之后（守 I-1），其"契约测试保证驱动可替换" requirement 提供了以契约为唯一真理源、对任意实现施加同一组行为约束的测试骨架 + in-memory fake 驱动。其"BrowserNode gRPC 服务契约" requirement 目前含一句承载绑定"该服务 MUST 通过 gRPC over UDS 暴露"。
- **M0 `skill-registry`（已归档）**：其"存储 schema 可移植" requirement 已明文"本地 SQLite 起步，服务化换 Postgres 时 schema 不变……存储访问 MUST 经由 Go 接口抽象，SQLite 为本变更的参考实现"——为本 change 的 Postgres 后端预留了兑现点。`internal/registry`（`store.go`/`sqlite.go`/`migrate.go`）与 `internal/locator`（`sqlite.go`/`migrate.go`）是既有 SQLite 参考实现。
- **M0 `stealth-selfcheck`（已归档）**：`SelfCheck` 产出 `CoherenceReport`（`usable` 判定 + 无 webdriver/headless 痕迹 + 指纹面自洽 + 传输形状合规探针），本 change 复用它作为节点形状一致准入门。
- **M0 `config`（已归档）**：`daemon.allow_remote` 已作为远程监听的显式开关存在（`internal/config/validate.go`）；"未知顶层字段报错"约束意味着新增顶层段必须先注册。既有 `cognition`/`adapters`/`vault`/`runtime` 宽松映射段是"config 注册顶层 key + 消费方拥有段内 schema"模式的先例。
- **M2/M4 `multimodal-sensing`/`observability`**：`artifact://run_<id>/step<N>.png` URI 契约冻结（`internal/sensing/artifact.go` 是本地文件参考实现，落盘前遮罩守 I-5）。
- **M5 `mcp-agent-interface`（同期提案）**：inbound 工具语义与传输解耦，其 design 明文"本地 UDS/loopback → mTLS 服务化的传输演进边界……保持工具语义与传输解耦（语义单源、传输可换），是其演进的接口基础"。
- **M4 `orchestration-governance`（同期提案）**：其存储 schema 可移植接口"是 M6 `service-mode-multinode` 换 Postgres/对象存储的边界"；其已 MODIFIED `config` 的"配置结构与默认值"注册治理段。

约束（不可违背）：

- **I-1（本 change 核心）**：`BrowserNode` 与控制面↔执行节点挂载从 gRPC over UDS 演进为 mTLS over TCP，契约 14 方法与全部领域类型**逐字不变**，换承载后同一套契约测试仍通过；上层不感知承载形态。
- **I-3 / R7**：每台执行节点各自形状一致（真实宿主 + 真实 Chrome + headful），机器拒绝非形状一致节点（Linux headless 集群），形状一致自检作为准入门。
- **I-4 / I-6**：执行节点回放/批量零 LLM，Token 只在 Agent 侧且计量；无 Agent 时仍能跨节点 0 Token 回放/批量。
- **I-5**：机密只进 Vault，mTLS 证书/私钥只经 `%vault:...%` 占位引用，明文不落配置/日志/留痕。

stakeholders / 下游：M6 里程碑验收（蓝图 05 §8 "多形状一致执行节点服务化"）；`orchestration-governance`（控制面存储后端切换的边界）；`mcp-agent-interface`（inbound 承载切换的边界）。

## Goals / Non-Goals

**Goals:**

- 传输演进：控制面↔执行节点的 `BrowserNode` 挂载 UDS → 可选 mTLS+TCP，14 方法与领域类型不变、契约测试跨承载复用（守 I-1）；inbound MCP/gRPC/REST loopback → 远程（复用 `daemon.allow_remote` + mTLS，语义单源不变）。
- mTLS 双向鉴权：控制面↔节点互验证书，证书/私钥只经 `%vault:...%`（守 I-5）。
- 多执行节点：注册/健康心跳/故障转移；形状一致准入门复用 `SelfCheck`/`CoherenceReport` 机器拒绝非形状一致节点（守 I-3/R7）。
- 存储演进：控制面 SQLite → Postgres、artifacts 本地 → 对象存储，经既有 Go 存储接口/`artifact://` URI 抽象切换后端，schema/URI 契约不变（兑现 `skill-registry`/`multimodal-sensing` 预留）。
- 本地优先默认与整体回滚：`service` 段缺省即本地 UDS/SQLite/文件，可整体回退。
- 服务化保持 0 Token 回放不变量（守 I-4/I-6）。

**Non-Goals:**

- 不改控制面业务能力本体（orchestration/batch/mcp/self-heal 各归其 change，本 change 只换其存储后端与传输承载、不改语义）。
- 不改隐身档位/指纹/行为本体（M3）；只**消费** `stealth-selfcheck` 作为节点准入门，不改其能力。
- 不锁定具体云厂商 Postgres/对象存储——只定义后端抽象 + Postgres/S3 兼容参考实现。
- 不下 AGPL 合规法律结论（R2）——标注 nodriver 服务化分发义务为已知边界/Open Question。
- 不改任何 proto message 与领域类型；不改 `skill-registry`/`daemon-runtime`/`session-pool`/`stealth-selfcheck` 既有 requirement。

## Architecture Assessment

### Existing Design Reuse

- **`browsernode-contract`（M0）**：14 方法契约与领域类型是承载演进的不变核心；其契约测试骨架 + in-memory fake 驱动被本 change 复用为 I-1 的机器守护——同一套测试在 UDS 与 mTLS+TCP 承载下均须通过（其"契约测试保证驱动可替换" requirement 的直接兑现）。承载绑定这一句是唯一 spec 级行为变化点（MODIFIED，见 D2）。
- **`skill-registry` / `locator-repository`（M0/M2）**：既有 SQLite 存储经 Go 接口抽象（`registry.Registry`、`internal/registry/store.go`、`internal/locator/store.go`）与版本化迁移（`migrate.go`）；本 change 在同一接口之下新增 Postgres 实现、schema 逐字复用——兑现 `skill-registry` "存储 schema 可移植" requirement，不改其接口与既有 requirement（见 D4）。
- **`stealth-selfcheck`（M0）**：`SelfCheck`/`CoherenceReport` 复用为节点形状一致准入门（`usable=false` 即拒绝接入），不重写探针（见 D7）。
- **`multimodal-sensing`（M2）/`observability`（M4）**：`internal/sensing/artifact.go` 的 `ArtifactStore` 接口与 `artifact://` URI 契约复用；本 change 在同一接口下新增对象存储实现、URI 逐字不变、落盘前遮罩（I-5）跨后端一致（见 D5）。
- **`config`（M0）**：`daemon.allow_remote` 复用为远程监听开关；`service` 段沿用"config 注册顶层 key + 消费方拥有段内 schema"模式（`cognition`/`runtime` 宽松映射先例、`orchestration-governance` 注册治理段先例）。
- **`session-pool`（M1）**：会话调度契约（暖复用/LRU+TTL/按域护栏/代理）复用不变；服务化在其上叠加节点选择层（见 D9）。
- **`daemon-runtime`（M0）**：组件装配点与 `Component` 接口复用；`internal/service/` 以组件形态接入、缺省本地模式为空转（对齐 transport 组件"无驱动空池"的既有形态）。
- **测试模式**：沿用契约测试 + 不变量守护测试（静态 import 校验 + 运行时断言）+ 内存 SQLite + fake 依赖注入。

无法复用、需本 change 新建的：mTLS 承载装配（控制面侧 mTLS+TCP dialer + 节点侧 mTLS server credentials）、节点注册表/健康心跳/故障转移、形状一致准入门编排（消费 `CoherenceReport`）、Postgres 存储后端实现（既有接口之下）、对象存储 artifact 后端实现（既有接口之下）、`service` 段解析与本地/服务化两形态装配——这些是"服务化演进"的本体，代码库中除本地形态外无既有实现。

### Boundaries and Ownership

- **capability 归属与代码位置**：`service-mode` → `internal/service/`（节点注册表/健康心跳/故障转移/形状一致准入门、mTLS 承载装配；以 `daemon.Component` 形态接入，缺省本地模式空转）。承载/存储后端实现落在既有包的既有接口之下：控制面 BrowserNode 客户端承载扩展在 `internal/transport/`；Postgres 后端在 `internal/registry/`+`internal/locator/`；对象存储后端在 `internal/sensing/artifact.go`；`service` 段解析在 `internal/config/`；本地/服务化装配选择在 `cmd/praxisd/main.go`。
- **调用关系**：`internal/service`（服务化装配）→ 选节点（形状一致准入门消费 `stealth-selfcheck.CoherenceReport`）→ 委派该节点本地 `session-pool` 调度会话 → 经 mTLS+TCP `BrowserNode` 客户端执行。存储后端切换经既有 Go 接口，上层能力零改动。**无调用边**：`internal/service` → 任何 Agent 适配器/LLM SDK（服务化不引入认知依赖，守 I-4/I-6）；`internal/service` → 具体驱动库（只经 `BrowserNode` 契约，守 I-1）。
- **拓扑与承载分层**（守 R7 的关键）：
  - 本地模式：`控制面 → (gRPC over UDS) → 驱动子进程 → Chrome`，全部同宿主共置。
  - 服务化模式：`控制面 → (gRPC over mTLS+TCP) → 执行节点运行时 → (gRPC over UDS) → 驱动子进程 → Chrome`。节点运行时、驱动、Chrome **始终同宿主共置**（一台真实宿主，守 R7）；服务化只在**控制面↔节点**这一跳把 UDS 换为 mTLS+TCP。
- **数据/状态所有权**：领域存储 schema 与 `artifact://` URI 的所有权仍在各既有 capability（registry/locator/sensing/observability），本 change 只换承载引擎/blob 后端，不拥有领域数据；节点注册/健康/准入状态归 `internal/service`（进程内 + 可选持久化的运行态，非领域数据）；mTLS 证书明文只驻进程内存（Vault 解引用后），落盘/留痕只见占位（归 Vault + `service`）。
- **失败/超时/取消/并发/资源释放**：节点心跳超时 → 移出可调度集合 + 未完成 Run 故障转移（重调度到其它形状一致节点或按幂等边界安全收尾，复用 orchestration 的崩溃恢复幂等边界）；mTLS 握手失败 → 拒绝连接、节点不接入；存储后端不可用 → 按既有接口错误语义降级/上报（不因后端切换改变上层错误处理）；服务化承载/存储装配失败在启动期快速失败（配置可修）。

### Options and Rationale

- **transport + storage + scheduling 三切面合为一个 change vs 拆分**——选**合为一个内聚"服务化演进"边界**。蓝图 05 §8 把三者作为同一次演进的三个方面（"仅换存储与传输" + "扩成多台形状一致执行节点"），且三者共享同一原则（接口/schema 不变、可整体回退、本地优先默认）与同一 opt-in 开关（`service` 段）。拆成三个 change 会制造密集的跨 change gate（承载切换依赖节点调度、节点调度依赖存储后端可查）与循环提案依赖，且 M6 是可选/最后阶段，拆分的规格漂移风险远高于收益。控制复杂度靠内部按切面切分并发切片（见 tasks Parallelization），而非切成三个 change。
- **承载演进：MODIFIED `browsernode-contract` vs 在 `service-mode` 新增 requirement**（D2 详述）——选 **MODIFIED**。既有"该服务 MUST 通过 gRPC over UDS 暴露"是**规定性**约束，服务化用同一 `BrowserNode` 服务经 mTLS+TCP 承载会与之直接矛盾——不修改则归档后 spec 自斥（一边"MUST UDS"、一边 mTLS+TCP 承载同一服务）。这与 `mcp-agent-interface` D6 选 MODIFIED 的处境同构（既有禁止性/规定性文本被本 change 直接推翻）。MODIFIED 保持 header 不变、14 方法与领域类型逐字不变、只放宽承载绑定一句。
- **`driver-cdp` 是否 MODIFIED**（D3）——选**不改**。其"作为受控子进程经 gRPC over UDS 挂载"描述驱动在**其所在节点本地**的挂载，服务化下驱动 + Chrome + 节点运行时始终同宿主共置、该 node-local UDS 挂载不变；mTLS+TCP 跳插在控制面↔节点（`browsernode-contract` 承载层），不触及 driver-cdp。
- **存储演进：兑现 `skill-registry` 预留 vs MODIFIED `skill-registry`**（D4）——选**兑现预留、不 MODIFIED**。其"存储 schema 可移植" requirement 已明文把 Postgres 后端留给服务化且 schema 不变、访问经 Go 接口——实现 Postgres 后端是兑现该预留，同构 self-heal 兑现 trust_score 预留、locator 消费预留接口。MODIFIED 会牵动 M0 归档契约、收益为零（schema 与接口都不变）。
- **artifacts 后端：兑现 URI 契约 vs 另立 URI**（D5）——选**沿用 `artifact://` URI 契约**。多模态/观测/认知上下文打包器都按该 URI 回读，另立 URI 会破坏回读契约；对象存储只是同一 URI 之下的另一 blob 后端。
- **节点准入门：复用 `SelfCheck`/`CoherenceReport` vs 信任节点自报**（D7）——选**复用 `CoherenceReport` 机器判定**。R7（形状一致性破坏）是蓝图列名风险，若信任节点自报即可被"Linux headless 集群"绕过；复用 `stealth-selfcheck` 的 `usable` 判定（无 webdriver/headless 痕迹 + 传输形状合规）作为接入门，`usable=false` 一律拒绝，机器强制而非约定。
- **多节点调度：叠加于 `session-pool` vs MODIFIED `session-pool`**（D9）——选**叠加、不改**。session-pool 的会话调度契约是**每宿主**语义（暖复用/护栏/代理），服务化需要的是**跨节点**的节点选择——这是 session-pool 之上的一层：控制面先选形状一致健康节点，再委派该节点本地 session-pool。不改 session-pool 契约避免把"节点感知"焊进单宿主调度语义。
- **config `service` 段：MODIFIED config 注册 vs 复用既有段**（D6）——选 **MODIFIED config 注册 `service` 顶层段**。`config` 的"未知顶层字段报错"要求新增顶层段必须注册（否则启动失败），对称于 `orchestration-governance` 注册治理段；`service` 承载 mTLS 证书占位/节点集群/存储后端，无合适既有宿主段（`runtime` 是会话池/传输、`vault` 是机密库、`adapters` 是 inbound）。config 只注册顶层 key + 结构透传，段内 schema 归 `service-mode`。
- **本地优先默认 vs 服务化默认**（D10）——选**本地优先默认**。蓝图 00 §N5 明言 v1 本地个人工具优先、03 §7 本地=隐身最优；`service` 段缺省即本地 UDS/SQLite/文件，服务化 opt-in，可整体回退——这也守 I-6（无额外依赖即能跑）。

### Quality Attributes

- **安全（I-5）**：mTLS 双向鉴权（互验证书链），证书/私钥只经 `%vault:...%`、明文只驻进程内存、不落配置/日志/留痕（否定用例守护）；远程 inbound 必须叠加 mTLS（不在无 mTLS 时对非 loopback 暴露）；artifact 落盘前遮罩跨后端一致（I-5）。
- **隐身/正确性（I-3/R7）**：形状一致准入门机器拒绝非形状一致节点，杜绝 Linux headless 集群导致的隐身回退（蓝图 03 §7 形状一致性优先）。
- **可靠性**：节点心跳/故障转移（失联节点移出、未完成 Run 重调度或安全收尾）；单节点崩溃不致控制面整体不可用；存储后端切换不改上层错误语义。
- **可测试性**：承载演进以契约测试跨承载复用验证；准入门/存储可移植/mTLS 鉴权/故障转移均可 fake/内存后端离线测试；不变量转守护测试（见 tasks Architecture Verification）。
- **可维护性/可演进性（最小演进）**：承载/存储后端都在既有接口之下切换、领域 schema 与 URI 契约不变，M6 只换承载与存储、不改能力边界；可整体回退本地模式（撤 `service` 段）。
- **可部署性**：Postgres/对象存储 driver 仅在服务化装配路径使用，不进本地默认构建/运行路径（本地优先零额外依赖，守 I-6）。

### Complexity and Exceptions

- **transport + storage + scheduling 合为一个 change 属当前真实复杂度、且是蓝图 05 §8 的一次内聚演进**：三切面共享"接口/schema 不变、本地优先默认、可整体回退"同一原则与同一 `service` 开关，互为前提（承载切换需节点在场、节点调度需存储可查），拆分制造密集跨 change gate。控制方式：本 change **只做承载与存储的演进本体**——不改任何能力语义（业务能力归各自 change）、不改领域 schema 与 `artifact://` URI（兑现既有预留）、不改 proto message 与 14 方法（只放宽承载绑定一句）；对外接口面限定为节点注册/准入查询、承载装配开关、存储后端选择。
- **为何是最小演进而非重写**：`BrowserNode` 契约、领域 schema、`artifact://` URI 在本地与服务化间逐字不变——本 change 只在既有接口之下加"另一种承载/后端实现"，并加一层节点选择；不重写任何能力、不新增领域实体、不新增 proto。
- **可整体回滚到本地模式**：`service` 段缺省即本地 UDS/SQLite/文件；撤除 `service` 段（及远程/后端选择）即回本地形态，无 proto/领域 schema/URI 契约变更（详见 Migration Plan）。
- **M6 可选性对复杂度的约束**：因 M6 是蓝图标记的"可选/最后阶段"，本 change 明确避免过度设计——不做云原生编排（k8s operator 等）、不做多租户、不锁厂商，只定义后端抽象 + 参考实现（Postgres/S3 兼容），把具体选型留 Open Question。
- 新增第三方依赖限于：Go 标准库 `crypto/tls`（mTLS，本就是 gRPC 标准承载）、一个 Postgres driver、一个 S3 兼容 SDK——后两者仅在服务化装配路径引入，不进本地默认路径；均在 Open Questions 收敛选型。

## Decisions

- **D1：transport（UDS→mTLS+TCP）+ storage（SQLite→Postgres、文件→对象存储）+ scheduling（多节点/准入门/故障转移）合为一个 `service-mode` change，内部按切面切并发切片。** 替代：拆三个 change——否决，蓝图 05 §8 是一次内聚演进，三切面共享同一原则与开关、互为前提，拆分制造密集跨 change gate 与循环依赖；M6 可选，拆分规格漂移风险高于收益。
- **D2：承载演进以 MODIFIED `browsernode-contract` 的"BrowserNode gRPC 服务契约" requirement 落地（header 不变，只把"MUST 通过 gRPC over UDS 暴露"放宽为"MUST 通过 gRPC 暴露；本地默认 UDS、服务化 MAY mTLS+TCP"，14 方法与领域类型逐字不变）。** 替代：在 `service-mode` 新增 requirement 而不改 browsernode-contract——否决，既有"MUST UDS"是规定性约束，服务化用同一服务经 mTLS+TCP 承载与之直接矛盾，不改则归档后 spec 自斥（同构 mcp-agent-interface D6 的规定性文本冲突判据）。
- **D3：不 MODIFIED `driver-cdp`。** 论证：其"受控子进程经 gRPC over UDS 挂载"描述驱动在其所在节点**本地**的挂载，服务化下驱动+Chrome+节点运行时始终同宿主共置、该 UDS 挂载不变（守 R7）；mTLS+TCP 跳插在控制面↔节点（browsernode-contract 承载层）。替代：MODIFIED driver-cdp——否决，无 requirement 行为变化，node-local UDS 挂载不受服务化影响。
- **D4：控制面存储 SQLite→Postgres 兑现 `skill-registry` "存储 schema 可移植" requirement，经既有 Go 存储接口新增 Postgres 后端、schema 逐字不变；不 MODIFIED `skill-registry`。** 论证：该 requirement 已明文把 Postgres 留给服务化且 schema 不变、访问经 Go 接口——实现是兑现预留（同构 self-heal 兑现 trust_score 预留）。替代：MODIFIED skill-registry——否决，牵动 M0 归档契约、schema 与接口皆不变、收益为零。
- **D5：artifacts 本地文件→对象存储沿用 `artifact://run_<id>/step<N>.png` URI 契约，经既有 `ArtifactStore` 接口新增对象存储后端；落盘前遮罩（I-5）跨后端一致；不另立 URI、不 MODIFIED multimodal-sensing/observability。** 替代：另立对象存储 URI 方案——否决，破坏多模态/观测/认知打包器的回读契约。
- **D6：MODIFIED `config` 的"配置结构与默认值"注册可省略、默认空（=本地模式）的 `service` 顶层段（宽松映射透传，段内 schema 归 `service-mode`）。** 论证：`config` "未知顶层字段报错"要求新增顶层段必须注册，对称于 orchestration-governance 注册治理段、agent-adapter-contract 细化 cognition 段；`service` 无合适既有宿主段。**与 orchestration-governance 的协调**：二者同时 MODIFIED 同一 requirement（各自注册不同顶层段，additive 非冲突）——archive 顺序后到者 MUST rebase 到已归档版本（把先到者的段并入整块复制的 requirement 再加 `service`），本 change 的 MODIFIED 以当前归档基线（daemon/cognition/adapters/vault）为准整块复制并追加 `service`。替代：复用 `runtime`/`vault`/`adapters` 段——否决，语义错配（runtime 是会话池/传输、vault 是机密库、adapters 是 inbound）。
- **D7：节点形状一致准入门复用 `stealth-selfcheck` 的 `SelfCheck`/`CoherenceReport`，`usable=false`（含 webdriver/headless 痕迹、传输形状不合规）机器拒绝节点接入调度（守 I-3/R7）。** 替代：信任节点自报形状——否决，可被 Linux headless 集群绕过，直接违反 R7 缓解"强制每节点真实宿主+真实 Chrome+headful"。
- **D8：mTLS 证书/私钥只经 `%vault:...%` 占位引用，运行时经 Vault 解引用仅注入进程内存，明文不落配置/日志/留痕（守 I-5）。** 替代：证书明文入配置/文件路径——否决，直接违反 I-5（机密只进 Vault）。
- **D9：多节点调度叠加于 `session-pool` 之上（控制面选形状一致健康节点→委派节点本地 session-pool），不 MODIFIED `session-pool`。** 替代：MODIFIED session-pool 加节点感知——否决，session-pool 是每宿主调度语义，节点选择是其上一层，改其契约会把"节点感知"焊进单宿主调度。
- **D10：本地优先默认——`service` 段缺省即本地 UDS/SQLite/文件，服务化 opt-in，可整体回退。** 替代：服务化默认——否决，违反蓝图 00 §N5 本地优先与 I-6（无额外依赖即能跑）。
- **D11：不 MODIFIED `daemon-runtime`——inbound 远程监听复用既有 `daemon.allow_remote`，`internal/service` 以组件形态接入、缺省本地模式空转（对齐 transport 组件"无驱动空池"形态）。** 替代：MODIFIED daemon-runtime 加远程端点——否决，allow_remote 已存在，健康端点默认仍 loopback、无 requirement 行为变化。

## Risks / Trade-offs

- [R7 形状一致性破坏：服务化用 Linux headless 集群导致隐身回退] -> 形状一致准入门机器强制（复用 `CoherenceReport`，`usable=false` 拒绝接入），门禁不因容量紧张放宽；不变量守护测试以 headless 节点否定用例断言被拒（tasks Architecture Verification）。
- [R2 nodriver AGPL-3.0：服务化联网分发触发开源义务] -> 标注为**已知边界/Open Question**、不下法律结论；本地个人使用无碍（蓝图 03 §9 / 08 R2），服务化前评估替换 mochi(MIT)/自研 Go CDP 或履行 AGPL；T2 驱动经 `BrowserNode` 契约可替换（守 I-1），替换不改上层。
- [mTLS 主密钥/CA 是单点——证书泄漏即集群可被冒充] -> 证书/私钥只经 Vault（`%vault:...%`）、明文只驻内存、双向互验；CA 管理/证书轮换留 Open Question（本地优先场景可延后）；否定用例守护"配置/日志/留痕不得含明文证书"。
- [存储后端切换正确性：SQLite 与 Postgres 行为差异导致 schema 漂移或数据不一致] -> 同一套版本化迁移在双后端产生逐字一致表结构 + 同 schema 双后端读写一致契约测试；后端切换经既有 Go 接口、上层零改动、不出现引擎专有 API（静态/契约守护）。
- [网络分区/节点失联导致未完成 Run 丢失或重复副作用] -> 心跳超时移出可调度集合 + 故障转移（重调度到形状一致节点或按幂等边界安全收尾，复用 orchestration 崩溃恢复的业务键幂等 + 检查点）；不可幂等步保守收尾为 Failed 升级人工，不盲目重放。
- [M6 可选却过度设计（云原生编排/多租户/厂商锁定）膨胀复杂度] -> 严守最小演进：只定义后端抽象 + Postgres/S3 兼容参考实现、不做 k8s operator/多租户/厂商锁定；具体选型留 Open Question；可整体回退本地。
- [服务化承载/存储演进意外把认知/LLM 依赖引入回放路径，破坏 I-4/I-6] -> `internal/service` 静态无 Agent 适配器/LLM SDK import（静态守护）；执行节点回放 token_cost=0 与无 Agent 跨节点批量守护测试。
- [与 orchestration-governance 同改 `config` 同一 requirement 造成 archive 冲突] -> 二者 additive 非冲突（各注册不同顶层段）；本 change 以当前归档基线整块复制 + 追加 `service`，archive 顺序后到者 rebase 合并两段（见 D6）。

## Migration Plan

全新可选能力，无存量迁移。随 `praxisd` 二进制包含 `internal/service/` 与既有包之下的 Postgres/对象存储后端实现；行为由 `service` 配置段驱动——缺省即本地模式（UDS/SQLite/本地文件），与本 change 引入前逐字一致（守 I-6/本地优先）。服务化装配：提供 `service` 段（mTLS 证书 `%vault:...%` 占位、节点集群/发现、存储后端选择、远程 inbound 开关）后，`cmd/praxisd/main.go` 按段装配 mTLS+TCP 承载、Postgres/对象存储后端与节点调度；本地默认路径不引入 Postgres/S3 依赖。

数据面演进（如需）：SQLite↔Postgres 因 schema 逐字一致，可经同一套版本化迁移在目标后端重建并导入；artifacts 因 `artifact://` URI 不变，可跨后端搬迁而不改引用。这些是部署期数据搬迁，非本 change 的代码职责（本 change 只提供后端抽象与两后端实现）。

回滚：撤除 `service` 段（及远程/后端选择）后重启——控制面回到本地 UDS 承载 + SQLite 存储 + 本地文件 artifacts；无 proto、无领域 schema、无 `artifact://` URI 契约变更；`browsernode-contract` 的承载绑定放宽是向后兼容（本地 UDS 语义完整保留）。已写入 Postgres/对象存储的数据按 schema/URI 契约保留可查（可反向搬迁回本地后端）。

## Open Questions

- **nodriver AGPL-3.0 在服务化联网分发下的开源义务**（R2）：本 change 标注为已知边界、不下法律结论；服务化前评估替换 mochi(MIT)/自研 Go CDP 或履行 AGPL，具体结论由部署前合规评估拍板。
- **具体 Postgres driver 与对象存储 SDK 选型**：本 change 只定义后端抽象 + Postgres/S3 兼容参考实现、不锁厂商；实现期确认成熟 driver（如 `pgx`）与 S3 兼容 SDK 并落 design 依赖清单，仅在服务化装配路径引入。**实施决议**：Postgres driver 取 `github.com/jackc/pgx/v5`（stdlib 适配，MIT、纯 Go、无 CGO）；S3 SDK 取 `github.com/minio/minio-go/v7`（Apache-2.0，S3 兼容协议实现、不锁厂商）。二者仅被 `internal/registry/pg.go`、`internal/locator/pg.go`、`internal/sensing/artifact_object.go` 消费，本地默认装配路径零引用（依赖白名单守护测试同步收录论证）。
- **mTLS CA 管理与证书轮换策略**（进程外 CA vs 集群内签发、轮换周期）：本地优先场景可延后；实现期按保守默认（Vault 托管证书 + 手动轮换）落地，云化 KMS/自动轮换留后续。
- **节点故障转移的 in-flight Run 处置粒度**（心跳超时阈值、重调度 vs 安全收尾的判定）：实现期与 orchestration-governance 的崩溃恢复幂等边界（业务键 + 步检查点）对齐后标定。
- **形状一致准入门的探针集是否需服务化额外扩展**（除 `stealth-selfcheck` 现有探针外，是否加宿主级 headful/真实 Chrome 校验）：实现期以构造 headless 节点否定用例校准，倾向复用 `CoherenceReport` 现有探针 + 必要时补一个宿主级 headful 断言。
