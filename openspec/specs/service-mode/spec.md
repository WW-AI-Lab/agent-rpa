# service-mode Specification

## Purpose
服务化演进能力（M6，蓝图 05 §8 / 01 §6）：把本地单机底座演进为"控制面 + 多形状一致执行节点"的可选部署形态——BrowserNode 承载 UDS → mTLS+TCP（契约不变，I-1）、mTLS 双向鉴权（证书只经 Vault，I-5）、多执行节点注册/心跳/故障转移与形状一致准入门（I-3/R7）、控制面存储 SQLite → Postgres 与 artifacts → 对象存储（schema/URI 契约不变）、本地优先默认与整体回滚（I-6），全程保持 0 Token 回放不变量（I-4）。
## Requirements
### Requirement: BrowserNode 承载演进为 mTLS over TCP（守 I-1，契约不变）

服务化模式下，控制面与执行节点之间的 `BrowserNode` 挂载 SHALL 支持从 gRPC over UDS 演进为 gRPC over **mTLS+TCP**，且此演进 MUST 只更换承载与鉴权，不改变 `browsernode-contract` 定义的领域契约：`BrowserNode` 服务 MUST 仍恰好暴露 14 个方法（`Capabilities`/`LaunchSession`/`Navigate`/`Snapshot`/`Resolve`/`HumanClick`/`HumanType`/`HumanScroll`/`Extract`/`Fetch`/`Assert`/`SaveState`/`CloseSession`/`SelfCheck`），全部 request/response 领域类型（`IdentitySpec`/`SessionHandle`/`Tier`/`LocatorBundle`/`CoherenceReport` 等）逐字不变（守 I-1）。`browsernode-contract` 的同一套契约测试骨架 MUST 在 mTLS+TCP 承载下无修改即通过（证明承载可替换）。本地默认承载 MUST 仍为 gRPC over UDS——`service` 配置段缺省时行为与服务化前完全一致。

#### Scenario: 服务化承载切换契约不变

- **WHEN** 控制面在服务化模式下经 mTLS over TCP 连接一台执行节点的 `BrowserNode`
- **THEN** 该服务暴露的方法集与领域类型与本地 UDS 承载完全一致（恰好 14 个方法，无新增/删除 RPC，领域 message 逐字不变）

#### Scenario: 契约测试跨承载复用

- **WHEN** 以 `browsernode-contract` 的契约测试套件针对经 mTLS+TCP 承载暴露的 `BrowserNode` 运行
- **THEN** 全部契约断言无需修改即通过，与针对本地 UDS 承载运行的结果一致（守 I-1 承载可替换）

#### Scenario: 缺省仍本地 UDS 承载

- **WHEN** `service` 配置段缺省（未启用服务化）
- **THEN** 控制面经 gRPC over UDS 挂载本地驱动，承载行为与本 change 引入前逐字一致

### Requirement: mTLS 双向鉴权与证书只经 Vault（守 I-5）

服务化承载 MUST 使用 mTLS 双向鉴权：控制面与每台执行节点 MUST 各自持有证书并互验对端证书，任一端证书缺失、过期或不被对端 CA 信任时 MUST 拒绝建立连接。全部证书与私钥 MUST 只以 `%vault:...%` 占位形态出现在配置中，控制面/节点 MUST 在运行时向 Vault 解引用后仅注入进程内存；明文证书/私钥 MUST NOT 出现在 `praxis.config`、日志、`/statusz`、技能包或任何留痕中（守 I-5）。

#### Scenario: 双向证书校验通过

- **WHEN** 控制面与一台执行节点各持有效证书并互相校验对端证书链
- **THEN** mTLS 握手成功、连接建立，双方身份均被对端验证

#### Scenario: 无有效证书拒绝接入

- **WHEN** 一台执行节点未持有被控制面 CA 信任的证书尝试接入
- **THEN** mTLS 握手失败、连接被拒绝，该节点不进入调度

#### Scenario: 证书只经占位引用不落明文

- **WHEN** `service` 配置段以 `%vault:cluster.node_cert%` 等占位引用证书并启动
- **THEN** 配置对象、日志与 `/statusz` 中仅出现 `%vault:...%` 占位，明文证书/私钥不出现在任何持久化或留痕输出中

### Requirement: inbound 接口远程承载演进

服务化模式下，inbound MCP/gRPC/REST SHALL 支持从 loopback 演进为可远程访问：远程暴露 MUST 复用 `config` 既有的 `daemon.allow_remote` 显式开关，并 MUST 叠加 mTLS 鉴权（不得在无 mTLS 时对非 loopback 暴露 inbound）。inbound 工具语义 MUST 单源不变——传输承载切换 MUST NOT 改变任何工具的入参/出参/语义（复用 `mcp-agent-interface` 的语义层）。默认（未显式开启远程）MUST 仍仅监听 loopback。

