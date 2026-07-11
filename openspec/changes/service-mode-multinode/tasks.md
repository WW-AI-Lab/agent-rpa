# Tasks: service-mode-multinode

> M6 可选/最后阶段。严守最小演进：只换承载与存储、不改能力语义与领域 schema/URI 契约，可整体回退本地模式。

## 1. 服务化装配骨架与后端抽象接缝（共享 gate，主 agent 顺序先行）

- [ ] 1.1 建 `internal/service/` 包骨架：以 `daemon.Component` 形态接入（`Name/Start/Stop`），缺省本地模式空转（对齐 `internal/transport` 组件"无驱动空池"形态）；定义服务化装配的依赖注入接口面（承载装配、节点注册表、存储后端选择器均经接口注入，便于 fake 先行）与结构化错误类型；上下文输入：design D1/D11、`internal/transport/component.go`（组件形态）、`openspec/specs/daemon-runtime/spec.md`「组件注册装配点」；完成标准：`go build ./internal/service/...` 通过，包不 import 任何 Agent 适配器/LLM SDK 与具体驱动库（守 I-1/I-4/I-6 静态边界）。作为其余切片的共享契约，不并发。
- [ ] 1.2 钉定后端抽象接缝清单（不实现、只冻结接口引用）：控制面 BrowserNode 客户端承载抽象（UDS dialer / mTLS+TCP dialer 同一接口，`internal/transport/`）、存储后端抽象（`registry.Registry` / locator 存储接口 / `sensing.ArtifactStore` 三处既有 Go 接口即切换点，不新建并行接口）；上下文输入：design D2/D4/D5、`internal/registry/store.go`、`internal/locator/store.go`、`internal/sensing/artifact.go`；完成标准：三处后端切换点以既有接口标注、无新增并行接口，切面切片据此并发。依赖 1.1。

## 2. 传输演进切片（守 I-1，并发切片 A，依赖 1 的 gate）

- [ ] 2.1 实现控制面 BrowserNode 客户端 mTLS+TCP 承载：在 `internal/transport/` 既有 UDS dialer 之外新增 mTLS+TCP dialer（同一 `BrowserNode` 客户端接口），承载可经 `service` 段选择；14 方法与领域类型零改动；上下文输入：spec service-mode「BrowserNode 承载演进为 mTLS over TCP（守 I-1，契约不变）」、spec browsernode-contract（MODIFIED）、`api/proto/browsernode.proto`（14 方法/message 不变）、`internal/transport/core/port.go`；完成标准：mTLS+TCP 承载下 14 方法可调、本地 UDS 承载行为不变 两组单测通过（fake node）。可由 sub-agent 独立完成。
- [ ] 2.2 实现 mTLS 双向鉴权与证书经 Vault：控制面/节点各持证书、互验对端证书链，证书/私钥只经 `%vault:...%` 占位、运行时 Vault 解引用仅注入进程内存；无有效证书拒绝握手；上下文输入：spec service-mode「mTLS 双向鉴权与证书只经 Vault（守 I-5）」、design D8、`crypto/tls` gRPC transport credentials；完成标准：双向校验通过/无有效证书拒绝/证书只经占位不落明文 三组单测通过。可由 sub-agent 独立完成。
- [ ] 2.3 实现 inbound 远程承载演进：inbound MCP/gRPC/REST 远程暴露复用 `daemon.allow_remote` + 叠加 mTLS，无 mTLS 时拒绝对非 loopback 暴露（启动期快速失败），工具语义单源不变（不改 `mcp-agent-interface` 语义层）；默认仍仅 loopback；上下文输入：spec service-mode「inbound 接口远程承载演进」、`internal/config/validate.go`（allow_remote 校验）、`internal/daemon/server.go`（监听地址）、`openspec/changes/mcp-agent-interface/`（语义单源边界）；完成标准：远程需 allow_remote+mTLS / 无 mTLS 拒绝远程 / 默认 loopback 三组单测通过。依赖 2.2。
- [ ] 2.4 契约测试跨承载复用（I-1 机器守护）：把 `browsernode-contract` 既有契约测试骨架在 mTLS+TCP 承载下无修改运行，断言与 UDS 承载结果一致；上下文输入：spec service-mode「契约测试跨承载复用」scenario、`openspec/specs/browsernode-contract/spec.md`「契约测试保证驱动可替换」；完成标准：同一套契约测试对 mTLS+TCP 承载全绿、无跳过/放宽任何断言。依赖 2.1、2.2。

