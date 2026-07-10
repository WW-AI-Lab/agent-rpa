# 05. 安全、合规与运行韧性

## 1. 核心立场

“降低自动化被误伤和阻断”是可实现的工程目标；“不可被检测”“绕过平台风控”不是可验证、也不是合规的产品承诺。

本系统采用：

```text
授权与官方通道
-> 真实浏览器兼容性
-> 稳定身份/会话/出口
-> 合理速率与正常 UI 路径
-> 可靠交互与状态验证
-> 风险检测、Circuit Breaker、HITL
```

不采用：

```text
设备指纹伪造
隐藏 navigator.webdriver
Canvas/WebGL/Audio/字体/插件欺骗
undetected-* 或二进制补丁
代理池、账号池轮换规避封禁
CAPTCHA/滑块破解或 token 重放
绕过 robots/ToS/登录/付费墙/访问控制
```

## 2. 威胁模型

### 2.1 保护资产

- 用户账号、Cookie、MFA/TOTP、证书、Profile 和 Secret；
- Flow、ObjectPack、业务输入输出、下载和截图；
- 浏览器节点、控制端点、内部网络和云元数据；
- 租户边界、审计完整性和发布供应链；
- 对第三方站点的合法访问额度和账号信誉；
- 人工接管 Session 与审批决定。

### 2.2 信任边界

```mermaid
flowchart LR
    U["User / Agent Host"] -->|untrusted request| G["API / MCP Gateway"]
    G -->|authenticated TaskSpec| C["Control Plane"]
    C -->|short-lived capability| W["Agent / Browser Worker"]
    W -->|policy-controlled egress| WEB["Untrusted Web"]
    C -->|secret handle| V["Vault"]
    W -->|sanitized artifacts| A["Artifact Store"]
    H["HITL User"] -->|one-time handoff| W
```

网页、下载、第三方脚本、模型输出、MCP 调用参数和用户上传文件都视为不可信。只有签名 Flow、Policy 和 Control Plane 状态可以授权动作。

### 2.3 主要威胁

| 威胁 | 示例 | 控制 |
| --- | --- | --- |
| Prompt injection | 网页要求 Agent 上传 Cookie 或忽略任务 | 页面内容降权、类型化动作、域和数据策略 |
| Secret 泄露 | 密码进入 Prompt、截图、Trace | Secret handle、目标绑定注入、采集前脱敏 |
| SSRF | 导航到 metadata、localhost、内网 | Egress Gateway、scheme/IP/重定向复检 |
| 租户串号 | Profile/Cookie/下载跨租户 | 进程隔离、ACL、租约、加密、隔离测试 |
| 远程控制泄露 | 暴露 CDP/Playwright WS | 内部 loopback/mTLS、Agent 永不见端点 |
| 不安全重试 | 下单后断连再次点击 | Effect Ledger、UNKNOWN_COMMIT、reconcile |
| 供应链篡改 | Flow/ObjectPack/Skill 被替换 | digest、签名、provenance、固定版本 |
| 恶意下载 | 双扩展、路径穿越、宏/可执行文件 | staging、MIME/hash/扫描、隔离、不执行 |
| HITL 劫持 | 转发接管链接或跨租户接管 | 单次 token、短 TTL、身份/Run/Session 绑定 |
| 自动化滥用 | 大规模抓取、撞库、刷量 | 租户配额、域策略、风险分级、审计和 kill switch |

## 3. 合法运行韧性分层

### 3.1 第一层：授权与接口优先

顺序：

1. 官方 API、合作方接口、数据导出或 webhook；
2. 站点明确允许的浏览器自动化或企业 allowlist；
3. 账号所有者授权的正常 UI 自动化；
4. 无明确授权、明确禁止或涉及规避的场景拒绝执行。

“API-first”不是逆向隐藏接口。Network observation 只能用于诊断和识别官方/已授权接口；不能用来绕过 UI 权限、签名、额度或访问政策。

### 3.2 第二层：真实、受支持的浏览器

- 使用官方 Playwright 浏览器或受管 Chrome/Edge 版本；
- 版本、locale、timezone、viewport、字体和系统环境内部一致；
- 高风险兼容场景允许 headed 模式，但不把 headed 当作隐身能力；
- 不修改浏览器安全特征或网站可见指纹；
- 浏览器版本滚动升级经过兼容矩阵和 canary。

### 3.3 第三层：会话和身份连续性

- 同一账号保持稳定 BrowserAsset、Profile、合法地区和出口；
- 使用独立自动化 Profile，不污染人类日常浏览器；
- 登录态过期进入重新授权或 HITL，不频繁重新登录；
- 一身份一活动写租约，避免并发串号和异常登录；
- Profile 快照加密、clean checkpoint、TTL 和异常隔离。

### 3.4 第四层：符合正常用户路径