#### Scenario: 远程 inbound 需 allow_remote 叠加 mTLS

- **WHEN** 配置显式 `daemon.allow_remote: true` 且提供 mTLS 证书占位引用，启用远程 inbound
- **THEN** inbound 接口对远程可达且要求 mTLS 双向鉴权，工具语义与 loopback 下逐字一致

#### Scenario: 无 mTLS 不得远程暴露 inbound

- **WHEN** 配置尝试对非 loopback 暴露 inbound 但未提供 mTLS 证书
- **THEN** 启动校验失败并指明远程 inbound 必须叠加 mTLS，进程不以不安全形态运行

#### Scenario: 默认仍仅监听 loopback

- **WHEN** `service` 段与 `daemon.allow_remote` 均缺省
- **THEN** inbound 接口仅监听 loopback，承载行为与本 change 引入前一致

### Requirement: 多执行节点注册、健康心跳与故障转移

控制面 SHALL 调度多台执行节点：每台节点 MUST 经注册加入集群、MUST 周期性上报健康心跳；控制面 MUST 依心跳判定节点存活，节点失联（心跳超时）时 MUST 将其移出可调度集合并对其上承载的未完成 Run 触发故障转移（重调度到其它形状一致节点或按幂等边界安全收尾）。节点注册与健康状态 MUST 可查询（供观测/审计）。

#### Scenario: 节点注册与心跳

- **WHEN** 一台执行节点注册加入集群并周期上报心跳
- **THEN** 控制面将其纳入可调度集合，其存活状态可被查询

#### Scenario: 节点失联触发故障转移

- **WHEN** 一台已注册执行节点心跳超时失联
- **THEN** 控制面将其移出可调度集合，其上未完成 Run 被重调度到其它形状一致节点或按幂等边界安全收尾，不静默丢失

#### Scenario: 单节点故障不影响其它节点

- **WHEN** 集群中一台节点崩溃
- **THEN** 其它形状一致节点继续接受调度、正常执行，控制面不整体不可用

### Requirement: 形状一致性节点准入门（守 I-3/R7）

每台执行节点 MUST 各自形状一致——真实宿主 + 真实 Chrome + headful（蓝图 05 §8 / 03 §7）。节点接入调度前 MUST 通过形状一致性准入门：准入门 MUST 复用 `stealth-selfcheck` 的 `SelfCheck`/`CoherenceReport`（无 `navigator.webdriver`、无 `HeadlessChrome` 痕迹、指纹面跨面自洽、传输形状合规），`CoherenceReport.usable=false` 的节点 MUST 被拒绝接入、MUST NOT 参与任何会话调度。控制面 MUST NOT 因追求吞吐而放宽该门禁接纳非形状一致节点（如"一台 Linux 起一堆 headless"，R7）。

#### Scenario: 形状一致节点通过准入

- **WHEN** 一台真实宿主 + 真实 headful Chrome 节点接入，其 `SelfCheck` 返回 `usable=true`
- **THEN** 该节点通过准入门、被纳入可调度集合

#### Scenario: headless 节点被拒准入（R7）

- **WHEN** 一台以 `--headless` 运行 Chrome（或存在 `navigator.webdriver`/`HeadlessChrome` 痕迹）的节点尝试接入
- **THEN** 其 `CoherenceReport.usable=false`，准入门拒绝该节点接入，它不参与任何会话调度

#### Scenario: 准入门不被放宽

- **WHEN** 集群容量紧张但唯一可用的新节点为非形状一致（headless 集群）
- **THEN** 控制面仍拒绝其接入、不放宽门禁，宁可容量受限也不接纳形状矛盾节点

### Requirement: 控制面存储演进为 Postgres（schema 不变）

控制面存储 SHALL 支持从本地 SQLite 演进为 Postgres，且此演进 MUST 只更换存储引擎、不改数据 schema：全部存储 schema（SKILL/SKILL_VERSION/LOCATOR/SITE_MEMORY/RUN 等）MUST 在两种后端上逐字一致（兑现 `skill-registry` "存储 schema 可移植" requirement，蓝图 05 §8）。后端切换 MUST 经既有 Go 存储接口完成，上层能力（registry/locator/orchestration 等）MUST NOT 感知具体后端、MUST NOT 出现引擎专有 API。数据库结构 MUST 以带版本号的迁移脚本在两种后端上等价管理。本地默认后端 MUST 仍为 SQLite。

#### Scenario: 同 schema 双后端

- **WHEN** 在 SQLite 与 Postgres 两种后端上分别执行同一套版本化迁移
- **THEN** 两者产生逐字一致的表结构，同一份技能包/记录写入后从任一后端回查内容一致

#### Scenario: 后端切换经接口不侵入上层

- **WHEN** 控制面从 SQLite 切换到 Postgres 后端
- **THEN** registry/locator 等上层调用方代码零改动、不出现任何引擎专有 API，其能力行为不变

