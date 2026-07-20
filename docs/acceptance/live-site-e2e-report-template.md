# Agent-RPA 真实站点验收报告

- 开始时间（UTC）：`<RFC3339>`
- Git revision：`<commit-or-pre-commit>`
- 工作区状态：`<clean-or-reviewed-dirty-paths>`
- 工具面：REST `/api/tools`（主链）+ MCP `/mcp`（smoke）+ Web API `/api/v1`（取证）
- Driver 档位：`T2 / driver-cdp`
- 真实 Chrome：`<true|false>`
- Chrome 版本：`<version>`
- 目标站点：`<public URLs>`

## 验收项

| 验收项 | 结论 | 证据/原因 |
|---|---|---|
| 无驱动降级 | `<blocked-by-dependency|capability-failure>` | `<structured error evidence>` |
| MCP `/mcp` smoke | `<pass|capability-failure>` | `<tool and envelope>` |
| 豆瓣预探测 | `<pass|environment-skip>` | `<reachability/structure>` |
| 豆瓣抽取/结晶 | `<pass|capability-failure>` | `<nonempty fields and skill ref>` |
| 豆瓣 0 Token 回放 | `<pass|capability-failure>` | `<run id and token ledger>` |
| 1688 参数化场景 | `<pass|environment-skip|capability-failure>` | `<interaction or gate reason>` |
| Web API 取证 | `<pass|capability-failure>` | `<run/trace/network/artifact>` |
| I-5 sentinel | `<pass|capability-failure>` | `<scanned surfaces>` |
| 资源清理 | `<pass|capability-failure>` | `<daemon/driver/Chrome/port state>` |

## 未覆盖 gate

- `<login/challenge/site drift/artifact unavailable/other>`

## 口径说明

- `environment-skip` 与 `blocked-by-dependency` 均不是通过。
- 只记录本次实际执行结果；fake/bufconn 不得表述为真实站点或真实 Chrome 验收。
- 只访问免登录公开页面，不尝试绕过登录、人机挑战或站点风控。
