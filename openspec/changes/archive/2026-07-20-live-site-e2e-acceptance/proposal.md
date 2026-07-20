## Why

底座至今没有一个"外部 Agent 经 MCP 在真实免登录站点上验证整体产品能力"的可复现验收路径。归档里全部 e2e 都用 fake BrowserNode + bufconn（`test/integration/mcp_sc6_test.go` 的 SC6 三旅程、`test/e2e/replay_gate_test.go` 的回放门禁），证明的是契约与编排语义，不是真实站点端到端。路线图明确"任何真实站点、真实 Chrome 或抗检测结论必须另附运行证据"，但这类证据今天既无脚手架也无留档规范。

一次性手工验证不可复现、结论易漂移。用户要的是"以真实场景验证整体产品能力"——由外部 Agent（Cursor 里的 Agent）通过 MCP/REST 工具面驱动 daemon，在豆瓣 Top250、1688 搜索结果等**纯前端、免登录**页面上跑通 探索→结晶→0 Token 回放，并对 I-4（回放 `token_cost==0`）、I-5（无机密明文）、artifact 取证做机器可断言的校验，产出标准化验收报告。这依赖 `browser-transport-runtime-wiring` 先把真实驱动接进 daemon。

## What Changes

- 新增**真实站点验收套件**：一套 env 门控（默认跳过）的 e2e，经 MCP `/mcp` 或本地 REST `/api/tools` 工具面驱动 daemon，覆盖低层原语姿势（`open_session→observe→act→extract→close_session(save_as)`）与回放姿势（`run_skill`）两条主链，目标站点为免登录纯前端页面（首选 `movie.douban.com/top250`；若其现场要求登录，使用公开爬虫练习站 `books.toscrape.com` 完成必过纯抽取主链；`1688.com` 搜索结果为可选交互场景）。
- 新增**验收断言口径**：抽取数据非空且结构正确、结晶产物以显式版本经 `get_skill` 可读取（完成治理发布时再由 `search_skills` 发现）、回放 `cost.tokens==0` 且 Run 记录 `token_cost==0`（I-4）、机密路径无明文（I-5）、artifact/trace 经 Web API 可取证。
- 新增**站点抽象层**：目标站点为可插拔 fixture（域名 + 抽取 schema + 断言），豆瓣/Books to Scrape/1688 为首批实例，便于后续增站点不改套件骨架。
- 新增**标准化验收报告**：记录所用工具面、driver 档位、是否真实 Chrome、目标站点、通过项与未覆盖 gate，落 `docs/acceptance/`。
- 新增**运行入口**：Makefile target 与运行前置检查（driver venv、真实 Chrome、目标站点可达性预探测），并对站点不可达/结构漂移与真实断言失败做区分（环境问题 skip，能力问题 fail）。
- 修复真实验收暴露的**回放抽取线协议漂移**：`replay-interpreter` 将技能包字段 schema 投影为与探索路径一致的 extraction DSL v1（`version/type/fields/scope/attribute`），避免 fake BrowserNode 未校验 schema 时掩盖真实 driver-cdp 拒绝旧线格式的问题。
- 补齐真实验收暴露的**回放网络摘要接线**：回放前经 BrowserNode network snapshot 显式启用会话级元数据监视，回放后读取并聚合 `NetworkSignal`，交既有 observability Run Store 脱敏持久化；采集失败只降级取证，不改变回放业务结局。

破坏性：无。验收资产默认不随 `go test ./...` 运行；回放抽取仅修正 BrowserNode 请求 schema 的线格式，不改公开 API。

## Capabilities

### New Capabilities
- `live-site-acceptance`: 外部 Agent 经 MCP/REST 工具面在真实免登录站点上验证 探索→结晶→0 Token 回放 的可复现验收套件、断言口径、站点 fixture 抽象与验收报告规范；env 门控默认跳过，真实 Chrome 声明须附运行证据。

### Modified Capabilities
- `replay-interpreter`: 回放 extract 必须发送与探索路径一致、可被真实 driver-cdp 校验的 extraction DSL v1，并保持 `attr`→`attribute`、type alias 与 locator scope 的确定性投影。
- `observability`: 真实回放必须把 BrowserNode 的无 body/header 网络信号接入现有 Run Store 网络摘要，供 `/runs/:id/network` 回看；采集与持久化继续 fail-open，不得改变 Run 结局。

## Architecture Impact

- 依赖 `browser-transport-runtime-wiring`（真实驱动装配）先落地：无真实传输时套件只能验证到"工具面可达 + 结构化失败"，无法验证真实站点抽取/回放。
- 复用而非重写：MCP client 走官方 Go SDK streamable HTTP（`internal/mcpserver` 既有）、REST 工具面 `/api/tools`（`internal/mcpserver/rest.go`）、Web API 取证只读端点（`internal/webapi/handler`，`/runs`、`/runs/:id`、`/trace`、`/artifacts`）、SC6 测试的调用序列范例（`test/integration/mcp_sc6_test.go`）。
- 影响的现有测试模式：与 `test/integration`（fake/契约级）并列，新增 `test/e2e` 或 `test/acceptance` 下的真实站点门控套件；证据口径遵循 AGENTS.md「不把 fake/bufconn 包装成真实站点验收」。
- 不变量守护：验收断言本身即 I-4（`token_cost==0`）与 I-5（无明文）的运行时检查；套件 SHALL NOT 依赖任何登录态或需登录的数据面（责任使用 + 纯前端）。
- 回放解释器只做既有技能包 schema 到既有 BrowserNode extraction DSL v1 的纯投影，不新增驱动依赖，保持 I-1；回放仍不接入 Cognition/LLM，保持 I-4。

## Impact

- 代码：新增 `test/acceptance/livesite`（Go 门控 e2e + 站点 fixture + 报告生成）；`Makefile` 新增 `live-site-acceptance` target；`docs/acceptance/` 新增报告模板与实测报告；修正 `internal/interpreter` 的 extraction DSL v1 投影；在 `internal/replayrun` 补 BrowserNode network snapshot→Run Store 摘要接线，并补守护测试。
- 依赖：不新增第三方 Go 依赖（MCP client SDK 已在 go.mod）；运行期依赖 `browser-transport-runtime-wiring` 启用后的真实 driver-cdp `.venv` + 真实 Chrome + 目标站点网络可达。
- 运行：默认 `go test ./...` 跳过；经 `PRAXIS_LIVESITE_ACCEPTANCE=1`（或 Makefile target）显式开启。
