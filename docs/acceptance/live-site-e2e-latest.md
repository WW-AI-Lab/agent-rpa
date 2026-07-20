# Agent-RPA 真实站点验收报告

- 开始时间（UTC）：`2026-07-20T14:06:23Z`
- 工具面：REST /api/tools（主链）+ MCP /mcp（smoke）+ Web API /api/v1（取证）
- Driver 档位：`T2 / driver-cdp`
- 真实 Chrome：`true`
- Chrome 版本：`Google Chrome 150.0.7871.127`
- 目标站点：`https://movie.douban.com/top250`, `https://books.toscrape.com/`, `https://www.1688.com/`

## 验收项

| 验收项 | 结论 | 证据/原因 |
|---|---|---|
| 无驱动降级 | `blocked-by-dependency` | REST 可达且 open_session 返回 JSON 结构化未装配驱动错误；主链未记为通过 |
| MCP /mcp smoke | `pass` | streamable HTTP 调用 search_skills 返回统一语义信封 |
| douban-top250 preprobe | `pass` | 公开免登录目标可达且预探测结构存在 |
| douban-top250 REST observe | `environment-skip` | environment-skip: 站点不可达、结构漂移或人机挑战: NEEDS_HUMAN 页面状态阻断，需要人工处理: login_required login_required tool error: code=NEEDS_HUMAN detail=页面状态阻断，需要人工处理: login_required login_required: tool error: code=NEEDS_HUMAN detail=页面状态阻断，需要人工处理: login_required login_required |
| books-to-scrape preprobe | `pass` | 公开免登录目标可达且预探测结构存在 |
| books-to-scrape extraction | `pass` | REST extract 返回非空且符合 fixture schema |
| books-to-scrape crystallization/get_skill | `pass` | live-site-acceptance-books-to-scrape@books.toscrape.com@0.1.0 draft 可显式读取 |
| books-to-scrape run_skill@version | `pass` | run_33c5440d84d8edea succeeded，cost.tokens=0，heal_events=[] |
| books-to-scrape Web API run ledger | `pass` | /runs/:id 复核 run_token_cost=0，heal_events=[] |
| books-to-scrape Web API trace | `pass` | status=available，items=2 |
| books-to-scrape Web API network | `pass` | status=available，items=31 |
| books-to-scrape Web API artifact | `environment-skip` | 本次 Run 未声明可下载 step artifact；未伪造 artifact 通过结论 |
| books-to-scrape main chain | `pass` | 真实 T2 Chrome 完成抽取、结晶、显式 draft 0 Token 回放与 Web API 取证 |
| 1688-search preprobe | `pass` | 公开免登录目标可达且预探测结构存在 |
| 1688-search REST observe | `environment-skip` | environment-skip: 站点不可达、结构漂移或人机挑战: NEEDS_HUMAN 页面状态阻断，需要人工处理: login_required login_required tool error: code=NEEDS_HUMAN detail=页面状态阻断，需要人工处理: login_required login_required: tool error: code=NEEDS_HUMAN detail=页面状态阻断，需要人工处理: login_required login_required |
| I-5 sentinel scanner | `pass` | 工具响应、Web API、daemon 输出与隔离数据目录均无 sentinel 明文 |
| 资源清理 | `pass` | daemon 已优雅停止，未发现新增 driver-cdp/验收 Chrome 孤儿进程 |

## 口径说明

- `pass` 仅表示对应断言实际执行并通过。
- `environment-skip` 与 `blocked-by-dependency` 均不是通过；原因已在表中记录。
- 本套件只访问免登录公开页面，不尝试绕过登录、人机挑战或站点风控。
- 只有报告同时标明真实 Chrome、T2 driver-cdp 且主链断言为 `pass`，才可作为真实站点验收证据。
