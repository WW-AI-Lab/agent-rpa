## 1. 工具链与骨架

- [x] 1.1 引入 gRPC/protobuf 工具链（`buf` 或 `protoc` + `protoc-gen-go`/`protoc-gen-go-grpc`），锁定版本；配置生成脚本，产物落 `api/proto/`。完成标准：`make proto`（或等价命令）可复跑生成，CI 可用。
- [x] 1.2 在 `api/proto/browsernode.proto` 建立 package/option 骨架（go_package 指向 `api/proto`）。完成标准：空服务可编译生成 Go stub。

## 2. 资源模型消息定义（对应 spec：Profile→Session→Page）

- [x] 2.1 定义 `IdentitySpec`（`profile`、`seed`）、`Tier` 枚举（`T0`/`T1`/`T2`/`T3`）、`ProxySpec`。完成标准：枚举覆盖四档，与蓝图 04 §1 一致。
- [x] 2.2 定义 `SessionHandle`、`PageRef`、`ElementRef` 为不透明句柄消息。完成标准：会话内方法均以 `SessionHandle`（页面相关方法附 `PageRef`）为入参。
- [x] 2.3 定义 `LocatorBundle`（多模态候选，按韧性排序骨架）与 `Caps`（能力声明：JS 执行、支持 Tier 列表、多模态各通道、Fetch）。完成标准：可支撑 `Resolve` 与 `Capabilities`。

## 3. BrowserNode 服务方法定义（对应 spec：服务契约/拟人原语/机密/多模态/Fetch/生命周期）

- [x] 3.1 定义 `Capabilities`、`LaunchSession`、`Navigate`（带 `waitPolicy`）、`CloseSession`、`SelfCheck`（返回 `CoherenceReport`）、`SaveState`。完成标准：方法齐全且带明确 request/response 消息。
- [x] 3.2 定义 `Snapshot` 返回对齐多模态包（AX-tree+截图必含，DOM/OCR/坐标/网络可选，携带元素↔包围盒映射）与 `Resolve(LocatorBundle) -> ElementRef`。完成标准：满足 spec「Snapshot 多模态对齐」「Resolve 定位器束」scenario。
- [x] 3.3 定义拟人原语 `HumanClick`/`HumanType`/`HumanScroll`，仅接受 `ElementRef` + 可选 `BehaviorParams`。完成标准：契约中**不存在** `Click`/`Type`/`Scroll`，且无任何字段承载轨迹点数组/时序数组（守 I-2）。
- [x] 3.4 为 `HumanType` 及其它敏感文本方法定义 `oneof { text | secretRef }`。完成标准：使用 `secretRef` 时消息只含引用（守 I-5）。
- [x] 3.5 定义 `Extract(schema) -> StructuredData`、`Assert(Assertion) -> bool`、`Fetch(request) -> Response`（契约语义注明经浏览器自身发出）。完成标准：14 个方法与蓝图 04 §4 严格一致，不增不减。

## 4. 契约测试骨架与 fake 驱动（对应 spec：契约测试保证驱动可替换）

- [x] 4.1 实现最小 in-memory fake 驱动，仅实现 `BrowserNode` 契约、不属任何隐身档位、仅编译进测试目标。完成标准：可作为契约测试被测对象启动。
- [x] 4.2 编写实现无关的契约测试套件（对被测驱动句柄编程，不硬编码 fake）。完成标准：替换被测驱动即可复用，无需改套件（守 I-1，满足「契约测试可复用于任意实现」scenario）。
- [x] 4.3 契约测试用例：拟人原语可调用（不含 `BehaviorParams` 也合法）、`Capabilities` 协商（T0 声明不支持 JS）、`Snapshot` 多模态对齐（ref 与截图同源）。完成标准：对应 spec scenario 全绿。
- [x] 4.4 契约测试用例：`secretRef` 路径下对会话做序列化捕获（request/response + 日志），断言无明文凭据。完成标准：满足 spec「明文不出现在边界」scenario（守 I-5）。