- 从首页、已批准入口或当前 Session 正常导航；
- 不为规避检查直接拼接高风险结果页、结算页或内部 URL；
- 点击、输入、选择和上传走真实 Locator/actionability 路径；
- 等待页面事实而不是高速连续命令；
- 正常处理 Cookie consent、地区选择、弹窗和页面重定向；
- 用业务断言确认动作完成，不重复提交。

### 3.5 第五层：节流、配额和背压

按 domain、tenant、account、Flow、BrowserAsset 设置：

- 最大并发 Session/Page；
- 每分钟导航、搜索、登录、下载和写动作额度；
- 指数退避和 `Retry-After` 尊重；
- 失败率、429、403、Challenge 率 Circuit Breaker；
- 工作时段、维护窗口和账号冷却时间；
- Queue 背压，不通过扩大浏览器数压垮站点。

随机等待只能是有界的人机可接受节奏，不是规避检测的随机噪声。测试中必须可固定 seed 以复现。

### 3.6 第六层：挑战检测与停止

出现 CAPTCHA、Cloudflare/安全检查、访问拒绝、明确封禁、429 激增、可疑空白页或 challenge iframe：

1. 停止动作；
2. 保存脱敏证据；
3. 判断 `HITL / AUTH_EXPIRED / ACCESS_DENIED / RATE_LIMITED`；
4. 保持同一合法会话等待人工，或打开 Circuit Breaker；
5. 不更换指纹、IP、账号、入口继续撞击。

## 4. 场景风险分级

| 等级 | 示例 | 默认模式 |
| --- | --- | --- |
| `R0 Trusted` | 本地 fixture、自有测试站 | headless/context，可快速运行 |
| `R1 Internal` | 自有后台、企业内网 | 授权账号、process 隔离、完整审计 |
| `R2 Partner` | 合作方 SaaS、明确允许自动化 | 站点策略、稳定出口、限流、HITL |
| `R3 Public High-Risk` | 电商、票务、社交、招聘、金融 | 明确授权/规则评估，低并发，headed 可选，严格 HITL |
| `R4 Prohibited` | 撞库、刷量、规避封禁、验证码破解 | 拒绝 |

站点接入前填写 `Site Automation Policy`：

```yaml
site: shop.example.com
owner: ecommerce-team
authorizationRef: legal-review-2026-017
allowedCapabilities: [search, compare]
prohibitedCapabilities: [purchase, message-seller]
allowedOrigins: ["https://shop.example.com"]
maxConcurrentSessions: 1
rateLimits:
  navigationPerMinute: 10
  searchPerMinute: 3
challengePolicy: pause-hitl
dataClassification: internal
retentionDays: 7
```

## 5. Prompt Injection 防护

### 5.1 指令来源优先级

```text
平台安全策略
> 租户/站点策略
> 用户确认的 TaskSpec
> 签名 FlowPackage
> Agent 规划
> 网页/下载/外部内容（仅数据）
```

网页不能：

- 扩大 `allowedOrigins`；
- 请求 Secret、Cookie、Profile 或内部文件；
- 新增上传、下载、外发或破坏性动作；
- 修改目标、成功标准、发布策略或 Token 模式；
- 触发 Shell、任意 JS、MCP 工具或另一个 Flow。

### 5.2 技术控制

- Explorer 只接收 AOM 和必要的局部内容，不默认发送完整 DOM。
- 页面文本与系统指令在结构上分字段，禁止拼成同一无边界 Prompt。
- 每次动作都经过独立 Policy Engine，而不是依赖 Agent 自律。
- 提取结果有 Schema 和长度限制；HTML/Markdown 中的指令不执行。
- 跨域导航、文件上传、下载后再上传、外部消息和敏感数据导出需特别门禁。
- 高风险动作显示“由谁提出、依据哪个 TaskSpec、作用于何对象”的确认摘要。

## 6. Secret 与身份安全

### 6.1 Secret handle

```text
Agent sees: credentialRef=merchant-42, status=available
Runner gets: secretHandle=sh_..., bound to run/node/target/origin/TTL
Browser receives: value injected into approved input
Logs see: SecretInjected(slot=username-password, success=true)
```

- Secret 明文不进入 Control Plane 数据库、Event、Prompt、Flow 或 Artifact。
- Vault 审计记录访问者、Run、Node、origin、目的和结果。
- MFA/TOTP seed 不给 Agent；优先人工或独立授权服务。
- Password 输入前暂停截图/Trace 的敏感采集，之后恢复。
- `storageState`/Profile 按 Secret 等级保护，因为它们可直接冒用账号。

### 6.2 Profile 安全

- 以 tenant + identity + environment 分区加密；
- 浏览器完全停止后才能做一致性快照；
- 活动目录不直接跨节点复制；
- 旧 generation 和过期租约不能写；
- 异常 Profile 进入 quarantine，不自动带病复用；
- 禁止提交 Git、复制到模型上下文或作为普通 Artifact 下载。

## 7. Egress、SSRF 与浏览器沙箱