## 3. 多节点调度切片（守 I-3/R7，并发切片 B，依赖 1 的 gate）

- [ ] 3.1 实现节点注册表与健康心跳：节点注册加入集群、周期心跳、控制面依心跳判定存活、可查询节点集合与状态；上下文输入：spec service-mode「多执行节点注册、健康心跳与故障转移」、蓝图 05 §8；完成标准：注册纳入可调度集合/心跳存活可查/单节点崩溃不影响其它节点 三组单测通过。可由 sub-agent 独立完成。
- [ ] 3.2 实现形状一致性准入门（守 I-3/R7）：节点接入前经 `stealth-selfcheck` 的 `SelfCheck`/`CoherenceReport` 判定，`usable=false`（webdriver/headless 痕迹、传输形状不合规）拒绝接入、不放宽门禁；上下文输入：spec service-mode「形状一致性节点准入门（守 I-3/R7）」、design D7、`openspec/specs/stealth-selfcheck/spec.md`、`internal/transport/core/port.go`（`CoherenceReport`）；完成标准：形状一致节点通过/headless 节点被拒/容量紧张不放宽门禁 三组单测通过（fake CoherenceReport）。依赖 3.1。
- [ ] 3.3 实现节点选择层与故障转移：控制面先选形状一致健康节点、再委派该节点本地 `session-pool` 调度（不改 session-pool 契约）；节点失联移出可调度集合、未完成 Run 重调度到其它形状一致节点或按幂等边界安全收尾；上下文输入：spec service-mode「多执行节点注册、健康心跳与故障转移」故障转移 scenario、design D9、`openspec/specs/session-pool/spec.md`（会话调度契约不变）、orchestration-governance 崩溃恢复幂等边界；完成标准：选节点委派/失联故障转移/不可幂等步安全收尾 三组单测通过。依赖 3.1、3.2。

## 4. 存储演进切片（守 schema/URI 契约不变，并发切片 C，依赖 1 的 gate）

- [ ] 4.1 实现控制面 Postgres 存储后端：在 `registry.Registry` 与 locator 存储既有 Go 接口之下新增 Postgres 实现，schema 逐字复用 SQLite 版本，版本化迁移在双后端等价；上下文输入：spec service-mode「控制面存储演进为 Postgres（schema 不变）」、design D4、`openspec/specs/skill-registry/spec.md`「存储 schema 可移植」、`internal/registry/migrate.go`、`internal/locator/migrate.go`；完成标准：同 schema 双后端读写一致/后端切换上层零改动无引擎专有 API/缺省仍 SQLite 三组测试通过。可由 sub-agent 独立完成。
- [ ] 4.2 实现 artifacts 对象存储后端：在 `sensing.ArtifactStore` 既有接口之下新增对象存储（S3 兼容）实现，`artifact://run_<id>/step<N>.png` URI 契约逐字不变、落盘前遮罩（I-5）跨后端一致；上下文输入：spec service-mode「artifacts 演进为对象存储（URI 契约不变）」、design D5、`internal/sensing/artifact.go`（URI 契约与遮罩）；完成标准：对象存储保持 URI 契约可跨后端回读/遮罩一致生效/缺省仍本地文件 三组测试通过。可由 sub-agent 独立完成。
- [ ] 4.3 存储可移植契约测试：同一份技能包/记录经双后端写入回查一致、`artifact://` URI 跨后端回读一致、迁移在双后端幂等且产生逐字一致表结构；上下文输入：spec service-mode 存储/artifact 两 requirement、design D4/D5；完成标准：双后端读写一致 + URI 跨后端回读 + 迁移等价 契约测试全绿。依赖 4.1、4.2。

## 5. config 段与两形态装配（主 agent 顺序）

