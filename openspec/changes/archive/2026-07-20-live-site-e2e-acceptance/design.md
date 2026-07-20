## Context

用户目标：以真实场景验证"整体产品能力"，由外部 Agent 经 MCP 驱动 daemon 在豆瓣/1688 等免登录纯前端页面取数，跑通 探索→结晶→0 Token 回放。现状证据：

- MCP/REST 工具面完整（13 工具经 `/api/tools` 与 `/mcp` 可达），SC6 契约级 e2e 已给出调用序列范例（`test/integration/mcp_sc6_test.go`：旅程 A 探索结晶 / B 三组输入 0 Token 回放 / C 漂移自愈 / 批量姿势），但全用 fake BrowserNode。
- 直接驱动 driver-cdp 已实测在 `movie.douban.com/top250` 抓到 25 条标题（真实 Chrome、无 `Runtime.enable`、无孤儿），说明真实站点抽取在驱动侧可行——缺的是"经 daemon 工具面"这条路（由 `browser-transport-runtime-wiring` 补齐）。
- Web API 取证只读端点已归档可用（`/api/v1/runs/:id` 含 `run_token_cost`/`heal_events`、`/trace`、`/network`、`/artifacts/:name`）。

约束：责任使用 + 纯前端——**只用免登录、公开可访问的页面，不触碰任何需登录或规避风控的数据面**；真实站点结果受网络与站点结构影响，验收断言须把"环境/结构漂移"与"产品能力缺陷"分开。

## Goals / Non-Goals

**Goals:**
- 提供可复现、机器可断言的真实站点验收：外部 Agent 经 MCP/REST 工具面驱动 daemon，在免登录页面上完成低层原语姿势与回放姿势两条主链。
- 断言整体产品能力：抽取数据非空且结构正确、结晶入库且可发现、回放 `token_cost==0`（I-4）、机密无明文（I-5）、artifact/trace 可取证。
- 站点可插拔：豆瓣、Books to Scrape、1688 为首批 fixture，新增站点只加 fixture 不改骨架。
- 产出标准化验收报告，如实标注 driver 档位、是否真实 Chrome、目标站点、通过项与未覆盖 gate。

**Non-Goals:**
- 不做抗检测/反爬成败保证（属驱动侧质量与 `make driver-cdp-benchmark`）；本套件用稳定免登录页面，命中风控即按环境 skip 并记录。
- 不验证 `explore_task` 高层认知泵（依赖 Cursor client sampling，属独立 change）；主链走低层原语姿势（Agent 侧决策，无需 cognition 配置）。
- 不做需登录/需付费/需规避风控的任何数据面。
- 不实现真实驱动装配本身（属 `browser-transport-runtime-wiring`）。

## Architecture Assessment

### Existing Design Reuse

| 复用项 | 位置 | 复用方式 |
|---|---|---|
| MCP client | 官方 Go SDK（go.mod 已有） | streamable HTTP 连 `/mcp`，或直接 REST `/api/tools` |
| REST 工具面 | `internal/mcpserver/rest.go` | `POST /api/tools/{name}` 驱动工具，语义信封断言 |
| 调用序列范例 | `test/integration/mcp_sc6_test.go` | 低层姿势与回放姿势序列直接借用 |
| Web API 取证 | `internal/webapi/handler` | `/runs/:id`、`/trace`、`/network`、`/artifacts` 只读取证 |
| daemon 装配 | `cmd/praxisd` | 套件按真实 daemon 起停（非 bufconn），经 `PRAXIS_DATA_DIR` 隔离 |
| driver 验证先例 | `drivers/driver-cdp/tests/test_integration_e2e.py` | env 门控（`PRAXIS_CDP_INTEGRATION=1`）默认跳过的模式照搬 |

结论：套件是"编排既有工具面 + 断言 + fixture + 报告"，无需新协议/新存储。

### Boundaries and Ownership

