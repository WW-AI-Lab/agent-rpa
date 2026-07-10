# bootstrap-praxisd-skeleton · Tasks

## 1. 模块初始化与目录骨架

- [ ] 1.1 确认本机 Go 工具链 ≥ 1.26（`go version`）；不满足则安装后再继续。完成标准：命令输出版本 ≥ go1.26。
- [ ] 1.2 初始化 Go module（`go mod init` 后添加 `gopkg.in/yaml.v3`），module path 与仓库路径一致。完成标准：`go.mod` 存在且 `go mod tidy` 干净。
- [ ] 1.3 建立目录骨架：`cmd/praxisd/`、`internal/{daemon,config,orchestrator,registry,recorder,crystallizer,interpreter,selfheal,batch,locator,cognition,transport,policy,vault,observability}/`、`pkg/`、`api/proto/`、`drivers/`、`test/integration/`、`test/e2e/`（空目录用 `.gitkeep` 或 doc.go 占位）。完成标准：目录与 AGENTS.md 仓库结构一致。

## 2. config 能力实现

- [ ] 2.1 在 `internal/config` 定义配置结构体：`daemon`（`listen`、`shutdown_timeout`、`log.format`、`log.level`、`allow_remote`）与宽松占位段 `cognition`/`adapters`/`vault`（保留原始映射，不定义强类型字段，见 design.md 风险项）。完成标准：结构体字段与 spec `config` 一致。
- [ ] 2.2 实现配置定位（`--config` > `PRAXIS_CONFIG` > `./praxis.config` > `~/.praxis/praxis.config`）、YAML 解析（未知顶层 key 报错）与默认值填充。完成标准：spec 场景"显式路径优先""空配置获得完整默认值""无配置文件时以默认值启动"可测。
- [ ] 2.3 实现配置校验：`listen` 合法且默认 loopback（非 loopback 需 `allow_remote: true`）、`log.level`/`log.format` 枚举、`shutdown_timeout` 正时长；校验失败逐项列出错误。完成标准：spec 场景"非法监听地址被拒绝""非法日志级别被拒绝"可测。
- [ ] 2.4 config 表驱动单测：定位优先级、语法错误快速失败、默认值、校验各错误路径、`%vault:...%` 占位符原样透传与"vault 段为空时占位符不被解引用"。完成标准：`go test ./internal/config/...` 通过，覆盖 spec 全部 scenario。

## 3. daemon-runtime 能力实现

- [ ] 3.1 在 `internal/daemon` 定义 `Component` 接口（仅 `Name()`、`Start(ctx)`、`Stop(ctx)` 三方法，见 design.md D1/风险项）与注册表：顺序 `Start`、逆序 `Stop`、任一 `Start` 失败即逆序回滚并返回错误。完成标准：接口无多余方法；编排逻辑纯标准库。
- [ ] 3.2 实现结构化日志构建（`log/slog`，`text|json` 格式、级别过滤，每条含组件名字段）。完成标准：spec 场景"JSON 日志输出""日志级别过滤"可测。
- [ ] 3.3 实现健康/状态 HTTP server：`GET /healthz`（启动完成前与 shutdown 中返回 503，否则 200）、`GET /statusz`（`version`、`started_at`、`uptime_seconds`、`components[]{name,state}`、`cognition.configured`）。完成标准：spec 场景"healthz 存活检查""statusz 状态汇报"可测；响应不含机密明文。
- [ ] 3.4 实现信号处理与优雅停止：`SIGINT`/`SIGTERM` 触发逆序 `Stop`，`shutdown_timeout` 超时强制退出（非零码），第二次信号立即强杀。完成标准：spec 场景"SIGTERM 优雅退出""组件 Stop 阻塞触发超时"可测。
- [ ] 3.5 daemon 编排单测（用假组件）：启动顺序、逆序停止、启动失败回滚、Stop 超时、healthz 状态机。完成标准：`go test ./internal/daemon/...` 通过。

## 4. 组件占位与 main 装配

- [ ] 4.1 为 13 个控制面组件包（orchestrator、registry、recorder、crystallizer、interpreter、selfheal、batch、locator、cognition、transport、policy、vault、observability）各创建实现 `Component` 的空类型（`Start`/`Stop` 立即成功）。完成标准：每个占位包除 `Name/Start/Stop` 与构造函数外**无其他导出符号**（design.md 风险项的验收线）。
- [ ] 4.2 编写 `cmd/praxisd/main.go`：解析 flags → 加载配置 → 构建 logger → 按蓝图 01 §3 顺序注册 13 个占位组件 → 运行生命周期；启动完成输出 `daemon started`（含 version、listen address）。完成标准：`go build ./cmd/praxisd` 产出单二进制并可启动/Ctrl-C 退出。
- [ ] 4.3 提供 `praxis.config` 示例文件（含全部默认段与 `cognition`/`adapters`/`vault` 占位注释）。完成标准：用示例配置可启动。