- [ ] 5.1 实现 `service` 段注册与解析（MODIFIED config）：`internal/config/config.go`+`validate.go` 注册 `service` 顶层段（宽松映射透传，段内 schema 归 service-mode：mTLS 证书 `%vault:...%` 占位、节点集群/发现、存储后端选择、远程 inbound 开关），缺省空即本地模式、不报错；证书字段只接受占位、解析期不解引用；上下文输入：spec config（MODIFIED）「配置结构与默认值」、design D6、`internal/config/config.go`（既有宽松映射段模式）；完成标准：空配置全默认/占位段保留/service 段被识别为合法 key/空 service 段即本地不报错 四组 scenario 单测通过。
- [ ] 5.2 实现本地/服务化两形态装配（本地优先默认与整体回滚）：`cmd/praxisd/main.go` 按 `service` 段装配——缺省走本地 UDS/SQLite/本地文件（与引入前逐字一致），提供 `service` 段走 mTLS+TCP 承载 + Postgres/对象存储后端 + 节点调度；Postgres/S3 依赖不进本地默认路径；上下文输入：spec service-mode「本地优先默认与整体回滚」、design D10/Migration Plan、`cmd/praxisd/main.go`（既有装配点）；完成标准：`go build ./...` 通过、缺省本地模式启动行为不变、提供 service 段装配服务化形态、撤段回退本地 三项验证通过。依赖 2/3/4 各切片主体与 5.1。

## 6. Parallelization Plan

- [ ] 6.1 主 agent 顺序完成第 1 节（服务化骨架 1.1 + 后端抽象接缝清单 1.2）作为**共享 gate**：组件形态、依赖注入接口面、三处后端切换点（承载 dialer / 存储接口 / artifact 后端）是三切面切片的共同契约；gate 未冻结前不并发。
- [ ] 6.2 gate 通过后并发派发三个独立切片：sub-agent A = 第 2 节（传输演进，内部 2.1→2.2→2.3→2.4）、sub-agent B = 第 3 节（多节点调度，内部 3.1→3.2→3.3）、sub-agent C = 第 4 节（存储演进，内部 4.1/4.2→4.3）；共享上下文文件：proposal.md、design.md、specs/{service-mode,browsernode-contract,config}/spec.md、`api/proto/browsernode.proto`、`internal/transport/core/port.go`、`internal/registry/store.go`+`migrate.go`、`internal/locator/store.go`、`internal/sensing/artifact.go`、`openspec/specs/{browsernode-contract,skill-registry,stealth-selfcheck,session-pool,daemon-runtime,config,driver-cdp}/spec.md`、同期 orchestration-governance/mcp-agent-interface 的 design（协调点）；允许编辑范围：A 限 `internal/transport/*`（承载）+ `internal/service/transport*`，B 限 `internal/service/node*`/`admit*`/`failover*`，C 限 `internal/registry/*pg*`/`internal/locator/*pg*`/`internal/sensing/artifact*`（既有接口之下新增后端，不改接口），均禁止改 1.1/1.2 冻结的接口面与 `browsernode.proto` 的 14 方法/message（需改先回主 agent 决策）；预期产出：实现 + 对应 scenario 单测（fake/内存后端）；主 agent 汇总方式：合并后统一 `go build ./... && go test ./internal/...` 解决冲突。
- [ ] 6.3 config 与两形态装配（第 5 节）由主 agent 顺序完成：5.1 config 段可在 gate 后与三切片并行（独立文件），5.2 两形态装配依赖三切片主体落地，必须最后由主 agent 汇总（涉及跨包装配与本地/服务化路径选择，不并发）。
- [ ] 6.4 测试矩阵与不变量守护用例枚举（承载矩阵 UDS×mTLS+TCP、准入门 headless 否定用例、双后端 schema 一致用例、mTLS 鉴权失败用例、故障转移用例分类、证书脱敏否定用例、整体回滚用例）可由 sub-agent 先行起草，主 agent 审核后纳入各切片与第 7 节。

## 7. Architecture Verification