- **`live-site-acceptance`（新 capability）** 拥有：门控 e2e 骨架、站点 fixture 抽象、断言口径、报告规范、运行入口。归属：`test/acceptance/livesite`（Go）、`Makefile` target、`docs/acceptance/`。
- **`replay-interpreter`（既有 capability 的最小兼容修复）** 拥有：把技能包 extract schema 确定性投影为与探索路径一致的 extraction DSL v1。真实验收发现旧回放线格式缺 `version/type` 且沿用 `attr` key，fake BrowserNode 未做 schema 校验而长期掩盖该缺陷。
- **`observability`（既有 capability 的缺口接线）** 拥有：回放开始前显式启用 BrowserNode network snapshot 通道，回放结束后读取同一会话的 `NetworkSignal` 并聚合为既有 `observability.NetworkEvent`；composition root 继续通过现有 `ReplayTelemetry`/`RecordNetwork` 脱敏落库。
- 套件本身是**纯消费方**：只经公开工具面（MCP/REST）与只读取证 API 调 daemon，不 import daemon 内部包做特权断言（保证"从外部 Agent 视角"的真实性）。运行时兼容修复独立落在 `internal/interpreter`，不让验收代码旁路产品路径。
- 会话/Run 生命周期、护栏、结晶、回放归各自能力；套件只发起调用并断言可观测结果。
- 失败分类职责：预探测阶段判定站点可达性/结构存在性→不满足则 skip（环境问题）；主链断言失败（抽取空/回放非 0 Token/机密泄漏）→ fail（能力问题）。

### Options and Rationale

**驱动面选 MCP 还是 REST。** 选定：**同一套 fixture 两条驱动面都覆盖，主断言走 REST `/api/tools`**（无会话协议开销、CI 稳定、与 MCP 同注册表同 dispatch），**并保留一条 MCP streamable HTTP 冒烟**证明协议面等价（对齐"外部 Agent 经 MCP"的真实姿势）。理由：REST 与 MCP 语义一致（`internal/mcpserver/rest.go` 与 `/mcp` 同管道），REST 更适合确定性断言，MCP 冒烟守住协议面真实性。替代：只走 MCP（否决，SDK 会话/取消协议给验收引入非必要波动）。

**回放对象是 draft 还是 published。** 选定：**优先带 `@version` 显式回放 draft**（`run_skill {skill_ref:"...@0.1.0"}`，`resolveSkillVersion` 只拒 deprecated），并以 `get_skill {skill_ref, version}` 证明 draft 已入库；**可选走 Web API transition 发布后回放并由 `search_skills` 发现**作为第二用例。理由：结晶产物是 draft，`search_skills` 与不带版本的 `run_skill` 都只解析 published；显式版本路径最短且验证 0 Token 回放本身；发布路径额外验证 Web API 治理面。替代：只走发布（否决，publish 需 evidence，增加与本 change 无关的耦合）。

**站点选择。** 首选 `movie.douban.com/top250`；2026-07-20 现场显示其普通 HTTP 预探测可达，但隔离真实 Chrome 被要求登录，因此按 D4 保留 `environment-skip`，并以明确声明供爬虫练习的公开站 `books.toscrape.com` 作为必过纯抽取 fallback。`1688.com` 搜索结果页仍是用户点名的可选电商场景，含键入→提交→抽取，用于验证 `intent_params` 参数化→`run_skill` 换参复用。理由：不能把豆瓣/1688 的登录或结构 gate 伪装成通过，也不能因此放弃真实站点主链；fallback 只替换外部页面，不放宽抽取、结晶、0 Token 回放与取证断言。三站均为 fixture，命中风控/改版即 skip 并记录。

### Quality Attributes

- **可复现性**：env 门控 + 隔离 `PRAXIS_DATA_DIR` + 预探测；默认 `go test ./...` 不触发。
- **可观测性/取证**：断言直接读 Web API 的 `token_cost`/`heal_events`/`trace`/`network`；Run 声明可下载 step artifact 时再强制回读，没有声明则在报告中明确未覆盖。报告落 `docs/acceptance/`。
- **责任使用**：仅免登录公开页面、低频、无风控规避；命中人机挑战即 skip。
- **诚实口径**：报告显式区分真实 Chrome 结果与 fake；未覆盖 gate 明列。

### Complexity and Exceptions

- 不新增依赖/存储/协议。站点 fixture 抽象是最小接口（域名 + 抽取 schema + 断言函数 + 可达性预探测），控制复杂度。
- 真实网络与站点结构是外部不确定性 → 用预探测 + skip 分类隔离，不让环境波动伪装成能力缺陷。