## 5. 不变量守护验证（I-4/I-5/I-6）

- [ ] 5.1 **I-6 启动测试**：自动化测试——`cognition` 段为空/缺失且清空 LLM 相关环境变量时，daemon 正常启动，`/healthz` 返回 200，`/statusz` 中 `cognition.configured == false`。完成标准：测试纳入 `go test ./...`。
- [ ] 5.2 **I-4/I-6 依赖清单检查**：自动化检查 `go list -m all` 输出不含任何 LLM/模型厂商 SDK 模块（维护一个 denylist 前缀表），并确认 `go.mod` 不含浏览器驱动库（守 I-1 目录占位承诺）。完成标准：检查脚本/测试纳入 CI 可复跑。
- [ ] 5.3 **I-5 占位符测试**：自动化测试——配置含 `%vault:ecom.login%` 时，全部日志输出与 `/statusz` body 中仅出现占位符字符串、无解引用行为。完成标准：测试纳入 `go test ./...`。

## 6. Parallelization Plan

- [ ] 6.1 **主 agent 顺序完成（不可并发）**：任务 1.1–1.3（模块与目录基座）、3.1（`Component` 接口——共享契约，是全部占位组件与 M1/M4 变更的依赖）、4.2（main 装配，汇合点）。原因：同一 `go.mod`/接口文件的修改必须单一 owner，接口冻结前不得开工消费方。
- [ ] 6.2 **可 sub-agent 并发 · 组 A（config 切片）**：任务 2.1–2.4 整组委派一个 sub-agent。context inputs：`proposal.md`、`design.md`、`specs/config/spec.md`；允许编辑范围：仅 `internal/config/**`；预期产出：可编译包 + 通过的单测。前置门：1.2 完成。
- [ ] 6.3 **可 sub-agent 并发 · 组 B（daemon 切片）**：任务 3.2–3.5 委派一个 sub-agent。context inputs：`specs/daemon-runtime/spec.md`、`design.md`、3.1 冻结后的 `Component` 接口文件；允许编辑范围：仅 `internal/daemon/**`；预期产出：可编译包 + 通过的单测。前置门：3.1 完成。
- [ ] 6.4 **可 sub-agent 并发 · 组 C（占位组件）**：任务 4.1 的 13 个占位包可再拆给 sub-agent 批量生成。允许编辑范围：各自 `internal/<component>/**`，互不重叠；前置门：3.1 完成。
- [ ] 6.5 **可 sub-agent 并发 · 组 D（不变量验证）**：任务 5.1–5.3 委派一个 sub-agent 编写测试与检查脚本。允许编辑范围：`test/**` 与各包 `*_test.go`；前置门：4.2 完成。
- [ ] 6.6 **主 agent 汇总**：合并 A–D 产出后统一跑 `go build ./... && go vet ./... && go test ./...`，解决包间编译冲突；任何对 `Component` 接口或 config 结构的变更请求必须回到主 agent 决策，sub-agent 不得自行修改共享契约文件。

## 7. Architecture Verification

- [ ] 7.1 **接口最小面评审**：对照 design.md D1 与"复用优先"原则，确认 `Component` 仅三方法、daemon 编排未引入 DI/日志/健康检查框架、`go.mod` 依赖仅 `gopkg.in/yaml.v3` 一个第三方模块；超出即回到 design.md 补论证。可由 sub-agent 出报告、主 agent 裁决。
- [ ] 7.2 **目录结构一致性检查**：对照 AGENTS.md 仓库结构逐项核对目录与包名；`api/proto`、`drivers/`、`pkg/` 保持占位无实现（守 I-1 边界，契约属后续变更）。可由 sub-agent 并发执行。
- [ ] 7.3 **回滚验证**：确认本变更全部产物可通过 `git revert` 单次干净回滚（无对 `docs/`、`openspec/specs/` 现状的破坏性修改）。主 agent 执行。
- [ ] 7.4 **spec 场景覆盖核对**：逐条核对 `specs/daemon-runtime/spec.md` 与 `specs/config/spec.md` 的每个 scenario 均有对应自动化测试或明确的手工验证记录（尤其 I-5/I-6 场景）。可由 sub-agent 出覆盖矩阵、主 agent 验收。
