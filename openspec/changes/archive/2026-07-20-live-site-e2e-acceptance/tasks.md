## 1. 依赖门与骨架（主 agent 顺序，先行 gate）

- [x] 1.1 确认 `browser-transport-runtime-wiring` 已落地并可启用真实驱动（`runtime.driver.enabled: true` + `make driver-cdp-venv` + 真实 Chrome）；若未落地，套件降级为"工具面可达 + 结构化失败"冒烟并把主链断言标记 blocked-by-dependency（不误判为通过）。完成标准：依赖状态在套件启动时被显式判定并记录。
- [x] 1.2 搭建门控 e2e 骨架 `test/acceptance/livesite`：env 门控（`PRAXIS_LIVESITE_ACCEPTANCE=1`）默认 skip；以隔离 `PRAXIS_DATA_DIR` 起停真实 daemon（非 bufconn）；提供经 REST `/api/tools` 与 MCP `/mcp` 两条驱动面的 helper。完成标准：门控关闭时 `go test ./...` 跳过、不起 daemon。这是共享骨架，fixture 任务依赖，先定。
- [x] 1.3 定义站点 fixture 抽象接口（域名 + 目标 URL + 抽取 schema + 断言函数 + 可达性预探测 + 是否含交互）。完成标准：接口评审通过、豆瓣占位 fixture 可编译。这是共享契约，2.x fixture 依赖，先定。

## 2. 主链与 fixture 实现（骨架冻结后可并发）

- [x] 2.1 实现失败分类器与预探测：目标页不可达/抽取结构缺失/命中人机挑战 → skip（环境）；抽取空/回放非 0 Token/机密明文 → fail（能力）。上下文输入：design.md 决策 D4。
- [x] 2.2 实现低层原语姿势主链驱动：`open_session→act navigate→observe→(act)→extract→close_session(save_as)`，随后以显式版本 `get_skill` 断言 draft 已入库；完成治理发布时再以 `search_skills` 断言可发现。序列范例借用 `test/integration/mcp_sc6_test.go` 旅程 A。产出经 REST 面的可复现调用序列。
- [x] 2.3 实现回放姿势驱动：`run_skill` 带 `@version` 显式回放 draft（主用例）+ 可选 Web API transition 发布后回放；断言 `cost.tokens==0`。序列范例借用 SC6 旅程 B。
- [x] 2.4 实现取证断言：经 Web API `/runs/:id`（`run_token_cost==0`、`heal_events`）、`/trace`、`/network`、`/artifacts/:name` 复核；I-5 机密无明文否定断言。上下文输入：`internal/webapi/handler`。
- [x] 2.5 实现纯抽取主 fixture：豆瓣（`movie.douban.com/top250`，schema=标题/评分）为首选；若真实 Chrome 现场要求登录/挑战，保留 environment-skip 并以公开爬虫练习站 Books to Scrape（首个商品卡片 object schema=书名/价格）作为必过 fallback，不放宽结晶、0 Token 回放与取证断言。
- [x] 2.6 实现 1688 fixture（搜索结果页，含 `act type`→提交→`extract`，验证 `intent_params` 参数化换参复用）；若实测结构/反爬不稳定，降级为可选 fixture 并在报告注明。可与 2.5 并发（各自独立 fixture 文件）。
- [x] 2.7 实现验收报告生成：落 `docs/acceptance/`，记录工具面/driver 档位/是否真实 Chrome/目标站点/通过与 skip 项/未覆盖 gate；提供报告模板。
- [x] 2.8 修复真实回放暴露的 extraction DSL 漂移：`internal/interpreter` 输出与探索路径一致的 v1 object schema（含 `version/type`、`attr`→`attribute`、type alias、locator scope），补真实 driver 线协议形状的单元守护；不得以放宽 driver 校验或 fixture skip 规避。
- [x] 2.9 补齐真实回放网络摘要：解释器遍历前以 network-only snapshot 启用 BrowserNode 会话监视，遍历后读取并按 `request_id` 聚合为 `observability.NetworkEvent`，经既有 `ReplayTelemetry` 接线落库；采集错误 fail-open 且不得持久化 URL path/body/header。补聚合、一次性消费与不改变回放结局的测试。

## 3. 运行入口（主 agent 顺序）

- [x] 3.1 新增 Makefile target `live-site-acceptance`（设门控 env、运行套件、生成报告）与运行前置检查（driver venv 存在、真实 Chrome 可探测、目标站点预探测），改共享文件 `Makefile` 由主 agent 完成。
- [x] 3.2 更新 `docs/` 说明如何运行本套件与解读报告；明确责任使用边界（仅免登录公开页面）。

## 4. Parallelization Plan

- [x] 4.1 骨架与共享契约（任务组 1）必须由**主 agent 顺序**完成：门控骨架、fixture 接口是跨任务共享契约，冻结前不分派。
- [x] 4.2 实现阶段可并发：派 sub-agent（优先模型 Fable5；当前运行环境不可用时使用继承模型并留痕）分别做 2.5 豆瓣 fixture 与 2.6 1688 fixture（各自独立文件，仅经 1.3 接口交界，读写不重叠）；2.2/2.3/2.4 主链与断言可由另一 sub-agent 并行，上下文 `test/integration/mcp_sc6_test.go` + `internal/mcpserver/rest.go` + `internal/webapi/handler`。
- [x] 4.3 Makefile/docs（任务组 3）改共享文件，由**主 agent 顺序**在实现合并后完成。
- [x] 4.4 真实站点运行取证（5.x）需独占本机 Chrome 与网络，由**主 agent 串行**运行并如实留档，不并发（避免对站点加压与结果串扰）。

## 5. Architecture Verification

- [x] 5.1 门控默认跳过验证（可 sub-agent）：常规 `go test ./...` 不触发本套件、不起 daemon/浏览器。对应 spec「门控的真实站点验收套件」。
- [x] 5.2 依赖降级验证（可 sub-agent）：真实驱动未启用时，套件对 `open_session`/`run_skill` 得到结构化"未装配驱动"错误，主链断言标记 blocked-by-dependency 而非 pass。对应 design 风险项。
- [x] 5.3 纯抽取主链真实取证（主 agent 串行，门控开启）：豆瓣首选；若其现场要求登录/挑战则保留 environment-skip，并由 Books to Scrape fallback 完成低层原语非空抽取、结晶入库、`run_skill` 回放 `token_cost==0`、Web API 复核 `run_token_cost==0`、无孤儿 Chrome。对应 spec「低层原语姿势主链验证」「0 Token 回放姿势验证」。产出验收报告。
- [x] 5.4 I-4/I-5 运行时断言（主 agent 串行，门控开启）：回放路径任何非零 token 即 fail；机密路径工具面/Web API/trace 无明文。对应 spec「机密与取证断言」。
- [x] 5.5 1688 参数化姿势取证（主 agent 串行，门控开启，视 2.6 实测）：含键入步的换参 `run_skill` 复用且 `token_cost==0`；若站点不稳定则 skip 并在报告注明未覆盖。对应 spec「0 Token 回放姿势验证」参数化场景。
- [x] 5.6 门槛套件（主 agent 汇总）：`openspec validate --all --strict`、`go build ./...`、常规 `go test ./...` 全绿；验收报告如实标注 driver 档位/是否真实 Chrome/未覆盖 gate，不把 fake/bufconn 表述为真实站点验收（AGENTS.md 证据口径）。