## Decisions

- **D1**：主断言走 REST `/api/tools`，另加一条 MCP `/mcp` 冒烟证明协议面等价。替代：只走 MCP（否决，协议波动）。
- **D2**：回放优先 `@version` 显式回放 draft，以显式版本 `get_skill` 验证入库；可选发布后回放并以 `search_skills` 验证发现。替代：只走发布（否决，引入 evidence 耦合）。
- **D3**：站点为可插拔 fixture，豆瓣（首选纯抽取）+ Books to Scrape（豆瓣环境 gate 时的必过纯抽取 fallback）+ 1688（可选交互/参数化）首批。替代：硬编码单站（否决，扩展性差与外部 gate 误报风险）。
- **D4**：站点不可达/结构漂移/命中风控 → skip（环境）；抽取空/非 0 Token/明文泄漏 → fail（能力）。替代：一律 fail（否决，环境波动误报）。
- **D5**：套件纯经公开工具面 + 只读取证 API，不 import daemon 内部包。替代：白盒读内部状态（否决，失真于"外部 Agent 视角"）。
- **D6**：回放 extract 复用探索路径已经冻结的 extraction DSL v1 语义做本地确定性投影；不让 driver-cdp 放宽接受无版本旧格式，也不在验收 fixture 中绕过 `run_skill`。替代：只改 fixture/把回放失败标环境 skip（否决，会掩盖产品能力缺陷）。
- **D7**：回放器在解释器遍历前请求一次 network-only snapshot 以启用 driver 的惰性会话监视，遍历后再请求一次并按 `request_id` 聚合；仅保留 URL/方法/状态/时间元数据给既有 Run Store 二次脱敏。采集失败或驱动不支持时返回诚实空集但不改变回放结局。替代：把 `/network` 空列表视为 pass（否决，缺乏真实网络证据）；修改 BrowserNode 协议（否决，既有 `NetworkSignal` 已足够）。

## Risks / Trade-offs

- [真实站点改版导致抽取 schema 失效] -> fixture 抽取 schema 与预探测解耦，预探测发现结构缺失即 skip 并提示更新 fixture，不 fail。
- [网络不可达/被限流] -> 预探测目标页可达性，不可达 skip；低频运行、单会话，避免加压站点。
- [依赖 `browser-transport-runtime-wiring` 未落地] -> 套件在无真实驱动时降级为"工具面可达 + 结构化失败"冒烟，主链断言标记为 blocked-by-dependency，不误判为通过。
- [把 fake 结果当真实验收] -> 报告强制标注 driver 档位/是否真实 Chrome；断言前校验 `run_skill`/`open_session` 确实经真实会话（如会话句柄/trace 存在真实网络记录）。
- [责任使用越界] -> fixture 校验目标 URL 属免登录公开页面白名单，禁止登录态/风控规避路径。
- [回放与探索抽取线格式再次漂移] -> interpreter 单测校验完整 DSL v1 形状与 `attr`→`attribute` 投影，真实站点主链作为运行时守门。
- [网络取证副作用改变回放] -> 前后 snapshot 都是只读、network-only；错误 fail-open，单测证明回放结局不受采集失败影响，Run Store 仍丢弃 path/body/header。

## Migration Plan

- 部署：纯新增测试资产，默认不运行。开启需 `browser-transport-runtime-wiring` 已启用真实驱动 + `PRAXIS_LIVESITE_ACCEPTANCE=1`（或 `make live-site-acceptance`）+ 本机 driver venv/真实 Chrome + 目标站点可达。
- 回滚：验收资产可独立删除；interpreter 兼容修复若回滚会恢复真实 driver-cdp 必现的 schema 拒绝，因此只可随对应回归原因一起回滚。
- 兼容：不改任何已实现能力；与既有 `test/integration` fake 套件并列共存。

## Open Questions

- 豆瓣与 1688 的登录/结构状态可能随现场变化；任一 gate 均按 D4 skip 并保留原因。纯抽取主链至少由 Books to Scrape fallback 实际完成，1688 的含交互/参数化姿势仍视实测决定是否覆盖或降级为可选 fixture。
- 验收报告是否纳入 CI（nightly gated job）：首版先本地手动运行 + 留档，CI 化随真实驱动稳定度评估。
