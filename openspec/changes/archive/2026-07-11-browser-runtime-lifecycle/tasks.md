## 1. 前置与脚手架

- [x] 1.1 确认 `browsernode-contract` 生成的 Go stub 可用（`LaunchSession`/`SelfCheck`/`SaveState`/`CloseSession`/`Capabilities`）；缺失时以最小 in-memory fake `BrowserNode` 顶替，作为本 change 全部单测/集成测试的契约边界。完成标准：fake 驱动可被生命周期代码依赖并编译通过。
- [x] 1.2 在 `daemon-runtime` 的 `transport` 装配位注册运行时组件骨架（`Name/Start/Stop` 空转即成功），`Start` 初始化空池、`Stop` Drain 全部会话。完成标准：`praxisd` 启动/停止时该组件按注册顺序被调用、`/statusz` 可见。
- [x] 1.3 新增会话池、护栏、代理出口的配置段到 `praxis.config`（`max_idle`、`ttl`、`warm_reuse`、按域 `concurrency`/`rate`、代理启用条件）。完成标准：配置可加载、有默认值、缺省不报错。

## 2. browser-lifecycle 实现

- [x] 2.1 实现会话状态机：枚举 10 状态 + 转移表（仅允许 spec 列出的合法转移），非法转移拒绝并记 error；每次转移输出 `session_id/from/to/reason` 结构化日志。完成标准：转移表单测覆盖全部合法/非法转移。
- [x] 2.2 实现 `Launching→Warming` 流程：调用 `LaunchSession` 起进程（本 change 经 fake/真实驱动），Warming 阶段调用 `SelfCheck`。完成标准：正常路径可达 `Ready`。
- [x] 2.3 实现 Warming 一致性自检门（I-3）：解析 `CoherenceReport`，指纹不自洽→`LaunchFailed(CoherenceFail)`，地理不一致→`LaunchFailed(GeoMismatch)`，通过→`Ready`。完成标准：三分支单测。
- [x] 2.4 实现崩溃恢复：`Busy` 崩溃/断连/无响应→`Recovering`，从持久化 cookies/URL/回放检查点重建并**再次经 Warming 自检门**，重试超限→`Failed`。完成标准：从检查点续跑（非从头）+ 重试超限判失败 + 恢复后复检 三条单测。
- [x] 2.5 实现空闲回收：`Ready` 空闲超时/被回收→`Draining`（调用 `SaveState`）→`Parked`；`Parked` 达 TTL→`Idle` 关闭进程并释放句柄/临时目录。完成标准：回收周期后进程/句柄计数归零。
- [x] 2.6 确保恢复/持久化路径无机密明文（I-5）：机密仅经 `%vault:...%` 占位。完成标准：断言持久化状态与日志不含明文机密。

## 3. session-pool 实现

- [x] 3.1 实现调度：请求（域/身份/期望档）→ 命中同身份兼容档 `Parked` 则暖复用（`Parked→Ready`、移出空闲池），否则冷启动新建。完成标准：命中/未命中两路径单测。
- [x] 3.2 实现 Parked 池：按 `(identity, tier)` 索引 + 全局 LRU（`max_idle`）+ 每项 TTL；容量满 LRU 淘汰、达 TTL 回收，均触发生命周期关闭。完成标准：LRU 淘汰 + TTL 回收单测。
- [x] 3.3 实现按域并发/速率护栏：达并发上限排队或限流拒绝；创建/复用/回收/恢复四路径下计数准确、不重复不泄漏。完成标准：并发上限、速率限流、回收释放配额、恢复不重复计数四条单测。
- [x] 3.4 实现可选代理出口编排：默认不启用；策略/声誉风险触发时从出口池分配（优先住宅），将出口地理作为约束传入自检门。完成标准：默认直连 + 策略要求分配并交自检 两路径单测。

## 4. profile 实现

- [x] 4.1 实现 Identity Profile 库：`(profile, seed)` 登记/选取，同身份返回字节级稳定画像；未指定 profile 时宿主 OS 匹配优先（darwin/arm64→Mac 家族）。完成标准：稳定性 + OS 匹配单测。
- [x] 4.2 实现一身份一持久化状态目录与隔离：cookies/localStorage/用户数据目录专属、互不共享、跨会话连续；机密仅 Vault 占位。完成标准：隔离 + 跨会话连续 + 无明文 三条单测。
- [x] 4.3 实现身份轮换 + 地理一致约束：达阈值从候选集轮换；被选身份画像地理须与出口地理一致，冲突交自检门 `GeoMismatch` 拒启。完成标准：轮换触发 + 地理一致约束单测。

