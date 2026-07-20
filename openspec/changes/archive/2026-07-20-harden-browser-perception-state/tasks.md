## 1. Gate 0 与共享契约冻结（主 Agent 串行）

- [x] 1.1 确认 `browser-transport-runtime-wiring` 已完成验证并归档；若仍占用 `cmd/praxisd`/transport seams，则停止本 change 的装配工作并记录阻断
- [x] 1.2 盘点 `BrowserNode` descriptor、现有 14 RPC、Snapshot/Extract/element ref wire fields 与所有 driver 消费方，形成向后兼容矩阵
- [x] 1.3 冻结 `PageState`、`snapshot_id/epoch`、channel status、blocker/conflict、candidate safety、extraction diagnostics/provenance 的 proto 字段、Go types、枚举未知值和 error codes
- [x] 1.4 更新 `api/proto/**` 并重新生成绑定；增加静态守卫证明 RPC 数仍为 14、无裸交互方法、消息不含机密字段
- [x] 1.5 增加新 client ↔ 旧 driver、旧 client ↔ 新 driver 的兼容契约测试，缺失 epoch/channel status 时必须标为 `unknown/degraded` 而非乐观成功

## 2. Driver 感知与抽取切片（可独立 sub-agent，限 `drivers/driver-cdp/driver_cdp/perception.py` 及其专属测试）

- [x] 2.1 实现 requested channels 的真实采集与逐通道状态，保证 URL/title/document identity/AX/DOM/screenshot 引用同一 snapshot/epoch
- [x] 2.2 实现采集期间 document replacement 检测、受限重试与 `snapshot_unstable`，禁止跨文档拼接成功快照
- [x] 2.3 提供 modal 层级、visibility、occlusion、viewport、disabled、challenge/login 与页面异常的通用原始信号，不加入站点业务决策或挑战绕过
- [x] 2.4 实现版本化受限 extraction DSL：object/list/scope/text/attribute/regex/basic types/required，禁止任意 JavaScript
- [x] 2.5 实现逐字段 provenance、partial/failed 状态与稳定 diagnostics，删除 schema 回显占位路径
- [x] 2.6 增加 driver 单元测试，覆盖列表作用域、attribute、类型转换、required missing、unsupported schema、DOM 缺失、导航竞态与零副作用拒绝

## 3. 确定性感知融合切片（可独立 sub-agent，限 `internal/sensing/**`）

- [x] 3.1 实现 snapshot 对齐与 channel completeness 校验，区分 not_requested/unsupported/timeout/error/unstable
- [x] 3.2 实现零 LLM blocker classifier，覆盖 login_required/captcha/challenge/global_modal/page_error/loading/conflict/unknown
- [x] 3.3 实现候选安全过滤和原因聚合，至少处理 viewport、bbox、visibility、occlusion、disabled、actionable role 与 modal 层级
- [x] 3.4 增加 hermetic fixtures，证明截图遮罩 + AX/DOM 背景冲突会 fail closed、抑制背景候选且相同输入输出字节级稳定
- [x] 3.5 增加脱敏与大小上限测试，证明凭据区域先遮罩、完整 DOM/截图不进入日志、规则路径 LLM 调用为 0

## 4. Orchestrator 与 inbound 投影（共享边界由主 Agent 集成）

- [x] 4.1 更新 `internal/orchestrator`，把 `modalities/channels` 真实传入 SnapshotRequest，并归一化 PageState、缺失通道和 blocker 升级
- [x] 4.2 更新 `extract` 编排与 recorder 输入，保存 schema、定位、snapshot 和 provenance，不保存页面机密明文
- [x] 4.3 更新 `internal/agenttools` 的 domain result，确保 blocked/unknown 时不返回可执行背景候选，且 `observe`/`extract` 明确 0 Token
- [x] 4.4 由主 Agent 在 `internal/mcpserver`/REST adapter 复用单一映射函数，返回统一 semantic code、details、run/session/snapshot 标识
- [x] 4.5 增加 MCP/REST golden tests，断言同一会话的 PageState、candidate refs、diagnostics、provenance 和错误信封语义等价

## 5. 分层验证与真实证据

- [x] 5.1 运行 BrowserNode fake 与 `driver-cdp` 同套 contract tests，禁止为真实 driver 放宽断言
- [x] 5.2 以受控 headful 真实 Chrome 页面验证非空 DOM、对齐 channels、modal 冲突、背景候选为 0、真实列表 extraction 与字段 provenance
- [x] 5.3 通过真实 daemon 分别经 MCP 与 REST 完成 open_session → navigate → observe → extract → close_session，记录 driver/Chrome/transport/endpoint 与清理证据
- [x] 5.4 以 env-gated、只读方式复现 1688 未授权页面；期望 `NEEDS_HUMAN(reason=login_required)`、跨模态状态一致、零输入副作用；外部站点不可用可记 external-unavailable，但结构缺失/错误候选/未升级不得记 skip
- [x] 5.5 将现场结果和 hash 交接给既有 `live-site-e2e-acceptance`，明确 fake、受控 real Chrome 与 real-site 三个证据层级，不在本 change 新建第二套验收 capability
- [x] 5.6 运行 `go test ./...`、`go build ./...`、相关 `driver-cdp` 测试、`openspec validate --all --strict` 与 `git diff --check`
- [x] 5.7 审核 I-1/I-4/I-5/I-6：14 RPC/驱动可替换、感知抽取 0 Token、无机密落痕、无内置 Agent；记录回滚到 degraded 模式的验证结果

## 6. Parallelization Plan

- [x] 6.1 Wave 0 只由主 Agent 修改 proto、共享 Go types、枚举和 contract tests；冻结前不分派实现
- [x] 6.2 Wave 1 可并行分派 driver perception（2.x）与 sensing（3.x），两个 sub-agent 不得修改同一文件或共享契约
- [x] 6.3 Wave 2 的 orchestrator/agenttools 可按目录分派，但 `mcpserver`/REST 共用映射与共享类型合并由主 Agent逐 hunk完成
- [x] 6.4 Wave 3 的真实 Chrome、daemon 与真实站点测试串行独占运行，完成后清理 Chrome、driver、UDS、端口、profile 与临时证据目录
