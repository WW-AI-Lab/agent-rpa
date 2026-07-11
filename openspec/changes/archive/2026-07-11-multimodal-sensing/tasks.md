## 1. 契约演进（主 agent 顺序，作为所有切片的共享前置）

- [x] 1.1 `api/proto/browsernode.proto`：给 `SnapshotRequest` 追加 `channels`（通道枚举集合，未设置=既有语义）与 `ocr_regions`（`repeated BoundingBox`）可选字段；上下文输入：specs/browsernode-contract「Snapshot 产出对齐的多模态包」（MODIFIED）、design D2；完成标准：proto 编译通过、既有字段编号不变、M0 契约测试不修改仍通过（向后兼容验证）。
- [x] 1.2 `api/proto/browsernode.proto`：细化 `NetworkSignal`——冻结 `kind` 取值集合注释，追加 `phase`/`method`/`status`/`request_id`/`timestamp_ms` 字段，注释声明不携带 body/凭据 header（I-5）；上下文输入：specs/browsernode-contract「NetworkSignal 网络信号细化」（ADDED）；完成标准：proto 编译通过，旧消息（仅 url/kind）反序列化仍合法。
- [x] 1.3 `api/proto/cognition.proto` 与 `internal/cognition` Go 手写镜像：给 `Candidate` 追加可选 `bbox` 字段（`[x,y,w,h]`，与 `OcrSpan.bbox` 同坐标系），MultimodalContext 注释更新为"由 multimodal-sensing 提供采集与打包"；上下文输入：specs/cognition-port delta、design D7；完成标准：`go build ./internal/cognition/...` 通过，cognition contracttest 套件不修改仍通过（旧 Candidate 无 bbox 仍合法）。
- [x] 1.4 建 `internal/sensing/` 包骨架：定义公开接口面——感知请求（通道声明/OCR 区域/缓存键输入）→ 对齐快照，目标特征 + 快照 → 候选置信排序，快照 → `MultimodalContext`；上下文输入：design「Boundaries and Ownership」；完成标准：`go build ./internal/sensing/...` 通过，接口不 import 任何驱动库与 LLM 包。

## 2. 采集编排与缓存（依赖 1.1/1.4，可并发切片 A）

- [x] 2.1 实现分级采集编排：默认轻通道（AX+DOM）构造 `SnapshotRequest`；重通道（截图/OCR）仅按调用方显式声明加入；OCR 通道必须伴随 `ocr_regions`，禁止整页 OCR；对应 spec「分级采集编排」；完成标准：三个 scenario 单测通过（默认轻通道 / 自愈按需重通道 / OCR 局部化）。
- [x] 2.2 实现驱动 Caps 协商与降级：所需通道与 `Caps.multimodal_*` 取交集，缺通道降级采集并在结果标注缺失，不整体失败；对应 spec「驱动能力协商与降级」；完成标准：`multimodal_ocr=false` 降级 scenario 单测通过。
- [x] 2.3 实现快照对齐性校验：DPR 一致、可交互 `AxNode` 均携带 `ElementRef` 与包围盒、包围盒不超出截图坐标范围；不通过则有限重采（上限后返回结构化错误）；对应 spec「快照对齐性校验」、design 风险 1；完成标准：通过/拒收重采 两个 scenario 单测通过。
- [x] 2.4 实现快照缓存与失效：缓存键 = URL 模式 + 关键容器 AX 子树 hash（与蓝图 02 §7 一致），容器外变化命中、容器内变化失效，并发安全 + TTL + 会话隔离；对应 spec「快照缓存与失效」；完成标准：命中/失效 scenario 单测 + 并发读写测试通过。

## 3. 打包器与 artifact 存储（依赖 1.3/1.4，可并发切片 B）

