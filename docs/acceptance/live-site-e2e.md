# 真实站点端到端验收

`test/acceptance/livesite` 从外部调用方视角验证真实 `praxisd → driver-cdp → gRPC over UDS → headful Chrome` 链路。主链经 REST `/api/tools` 执行，MCP `/mcp` 做协议面冒烟，Web Management API `/api/v1` 读取 Run、trace、network 与可用 artifact 证据。

本套件默认关闭。常规 `go test ./...` 只会看到明确的 `SKIP`，不会构建/启动 daemon，也不会拉起 Chrome。

## 运行

先准备 driver venv 与本机 Chrome：

```bash
make driver-cdp-venv
make live-site-acceptance-preflight
make live-site-acceptance
```

默认报告写入 `docs/acceptance/live-site-e2e-latest.md`。需要覆盖路径或本机安装位置时：

```bash
make live-site-acceptance \
  LIVESITE_VENV="$PWD/drivers/driver-cdp/.venv/bin/python" \
  LIVESITE_CHROME="/Applications/Google Chrome.app/Contents/MacOS/Google Chrome" \
  LIVESITE_REPORT="$PWD/docs/acceptance/live-site-e2e-latest.md"
```

直接运行 Go gate 也可以：

```bash
PRAXIS_LIVESITE_ACCEPTANCE=1 \
PRAXIS_LIVESITE_REPORT="$PWD/docs/acceptance/live-site-e2e-latest.md" \
go test -count=1 -v ./test/acceptance/livesite
```

## 覆盖范围

- 主链 fixture：公开 `movie.douban.com/top250` 为首选；若真实 Chrome 现场出现登录或挑战，则保留 environment-skip，并由明确用于爬虫练习的 `books.toscrape.com` 以首个商品卡片的书名/价格 object 抽取完成必过回退。两者执行相同的 `open_session → navigate → observe → extract → close_session(save_as) → get_skill@version → run_skill@version` 门槛；两者都未完成完整主链时 target 必须失败。
- 可选 1688 fixture：只有未登录公开页 ready、候选唯一且安全时才执行 `type → submit → extract`；回放使用不同关键词验证 `intent_params → inputs` 换参。登录、验证码、挑战、候选歧义或结构漂移立即停止并记 `environment-skip`。
- 双工具面：REST 承担确定性主断言；MCP streamable HTTP 至少完成一次真实协议调用。
- 取证：`/runs/:id` 复核 `run_token_cost==0`、`heal_events==[]`；`/trace`、`/network` 必须可读且非空；仅在 Run 声明可下载 artifact 时请求 `/artifacts/:name`，没有 artifact 时报告为未覆盖，不伪造通过。
- I-5：Make target 向 daemon 进程环境注入测试 sentinel，套件扫描工具响应、Web API、daemon 输出和隔离数据目录；命中明文立即失败。sentinel 不是用户凭据，也不会写入报告。
- 清理：验收前后比较受管 `driver_cdp`/`praxis-cdp-*` 进程，daemon 停止后出现新增残留即失败。

## 结果口径

| 结论 | 含义 |
|---|---|
| `pass` | 对应断言在本次运行中实际执行并通过 |
| `environment-skip` | 外部站点不可达、结构漂移、登录或人机挑战；不是通过 |
| `blocked-by-dependency` | driver/runtime 前置未满足；不是通过 |
| `capability-failure` | 抽取为空、回放非 0 Token、明文泄漏、取证缺失或其他产品断言失败 |

真实 Chrome 声明必须同时给出 T2 `driver-cdp`、Chrome 版本、工具面、目标站点和资源清理结果。fake、bufconn、本地 `httptest` 或仅“测试进程退出码为 0”均不能替代现场报告。

## 责任使用边界

只允许公开、免登录页面。套件不加载用户 Chrome Profile，不使用 cookie/账号/密码，不自动处理验证码，不绕过登录、挑战或站点风控，不对站点做并发/高频请求。若站点只提供登录后数据，应停止并记录未覆盖 gate。