- [ ] 7.1 不变量 I-1 契约不变 + 契约测试跨承载（核心）：断言 `api/proto/browsernode.proto` 的 `BrowserNode` 恰好 14 方法、领域 message 逐字不变（无新增/删除 RPC）；`browsernode-contract` 契约测试骨架在 UDS 与 mTLS+TCP 两种承载下无修改均通过、无跳过/放宽断言；对应 spec service-mode「BrowserNode 承载演进为 mTLS over TCP」「契约测试跨承载复用」、spec browsernode-contract（MODIFIED）。可由 sub-agent 并发实现。
- [ ] 7.2 不变量 I-3/R7 准入门守护测试：headless 节点（`--headless`/`navigator.webdriver`/`HeadlessChrome` 痕迹使 `CoherenceReport.usable=false`）被准入门拒绝接入、不参与任何会话调度；容量紧张仍不放宽门禁；形状一致节点通过；对应 spec service-mode「形状一致性节点准入门（守 I-3/R7）」、design D7。
- [ ] 7.3 不变量 I-5 证书只经 Vault 守护测试（否定用例）：`service` 段以 `%vault:...%` 占位承载证书——配置对象、日志、`/statusz`、留痕全部只见占位、无明文证书/私钥；无有效证书 mTLS 握手被拒；artifact 对象存储后端落盘前遮罩、对象中无明文凭据像素；对应 spec service-mode「mTLS 双向鉴权与证书只经 Vault（守 I-5）」「artifacts 演进为对象存储」、design D8。
- [ ] 7.4 mTLS 双向鉴权集成：控制面↔节点双向证书校验握手成功建立连接、任一端无有效/过期/不受信证书握手失败拒绝接入；远程 inbound 无 mTLS 时拒绝对非 loopback 暴露（启动期快速失败）；对应 spec service-mode「mTLS 双向鉴权与证书只经 Vault」「inbound 接口远程承载演进」。可由 sub-agent 并发实现。
- [ ] 7.5 存储可移植验证（同 schema 双后端）：SQLite 与 Postgres 经同一套版本化迁移产生逐字一致表结构、同一记录双后端回查一致、上层调用方无引擎专有 API（静态/契约守护）；`artifact://` URI 跨本地文件/对象存储后端回读一致；对应 spec service-mode「控制面存储演进为 Postgres」「artifacts 演进为对象存储」、design D4/D5、蓝图 05 §8。可由 sub-agent 并发实现。
- [ ] 7.6 故障转移验证：注入节点心跳超时——失联节点移出可调度集合、未完成 Run 重调度到其它形状一致节点或按幂等边界安全收尾（不重复写动作副作用、不静默丢失）、单节点崩溃不致控制面整体不可用；对应 spec service-mode「多执行节点注册、健康心跳与故障转移」、design D9。
- [ ] 7.7 不变量 I-4/I-6 守护测试：服务化模式下执行节点回放路径零 LLM 调用、回放 Run `token_cost==0`；`cognition.adapters` 为空且无 LLM 密钥时控制面跨多节点批量仍全程 0 Token、各 Run `token_cost==0` 且不因缺 Agent 失败；`internal/service` 静态无 Agent 适配器/LLM SDK import；对应 spec service-mode「服务化保持 0 Token 回放不变量（守 I-4/I-6）」、design Risks。可由 sub-agent 并发实现。
- [ ] 7.8 未 MODIFIED 依赖的不侵入验证：`driver-cdp` 的 node-local UDS 挂载不受服务化影响（其 spec 零改动，D3）；`skill-registry` 既有接口/表/requirement 零改动（Postgres 为接口之下新增后端，D4）；`session-pool` 会话调度契约零改动（节点选择叠加于其上，D9）；`daemon-runtime` 组件机制零改动（`internal/service` 为组件接入，D11）；对应 design D3/D4/D9/D11。可由 sub-agent 并发实现。
- [ ] 7.9 config 与两形态装配验证：`service` 段解析/默认空即本地/空段不报错、证书字段只接受占位、非法段值启动期快速失败；缺省本地模式启动行为与引入前逐字一致；提供 service 段装配服务化形态；与 orchestration-governance 同改 config 同一 requirement 的 additive 合并（archive rebase）可行；对应 spec config（MODIFIED）、design D6/D10。
- [ ] 7.10 整体回滚验证：从服务化配置撤除 `service` 段与远程/后端选择后重启，系统回本地 UDS/SQLite/本地文件形态，`go build ./...` 与既有测试全绿；无 proto/领域 schema/`artifact://` URI 契约变更；已写入 Postgres/对象存储数据按 schema/URI 契约保留可查；对应 spec service-mode「本地优先默认与整体回滚」、design Migration Plan。