- [x] 3.1 实现截图 artifact 最小本地存储：写入返回 `artifact://run_<id>/step<N>.png` URI、URI 可解析回读、落盘前凭据区域遮罩（AX password 类角色 + `%vault%` 引用步骤双信号定位遮罩区域）；对应 spec「截图 artifact 最小本地存储」、design D5；完成标准：写读往返 + 遮罩落盘 scenario 单测通过。
- [x] 3.2 实现认知上下文打包器：`MultimodalSnapshot` → `cognition.MultimodalContext`——截图落 artifact 引用不内联、`ax_tree`/`dom_excerpt` 经 `internal/cognition` Sanitizer 脱敏、OCR 转 `OcrSpan`、候选提取携带 `bbox`；打包器不发起任何认知调用（design D6）；对应 spec「认知上下文打包」；完成标准：artifact 引用 + 脱敏 scenario 单测通过，打包器无 cognition Router/Port 调用点。
- [x] 3.3 实现 AgentCaps 裁剪：`vision=false` 时不携带 `screenshot_artifact`，改发 AX+OCR 文本+坐标（candidates/ocr bbox）文本化上下文；对应 spec「认知上下文打包」无视觉 scenario；完成标准：裁剪 scenario 单测通过。

## 4. 融合重定位原语（依赖 1.4，可并发切片 C）

- [x] 4.1 实现目标特征模型与各模态匹配器：AX role/name 匹配（精确/规范化/编辑距离阈值）、OCR 文本邻近（空间距离 + 文本匹配）、相对容器包围盒锚点偏差、稳定 DOM 属性一致性；上下文输入：spec「确定性多模态融合重定位原语」、design D4；完成标准：各匹配器纯函数单测通过。
- [x] 4.2 实现交叉印证打分与稳定排序：常量权重加权、多模态一致提升置信、冲突降置信并标注、并列按 `ElementRef` 升序稳定排序；无 LLM、无随机、无时间源；完成标准：高置信/冲突标注/同输入同输出 三个 scenario 单测通过（含双跑逐字节比对）。
- [x] 4.3 定义融合原语对 self-heal L1 的消费接口（输入：失败步的既有定位特征 + 新快照；输出：候选排序 + 冲突标注 + 置信值），文档化 L1 判定阈值由 `self-heal-tiered` 拥有；完成标准：接口冻结并有 godoc 说明消费契约。

## 5. 复杂页采集支撑与驱动侧实施（gate：依赖 M1 `transport-driver-cdp-t2` 的 Snapshot 实现完成——已于 2026-07-11 归档满足）

- [x] 5.1 【跨 change gate】确认 `transport-driver-cdp-t2` 的 `Snapshot` 驱动实现已落地——**该 change 已于 2026-07-11 实现并归档（基础 Snapshot：AX+截图同刻同 DPR 对齐已可用），gate 已满足**；本节 5.2/5.3 为其上的增量扩展（通道选择 / OCR 局部化 / DOM 展平 / NetworkSignal 细化），实施前复核 `drivers/driver-cdp/driver_cdp/perception.py` 现状。
- [x] 5.2 驱动侧实现通道选择与采集：按 `SnapshotRequest.channels` 采集，AX-tree 恒必含；`dom_summary` 展平穿透 shadow DOM 并标注宿主边界、iframe 边界与 frame 归属链显式标注（受限 iframe 标注不可达）；单次稳定窗口内完成各通道保证对齐；对应 spec「复杂页面采集支撑」+ browsernode delta；完成标准：真实 Chrome 集成测试（shadow/iframe 构造页）通过。
- [x] 5.3 驱动侧实现局部 OCR 与网络信号：OCR 引擎（默认 RapidOCR，design D3）仅对 `ocr_regions` 执行并返回 `OcrText{text,box}`；`Caps.multimodal_ocr` 如实声明；`NetworkSignal` 按细化字段上报（phase/status/request_id/timestamp_ms），不含 body/凭据 header；完成标准：canvas 构造页 OCR 集成测试 + 网络信号加载判定测试通过。
- [x] 5.4 扩展 M0 in-memory fake 驱动与契约测试：fake 支持通道选择/ocr_regions/NetworkSignal 细化语义，契约测试新增"未设置 channels 保持既有语义"、"轻通道无截图"、"OCR 仅限区域"用例；完成标准：契约测试对 fake 全绿，且未来对 driver-cdp 可不修改复用（守 I-1 可替换性）；本任务不依赖 5.1 gate，可先行。

