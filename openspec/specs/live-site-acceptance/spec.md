# live-site-acceptance Specification

## Purpose
TBD - created by archiving change live-site-e2e-acceptance. Update Purpose after archive.
## Requirements
### Requirement: 门控的真实站点验收套件
底座 SHALL 提供一套受环境变量门控的真实站点验收 e2e：默认在常规 `go test ./...` 中跳过、不拉起浏览器；仅当显式开启门控（`PRAXIS_LIVESITE_ACCEPTANCE=1` 或对应 Makefile target）且本机具备真实驱动装配与目标站点网络可达时运行。套件 SHALL 经公开工具面（MCP `/mcp` 或本地 REST `/api/tools`）与只读取证 API 驱动一个真实起停的 daemon，SHALL NOT import daemon 内部包做白盒断言（保证"外部 Agent 视角"的真实性）。

#### Scenario: 门控关闭默认跳过
- **WHEN** 未设置验收门控运行常规 `go test ./...`
- **THEN** 该套件被跳过，不拉起 daemon 或浏览器

#### Scenario: 门控开启经工具面驱动
- **WHEN** 开启门控且真实驱动装配就绪、目标站点可达
- **THEN** 套件经 MCP/REST 工具面驱动真实 daemon 执行主链，不读取 daemon 内部状态做断言

### Requirement: 低层原语姿势主链验证
套件 SHALL 覆盖低层原语姿势：`open_session {domain}` → `act navigate {url}` → `observe` → （按需 `act click/type/scroll`）→ `extract {schema}` → `close_session {save_as}`，目标为免登录纯前端页面。首选 `movie.douban.com/top250`；若真实 Chrome 现场命中登录/挑战，则该 fixture 按环境 skip，并由明确用于爬虫练习的公开站 `books.toscrape.com` 完成必过纯抽取主链。套件 SHALL 断言：抽取结果非空且符合 schema、`close_session` 返回 `crystallized:true` 与 `skill_ref`/`version`、随后以显式版本调用 `get_skill` 能读取该 draft；若套件完成治理发布，`search_skills` SHALL 能发现该 published 技能。抽取或结晶失败 SHALL 判为能力缺陷（fail），而站点不可达/结构漂移 SHALL 判为环境问题（skip）。

#### Scenario: 豆瓣纯抽取主链通过
- **WHEN** 门控开启对 `movie.douban.com/top250` 走低层原语姿势
- **THEN** `extract` 返回非空条目（如电影标题列表）、`close_session` 结晶入库、显式版本 `get_skill` 可读取该 draft；若完成发布则 `search_skills` 可发现该技能

#### Scenario: 豆瓣环境 gate 时 fallback 主链通过
- **WHEN** 豆瓣真实 Chrome 现场命中登录/挑战并按环境 skip
- **THEN** 套件对 `books.toscrape.com` 执行同一低层原语、结晶、显式 draft 回放与取证断言；fallback 抽取为空或回放非 0 Token仍须 fail

#### Scenario: 站点结构漂移按环境跳过
- **WHEN** 预探测发现目标页面不可达或抽取 schema 对应结构缺失
- **THEN** 套件 skip 并提示更新 fixture，SHALL NOT 报告为产品能力失败

### Requirement: 0 Token 回放姿势验证
套件 SHALL 对结晶产物执行回放姿势：经 `run_skill`（带 `@version` 显式回放 draft，或经 Web API transition 发布后回放）在真实站点重放，并断言 `cost.tokens==0` 且经 Web API `GET /runs/:run_id` 复核 Run 记录 `run_token_cost==0`、`heal_events==[]`（未触发漂移时）。回放路径出现任何非零 token 计量 SHALL 判为 I-4 违规（fail）。

#### Scenario: run_skill 真实站点 0 Token 回放
- **WHEN** 对已结晶技能调用 `run_skill` 在真实站点回放
- **THEN** 返回 `ok:true`、`cost.tokens==0`，Web API 复核 `run_token_cost==0`（守 I-4）

#### Scenario: 参数化换参复用（含交互 fixture）
- **WHEN** 对含键入步的 fixture（如 1688 搜索）以不同 `inputs` 回放
- **THEN** 回放按新参数执行且 `token_cost==0`，验证 `intent_params`→`${inputs.*}` 参数化复用

### Requirement: 机密与取证断言
套件 SHALL 在验收路径上断言 I-5：若涉及 `%vault:%` 机密，工具面响应、Web API 响应与 artifact/trace 中 SHALL NOT 出现任何机密明文。套件 SHALL 经 Web API 取证端点（`/runs/:run_id`、`/trace`、`/network`）验证 Run 留痕可读，作为真实执行的证据；当 Run 声明可下载 step artifact 时还 SHALL 请求 `/artifacts/:name` 验证回读，当本次 Run 未声明可下载 artifact 时 SHALL 在报告中标为未覆盖，不得伪造 artifact 通过结论。

#### Scenario: 机密路径无明文
- **WHEN** 验收路径涉及机密引用
- **THEN** 工具面/Web API 响应与 trace/artifact 中只见 `%vault:%` 占位符，无明文（守 I-5）

#### Scenario: Run、Trace 与网络取证端点可读
- **WHEN** 一次真实回放完成后查询 Web API 取证端点
- **THEN** 返回该 Run 的 ledger、非空 trace 与非空网络摘要，作为真实执行证据

#### Scenario: Artifact 按声明条件回读
- **WHEN** 一次真实回放的 Run detail 声明可下载 step artifact
- **THEN** 套件 SHALL 请求对应 `/artifacts/:name` 并验证非空内容；若未声明则在报告中标为未覆盖而非 pass

### Requirement: 可插拔站点 fixture 与验收报告
目标站点 SHALL 以可插拔 fixture 表达（域名 + 目标 URL + 抽取 schema + 断言 + 可达性预探测），豆瓣、Books to Scrape 与 1688 为首批实例，新增站点 SHALL 只加 fixture 不改套件骨架。每次门控运行 SHALL 产出标准化验收报告（落 `docs/acceptance/`），如实记录：所用工具面、driver 档位、是否真实 Chrome、目标站点、通过项、skip 项与原因、未覆盖 gate。报告 SHALL NOT 把 fake/bufconn 结果表述为真实站点或真实 Chrome 验收。

#### Scenario: 新增站点只加 fixture
- **WHEN** 需要新增一个免登录目标站点
- **THEN** 只新增一个 fixture（URL + schema + 断言 + 预探测），套件骨架与断言口径零改动

#### Scenario: 验收报告如实标注
- **WHEN** 完成一次门控运行
- **THEN** 生成的报告标注工具面/driver 档位/是否真实 Chrome/目标站点/通过与 skip 项/未覆盖 gate，真实 Chrome 声明附运行证据