#### Scenario: 缺省仍本地 SQLite

- **WHEN** `service` 段未选择 Postgres 后端
- **THEN** 控制面以本地 SQLite 存储运行，行为与本 change 引入前一致

### Requirement: artifacts 演进为对象存储（URI 契约不变）

artifacts SHALL 支持从本地文件存储演进为对象存储（S3 兼容参考实现），且此演进 MUST 保持 `artifact://run_<id>/step<N>.png` URI 契约逐字不变（兑现 `multimodal-sensing`/`observability` 冻结的 URI 契约）。后端切换 MUST 经既有 artifact 存储接口完成，写入与回读 MUST 只经该 URI，上层（sensing/observability/认知上下文打包器）MUST NOT 感知具体 blob 后端。落盘前遮罩（I-5：含凭据像素区域先遮罩再存）MUST 在两种后端上一致生效。本地默认后端 MUST 仍为本地文件。

#### Scenario: 对象存储后端保持 URI 契约

- **WHEN** artifact 存储后端切换为对象存储，写入一张截图 artifact
- **THEN** 返回的 URI 仍为 `artifact://run_<id>/step<N>.png` 形态，按该 URI 可跨后端回读到同一图像

#### Scenario: 遮罩在对象存储后端一致生效

- **WHEN** 一张含凭据输入框的截图在对象存储后端落盘且携带遮罩区域
- **THEN** 落盘前完成遮罩，对象存储中不出现含明文凭据像素的对象（守 I-5）

#### Scenario: 缺省仍本地文件

- **WHEN** `service` 段未选择对象存储后端
- **THEN** artifacts 以本地文件存储，URI 与回读行为与本 change 引入前一致

### Requirement: 本地优先默认与整体回滚

服务化 MUST 为可选、opt-in 的演进：`service` 配置段缺省 MUST 等价于本地模式——控制面经 UDS 挂载本地驱动、以 SQLite 存储、以本地文件存 artifacts，全部与本 change 引入前逐字一致（蓝图 00 §N5 本地优先）。系统 MUST 支持整体回退到本地模式：撤除 `service` 段（及远程/后端选择）后 MUST 回到本地 UDS/SQLite/本地文件形态，无 proto、无领域 schema、无 `artifact://` URI 契约变更。

#### Scenario: 缺省即本地模式

- **WHEN** 加载不含 `service` 段的配置启动 `praxisd`
- **THEN** 以本地 UDS 承载 + SQLite 存储 + 本地文件 artifacts 运行，行为与本 change 引入前完全一致

#### Scenario: 整体回退本地模式

- **WHEN** 从服务化配置撤除 `service` 段与远程/后端选择后重启
- **THEN** 系统回到本地 UDS/SQLite/本地文件形态，无 proto/领域 schema/URI 契约变更，既有能力照常运行

### Requirement: 服务化保持 0 Token 回放不变量（守 I-4/I-6）

服务化 MUST NOT 改变 0 Token 回放/批量不变量：执行节点的回放/批量执行路径 MUST 零 LLM 调用，回放 Run 的 `token_cost` MUST 恒为 0（Token 只发生在外部 Agent 侧且经计量，守 I-4）；无任何 Agent 驱动在场时，控制面 MUST 仍能跨多执行节点完成确定性 0 Token 回放/批量（守 I-6）。服务化承载/存储演进 MUST NOT 在回放路径引入任何认知/LLM 依赖。

#### Scenario: 执行节点回放 token_cost 为 0

- **WHEN** 控制面在服务化模式下向一台执行节点派发一次回放 Run
- **THEN** 该节点执行路径零 LLM 调用，回放 Run 的 `token_cost == 0`

#### Scenario: 无 Agent 跨节点批量仍 0 Token

- **WHEN** `cognition.adapters` 为空且无任何 LLM 密钥，控制面把一批工作项分发到多台执行节点消费
- **THEN** 批量正常路径全程零 LLM 调用、各 Run `token_cost == 0`，无因缺少 Agent 而失败

### Requirement: M6 服务化里程碑验收（多形状一致执行节点）

本能力 SHALL 满足 M6 里程碑验收（蓝图 05 §8 / 08 路线图 M6）：控制面（Postgres + 对象存储）经 mTLS gRPC 调度多台形状一致执行节点，完成探索/回放/批量，全程守 I-1（契约不变）、I-3/R7（节点形状一致）、I-4/I-5/I-6。

#### Scenario: 多节点服务化端到端

- **WHEN** 以 Postgres + 对象存储的控制面经 mTLS gRPC 连接多台形状一致执行节点，执行一次回放与一次批量
- **THEN** 回放/批量在多节点上成功完成、`token_cost == 0`；所有节点均通过形状一致准入门；证书只经 Vault；可整体回退本地模式