## 6. Parallelization Plan

- [x] 6.1 主 agent 顺序完成第 1 节（契约演进 + 包骨架），因 proto 与 `internal/sensing` 接口面是所有切片的共享契约，是并发前置 gate；不并发。
- [x] 6.2 gate 通过后并发派发三个独立切片：sub-agent A = 第 2 节（采集编排/缓存）、sub-agent B = 第 3 节（打包器/artifact）、sub-agent C = 第 4 节（融合原语）；共享上下文文件：proposal.md、design.md、specs/ 三个 spec 文件、`api/proto/browsernode.proto`、`api/proto/cognition.proto`；允许编辑范围：A 限 `internal/sensing/orchestrate*`/`cache*`，B 限 `internal/sensing/pack*`/`artifact*`，C 限 `internal/sensing/fuse*`，均禁止改第 1 节冻结的接口与 proto；预期产出：实现 + 对应 scenario 单测；主 agent 汇总方式：合并后统一 `go build ./... && go test ./internal/sensing/...` 解决冲突。
- [x] 6.3 第 5 节驱动侧任务受跨 change gate 约束（5.1 依赖 M1 `transport-driver-cdp-t2` 实现完成），由主 agent 在 gate 满足后顺序实施（Python 驱动与 Go 控制面跨语言联调不并发）；5.4（fake 驱动与契约测试扩展）不受 gate 约束，可与第 2–4 节并发，指派 sub-agent D。
- [x] 6.4 测试矩阵设计（不变量守护用例枚举：I-1 静态校验、I-4 融合零 LLM/双跑确定性、I-5 脱敏与遮罩否定用例、I-6 无 Agent 可用、回放零多模态开销）可由 sub-agent 先行起草，主 agent 审核后纳入第 7 节执行。

## 7. Architecture Verification

- [x] 7.1 不变量 I-1 静态校验：lint/static check 断言 `internal/sensing/**` 不 import 任何具体驱动库（patchright/CDP 客户端等）与 `drivers/` 代码，仅经 `BrowserNode` 生成 stub 采集；可由 sub-agent 并发实现。
- [x] 7.2 不变量 I-4 守护测试：融合重定位原语调用全程零 LLM/Cognition Port 调用（静态：`internal/sensing` 融合路径不 import cognition Router；运行时：融合调用 token 计量为 0）；同输入双跑输出逐字节一致（确定性）。
- [x] 7.3 不变量 I-5 守护测试：打包产物否定用例——含密码输入框与 `%vault%` 引用的构造快照经打包后，`ax_tree`/`dom_excerpt`/`ocr` 无明文、artifact 落盘文件凭据区域已遮罩、`NetworkSignal` 序列化中无 body/凭据 header。
- [x] 7.4 不变量 I-6 守护测试：`cognition.adapters` 为空、无任何 LLM 密钥环境下，采集编排/对齐校验/缓存/融合原语全部照常工作（对应 spec「无 Agent 时采集与融合仍可用」）。
- [x] 7.5 回放零多模态开销守护测试：一次全命中、全断言通过的确定性回放中，sensing 编排器与融合原语调用次数为 0、无截图/OCR 产生（对应 spec「回放正常路径零多模态开销」，与 `replay-interpreter` 的 token_cost=0 断言并行成立）。
- [x] 7.6 契约兼容性验证：M0 browsernode/cognition 契约测试不修改全绿（向后兼容）；proto 演进 lint（字段编号不复用、仅追加）；旧消息（仅 url/kind 的 NetworkSignal、无 bbox 的 Candidate）反序列化合法。
- [x] 7.7 集成验证（对齐 SC11 采集侧，gate 同 5.1）：真实 driver-cdp 上对 canvas/shadow DOM/iframe 构造页各完成一次分级采集→对齐校验→打包，产物含正确的边界标注、区域 OCR 与候选 bbox。
- [x] 7.8 回滚验证：确认移除 `internal/sensing/` 后 `go build ./...` 仍通过（下游未实施前无消费方）、proto 追加字段停止填充不影响旧调用方、artifact 本地文件可直接删除无持久化副作用（对应 design Migration Plan）。