## 5. Parallelization Plan

- [x] 5.1 主 agent 顺序 owner：任务组 1（工具链）→ 2（资源模型消息）→ 3（服务方法）必须顺序完成，因为均修改同一文件 `api/proto/browsernode.proto`，属共享契约，禁止并发编辑以免冲突。
- [x] 5.2 契约冻结后可并发：委派 sub-agent A 编写契约测试套件（任务 4.2/4.3），context inputs=`proposal.md`+`design.md`+`specs/browsernode-contract/spec.md`+已生成 stub；允许读全仓、仅编辑 `api/proto/` 下测试文件；预期产出=实现无关测试套件；主 agent 汇总校验其不硬编码 fake。
- [x] 5.3 并发：委派 sub-agent B 实现 in-memory fake 驱动（任务 4.1），编辑范围限于测试驱动文件；与 sub-agent A 的冲突边界=测试套件依赖 fake 的公共句柄接口，须由主 agent 先定好该接口再放行两者并发。
- [x] 5.4 主 agent 汇总：合并 A/B 产出后统一跑契约测试（任务 4.4 的 secretMask 断言由主 agent 亲自校验，涉及 I-5 安全约束不下放）。

## 6. Architecture Verification

- [x] 6.1 I-1 验证（可替换性）：契约测试套件对 in-memory fake 驱动全绿，并留出对未来真实驱动复用的接入点；CI 中该套件为必过项。派生自 design D5。（接入点=`api/proto/contracttest.NewHarness` seam；`drivers/fake/contract_test.go` 一行接入即复用套件；套件随 `go test ./...`/`make test` 执行，为标准必过项。仓库当前无 CI workflow，故不新建——由后续基础设施 change 统一引入。）
- [x] 6.2 I-2 验证（无时序）：静态检查 `browsernode.proto`，断言不存在 `Click`/`Type`/`Scroll` 方法、无轨迹/时序字段；`BehaviorParams` 为 optional。可由 sub-agent 以脚本/grep 校验并回报证据。派生自 design D2/D4。（`test/invariants/browsernode_contract_test.go`：`TestBrowserNodeNoBareInteractionMethods`/`TestBrowserNodeNoTrajectoryFields`/`TestBehaviorParamsFieldsAreOptional` 全绿。）
- [x] 6.3 I-5 验证（机密不过边界）：契约测试的序列化捕获断言无明文；此项由主 agent 亲自复核。派生自 design D3。（主 agent 亲自编写 `SecretRef_NoPlaintextOnBoundary`：对 `HumanTypeRequest`/`HumanTypeResponse`/`SaveStateResponse` 做 protobuf 线路序列化并断言无明文哨兵、request 仅含引用占位。）
- [x] 6.4 蓝图一致性 lint：核对服务方法集恰为蓝图 04 §4 列出的 14 个方法（不增不减），并核对 `Tier` 覆盖 T0–T3。可由 sub-agent 比对并回报差异。派生自 design D1。（`TestBrowserNodeMethodSetMatchesBlueprint` 断言方法集恰为 14 个；`TestTierCoversT0ToT3` 断言四档齐全。）
- [x] 6.5 回滚验证：确认删除 `api/proto/browsernode.proto` 及生成物与契约测试后仓库仍可编译（无下游消费者），记录回滚步骤有效。派生自 design Migration Plan。（`go build ./cmd/... ./internal/...` 独立通过，证明既有代码零依赖契约；契约消费者仅本 change 新增物 `api/proto/{browsernode.pb.go,contracttest}`+`drivers/fake`。回滚步骤：删除上述文件、还原 `Makefile` proto 段、`go.mod` 移除 grpc/protobuf 并 `go mod tidy`、还原 `dependency_denylist_test.go` 白名单与 `test/invariants/browsernode_contract_test.go`。）
