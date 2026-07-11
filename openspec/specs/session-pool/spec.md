# session-pool Specification

## Purpose
TBD - created by archiving change browser-runtime-lifecycle. Update Purpose after archive.
## Requirements
### Requirement: 会话请求调度与暖启动复用
池调度器 SHALL 接受携带（域、可选身份、可选期望档位）的会话请求，并优先复用已存在的、同身份且兼容档位的 `Parked` 会话（暖启动）；无可复用会话时 SHALL 新建会话（冷启动）。复用命中时 SHALL 将该会话从 `Parked` 恢复到 `Ready` 并从空闲池移除；复用 SHALL 让同一身份"连续在线"以更贴近真人，而非每次全新会话。

#### Scenario: 命中同身份空闲会话暖复用
- **WHEN** 会话请求指定身份 A，且池中存在身份 A 的 `Parked` 会话且档位兼容
- **THEN** 调度器复用该 `Parked` 会话（暖启动），不新建进程，会话回到 `Ready`

#### Scenario: 无可复用会话冷启动新建
- **WHEN** 会话请求需要一个当前没有任何 `Parked` 会话可复用的身份
- **THEN** 调度器新建会话（冷启动），从 Profile 库取画像、按需取代理出口后 `LaunchSession`

### Requirement: Parked 会话池的 LRU + TTL 管理
调度器 SHALL 维护一个 `Parked` 会话池，按 LRU 顺序在容量上限（可配置 `max_idle`）触及时淘汰最久未使用的会话，并对每个 `Parked` 会话施加可配置 TTL；被淘汰或达 TTL 的会话 SHALL 触发其生命周期关闭（转 `Idle` 关闭进程）。池的容量、TTL 与暖复用开关 SHALL 可经 `praxis.config` 配置。

#### Scenario: 容量上限触发 LRU 淘汰
- **WHEN** `Parked` 池已达 `max_idle` 上限且又有新会话进入 `Parked`
- **THEN** 最久未使用的 `Parked` 会话被淘汰并关闭其底层进程

#### Scenario: TTL 到期回收
- **WHEN** 某 `Parked` 会话驻留时长超过配置 TTL 仍未被复用
- **THEN** 该会话被回收关闭，不再占用进程资源

### Requirement: 按域并发与速率护栏
调度器 SHALL 按目标域施加并发会话数上限与请求速率上限（均可配置）。当某域并发已达上限时，新请求 SHALL 排队或被拒绝（按配置策略），SHALL NOT 无限制地为同一域拉起会话。护栏计数 SHALL 在会话创建、复用与回收时保持准确，不因崩溃恢复而重复计数或计数泄漏。

#### Scenario: 并发达上限时排队
- **WHEN** 某域活动会话数已达配置的并发上限，又收到该域的会话请求
- **THEN** 新请求按策略排队等待或收到明确的限流拒绝，不会突破上限

#### Scenario: 速率上限限流
- **WHEN** 某域的会话/请求创建速率超过配置上限
- **THEN** 调度器对超出部分施加限流，保证不超过配置速率

#### Scenario: 回收后并发计数正确释放
- **WHEN** 某域一个会话被回收关闭
- **THEN** 该域的并发计数相应减少，释放出的配额可供后续请求使用

### Requirement: 可选代理出口编排（本地优先）
调度器 SHALL 默认不启用代理出口（本机 IP 与宿主指纹天然自洽为最优隐身形态）；仅当站点策略要求或身份声誉风险触发时，SHALL 为新建会话从代理出口池分配一个出口，并将出口地理作为约束传入生命周期的一致性自检门（出口地理与画像地理不一致时由自检门以 `GeoMismatch` 拒启）。代理出口的启用条件 SHALL 可配置。

#### Scenario: 默认不启用代理
- **WHEN** 会话请求未命中任何要求代理的策略且身份无声誉风险
- **THEN** 调度器以本机直连出口新建会话，不分配代理

#### Scenario: 策略要求时分配出口并交自检校验
- **WHEN** 站点策略要求使用 T3 代理出口
- **THEN** 调度器从出口池分配一个（优先住宅）出口，并将其地理作为一致性约束交由 `Warming` 自检门校验