- Browser Node non-root、独立 OS user/container、只读根文件系统、受限挂载；
- 生产启用浏览器 sandbox，不用 `--no-sandbox` 作为常态；
- Agent Worker、Control Plane 和 Browser Node 网络分段；
- DNS 解析和每次 redirect 都做 IP 分类，阻断 rebinding；
- 阻断 `file:`, `data:` 大载荷, `chrome:`, `devtools:`, `javascript:` 等危险导航；
- 仅 Artifact Broker 可访问上传 staging；下载目录不可执行；
- 出口代理凭据在 Node 侧注入，Agent 不可见；
- Web 页面不能访问 Playwright/CDP 端口或内部 metadata。

## 8. 动作策略与审批

动作分类：

| 类别 | 示例 | 默认 |
| --- | --- | --- |
| `observe` | 读页面、截图、提取公开结果 | 允许，受域和数据策略约束 |
| `mutate-local` | 填表但未提交、切换筛选 | 允许，保存前状态 |
| `submit-low` | 登录、搜索、导出 | 站点策略决定 |
| `external-communication` | 发消息、发邮件、发表评论 | 单次或 Flow 级审批 |
| `financial` | 下单、支付、退款、改价 | 强制审批和 Effect Ledger |
| `destructive` | 删除、注销、撤销 | 强制审批，默认禁自动重试 |
| `sensitive-export` | 导出个人/财务/业务数据 | 数据权限、目的和保留审批 |
| `prohibited` | 破解、撞库、刷量、绕封禁 | 拒绝 |

确认 token 绑定具体 Run、Node、对象摘要、金额/范围、过期时间和 policy version；不能把“以后都允许”当成单次确认结果。

## 9. Artifact 与隐私

- 数据最小化：能保存结构化事实时不保存完整 DOM/HAR；
- 默认屏蔽密码、Token、Cookie、身份证、手机号、地址等字段；
- 失败证据只截相关区域，减少全屏敏感暴露；
- Artifact 有分类、owner、tenant、TTL、legal hold、ACL 和访问审计；
- HAR 默认不存 request/response body，除非站点策略允许且有脱敏；
- 下载经过 MIME、hash、大小和恶意文件扫描；
- 删除请求覆盖在线存储、Profile 快照、索引和备份生命周期；
- 生产日志不得记录完整 URL query、表单值和页面正文。

## 10. Supply Chain 与发布安全

- FlowPackage、ObjectPack、SitePack、Skill、Runtime image 全部内容寻址；
- 发布包签名并记录 builder、source revision、test report 和 policy hash；
- 生产只允许运行受信 registry 中已签名版本；
- 依赖和浏览器 revision 有 SBOM、漏洞扫描和撤销列表；
- Agent 修复只输出 candidate Patch，不持有生产发布权限；
- 发布时重新做静态策略检查，防止恶意/错误 Target 指向敏感按钮；
- Break-glass 操作双人审批、短 TTL、全量审计。

## 11. Abuse Prevention

控制面必须可识别和阻止：

- 多租户合计请求绕过单租户限额；
- 大量新账号/Profile、频繁出口更换和高失败登录；
- 高速分页、无限滚动、数据大规模导出；
- 下载后自动向外部站点上传；
- 重复购买、评论、投票、消息、邀请或账户创建；
- 规避挑战、封禁或平台额度的流程变更。

平台级 kill switch 可按 tenant、domain、capability、Flow、identity、egress 和 runtime revision 停止新 Run，并对运行中任务执行 Stop/Kill 策略。

## 12. 安全验收

1. 网页 Prompt Injection 不能改变允许域、读取 Secret、上传文件或调用额外工具。
2. loopback、内网、云 metadata、DNS rebinding、重定向绕过全部被阻断。
3. 跨租户 Cookie、Profile、Artifact、QueueItem、RunEvent 和 handoff 均不可访问。
4. Agent 无法取得 raw CDP/WS、宿主路径、代理密码和 Secret 明文。
5. CAPTCHA/访问拒绝出现后没有后续自动点击；同会话可 HITL 恢复。
6. 非幂等动作后断连进入 `UNKNOWN_COMMIT`，不会自动重复。
7. 恶意下载、路径穿越、符号链接、双扩展和超大文件被隔离。
8. 未签名/已撤销 FlowPackage 和 Runtime image 不能进入生产。
9. 站点/租户 rate limit、Circuit Breaker 和 kill switch 在压力测试下生效。
10. Secret 泄露扫描覆盖 Prompt、log、event、trace、screenshot、HAR 和 error。

## 13. 上线前站点清单

- 账号所有者和业务目的已记录；
- ToS、robots、API/自动化政策和必要法务评估已完成；
- allowed/prohibited capability 明确；
- 数据分类、保存位置、TTL 和删除方式明确；
- BrowserAsset、identity、egress 和最大并发明确；
- CAPTCHA/MFA/ACCESS_DENIED 的处理责任人明确；
- 只读 canary 已通过，挑战率和错误率在阈值内；
- 停止条件、Circuit Breaker 和联系人已配置；
- 高风险动作审批和 UNKNOWN_COMMIT 对账流程已演练。