## 5. Parallelization Plan

- [x] 5.1 主 agent **先顺序完成** 第 1 组（脚手架/契约边界/配置/组件装配位），因其为共享接口与文件（`daemon-runtime` 装配点、`praxis.config`、fake 驱动），是后续所有并发切片的依赖 owner。（落地：`internal/transport/core` 叶子基础包——port 接口 + 10 态状态机 + RuntimeConfig + 跨切片接口 + FakeNode。）
- [x] 5.2 第 2/3/4 组作为**三个独立实现切片**并发委派给 **Fable 5** sub-agent（各切片仅依赖 `core` 接口、互不 import，独立编译测试）：
  - browser-lifecycle 切片 → `internal/transport/lifecycle`（状态机驱动 + 自检门 + 恢复 + 回收 + 单测）。
  - session-pool 切片 → `internal/transport/pool`（调度/LRU+TTL/护栏/出口 + 单测）。
  - profile 切片 → `internal/transport/profile`（画像库/隔离/轮换 + 单测）。
- [x] 5.3 冲突边界：三切片共享的"自检门契约"（`CoherenceFail`/`GeoMismatch` 语义）与"生命周期↔池的会话交接接口"（`core.Launcher`/`core.Session`/`core.ProfileStore`）由主 agent 先钉定接口签名，sub-agent 只依赖不修改；主 agent 汇总三切片、装配 `component.go`、跑全量 `go test ./...` 后集成（三切片报告均反馈 core 接口足够、无需改动）。
- [x] 5.4 测试矩阵设计（状态转移全枚举、护栏四路径计数、恢复三路径）由各切片 sub-agent 依据 specs 产出并实现为单测，主 agent 审阅并入。

## 6. Architecture Verification

- [x] 6.1 单元测试（纯逻辑）：状态机转移表、LRU+TTL 淘汰、按域护栏计数、身份画像稳定性/OS 匹配、地理一致约束 —— 全部纳入 `go test ./...`。完成标准：CI 绿。（`go test ./... -race` 全绿。）
- [x] 6.2 契约测试（守 I-1）：本 change 仅经 `BrowserNode` 契约与浏览器交互；用 in-memory fake 驱动跑通生命周期，断言不依赖任何具体驱动实现。完成标准：替换 fake 为其他实现无需改生命周期/池代码。（运行时只依赖 `core.BrowserNode`；集成测试经 `core.FakeNode` 跑通冷启动/复用/恢复/回收全栈。）
- [x] 6.3 集成测试（`go test -tags=integration ./test/...`）：覆盖 (a) 崩溃恢复从检查点续跑、(b) Warming 一致性自检拒启（构造 `CoherenceFail`/`GeoMismatch`）、(c) 空闲回收后进程/句柄不泄漏。完成标准：三场景通过。（本 change 无真实驱动，经 `core.FakeNode` 隔离契约边界；真实 Chrome 待 `transport-driver-cdp-t2` 注入真实驱动客户端即可复用同批场景。）
- [x] 6.4 不变量守护 I-3：断言任何进入 `Ready` 的会话（含恢复路径）均经过自检门且报告自洽+地理一致；恢复路径不得跳过自检。完成标准：回归测试覆盖"恢复后复检"。（`test/invariants/browser_runtime_test.go::TestInvariantReadyOnlyThroughSelfCheckGate`。）
- [x] 6.5 不变量守护 I-5：断言持久化 Profile 状态、`SaveState` 产物与运行日志中不出现机密明文，仅见 `%vault:...%` 占位。完成标准：静态扫描 + 测试断言。（`TestInvariantNoPlaintextSecretInRuntime`：全栈跑一轮后断言日志/StateRef/StateDir 无明文与代理凭据/URL。）
- [x] 6.6 无泄漏回归：脚本化"启动→空闲→回收→关闭"周期后统计存活会话/句柄为期望基线。完成标准：周期结束无本 change 残留。（`test/integration::TestIntegrationIdleRecycleNoLeak`/`TestIntegrationParkedTTLReclaim`：周期后 `FakeNode.LiveCount()==0`。）
- [x] 6.7 回滚验证：将运行时组件退回空实现占位，`praxisd` 仍能正常启停且无残留 Parked 进程。完成标准：回滚后 `/healthz` 200、无泄漏。（无驱动空池即本 change 生产形态；`TestInvariantRuntimeRollbackCleanStartStop` 装配完整 daemon 断言启停干净、`/healthz` 200、`/statusz` 见 transport。）
