// batch.go 冻结 internal/batch 的核心共享类型（batch-parameter-template
// tasks 1.1，design D1/D3）：行/批次实体、行状态枚举、保留列常量。
// 本文件与 ports.go/errors.go/columns.go 构成四个并发切片（模板生成/导入
// 校验/簿记调度/汇聚导出）的共同契约——切片只依赖不修改，需改先回主
// agent 决策（tasks 7.2）。
//
// 架构边界（design「Boundaries and Ownership」，I-1/I-4/I-5/I-6）：
//   - 本包零 LLM/Cognition 依赖：模板生成、导入校验、调度衔接、汇聚导出
//     全程确定性本地计算；对队列/Run/heal 的调用点仅经 ports.go 注入接口；
//   - 本包不直连 replay-interpreter 与任何驱动库（回放经编排链路）；
//   - 机密只以 %vault:...% 占位或 _identity 身份别名形态经过，零解引用。
package batch

import "time"

// RowStatus 是 BATCH_ROW 行状态枚举（spec「批次簿记与断点续跑」）。
// 行状态的真理源是 BATCH_ROW 簿记——队列重入队/Run 重试不改变已终态行。
type RowStatus string

const (
	RowPending RowStatus = "pending"
	RowRunning RowStatus = "running"
	RowSuccess RowStatus = "success"
	RowFailed  RowStatus = "failed"
	RowSkipped RowStatus = "skipped"
)

// Terminal 报告行状态是否为终态：终态行断点续跑不重复执行。
func (s RowStatus) Terminal() bool {
	return s == RowSuccess || s == RowFailed || s == RowSkipped
}

// Valid 报告行状态是否为合法取值。
func (s RowStatus) Valid() bool {
	return s == RowPending || s == RowRunning || s.Terminal()
}

// 保留列常量（spec「结果汇聚统一 schema」「机密不进模板」）：以 `_` 前缀
// 与 output_schema/io.inputs 字段隔离。_identity 是输入侧身份别名列（I-5），
// 其余为汇聚侧保留列。
const (
	ColRowID    = "_row_id"
	ColStatus   = "_status"
	ColHeal     = "_heal"
	ColError    = "_error"
	ColRunID    = "_run_id"
	ColDuration = "_duration"
	ColIdentity = "_identity"
)

// ReservedColumns 是全部保留列集合（导入侧未知列判定消费：保留列不算未知列）。
var ReservedColumns = map[string]bool{
	ColRowID: true, ColStatus: true, ColHeal: true, ColError: true,
	ColRunID: true, ColDuration: true, ColIdentity: true,
}

// BatchStatus 是 BATCH 批次状态。批次级语义（dry-run 停批/硬风控暂停）
// 只存在于批次视角（design D2 判别式），队列与 Run 都不承载。
type BatchStatus string

const (
	// BatchCreated 已创建（导入校验通过、行已落簿记，未开始下发）。
	BatchCreated BatchStatus = "created"
	// BatchDryRun dry-run 阶段（前 N 行下发验证中）。
	BatchDryRun BatchStatus = "dry_run"
	// BatchRunning 全量下发执行中。
	BatchRunning BatchStatus = "running"
	// BatchPaused 整批暂停（硬风控升级人工，处置后可恢复）。
	BatchPaused BatchStatus = "paused"
	// BatchStopped dry-run 失败停批（等待用户处置，不自动放量）。
	BatchStopped BatchStatus = "stopped"
	// BatchCompleted 全部行到达终态。
	BatchCompleted BatchStatus = "completed"
)

// Row 是 BATCH_ROW 实体（design D3）：一个导入数据行的批次视角记录。
// Inputs 承载机密时只允许 %vault:...% 占位；身份只以别名出现（I-5）。
type Row struct {
	// RowID 是行标识：导入时按数据行序（1 起）分配的十进制字符串，
	// 增量重传按此对齐合并。
	RowID string
	// Line 是源文件行号（含表头与注释行的物理行号，错误报告定位用）。
	Line int
	// Inputs 是规范化后的绑定值（类型转换/默认填充完成）。
	Inputs map[string]any
	// Outputs 是成功行按 output_schema 的产出。Run 记录不承载 outputs
	//（run-model 冻结语义：只在内存传递），批次汇聚需要行产出，故由
	// 回执落入簿记；出口一律脱敏（I-5）。
	Outputs map[string]any
	// Identity 是 _identity 列的身份别名（可空；别名即 Vault key 最小语义）。
	Identity string
	// BusinessKey 是业务键列组合值（未指定业务键时为空，不隐式去重）。
	BusinessKey string
	Status      RowStatus
	// RunID 关联该行最近一次 Run（执行前为空）。
	RunID string
	// Version 是该行 Run 实际解析使用的技能版本（混版本批次审计可见）。
	Version string
	// Reason 是失败/跳过的结构化原因（成功行为空）。
	Reason string
	// Duration 是行执行耗时（汇聚 _duration 列来源）。
	Duration time.Duration
}

// Batch 是 BATCH 实体（design D3）：批次元数据与批量流控声明。
type Batch struct {
	BatchID  string
	SkillRef string
	// Fingerprint 是导入时锚定的列 schema 指纹（漂移防御校验消费）。
	Fingerprint string
	Status      BatchStatus
	// DryRunRows 是 dry-run 声明行数（0 = 不做 dry-run；缺省保守常量见
	// DefaultDryRunRows）。
	DryRunRows int
	// KeyColumns 是业务键列组合声明（空 = 未指定，不去重）。
	KeyColumns []string
	// Identities 是批次声明的并行身份池（profile 名；空 = 单默认身份）。
	// 实际并发仍受 policy 权威约束取较严者（spec「身份分片与速率护栏复用」）。
	Identities []string
	// HealBudgetTokens 是批次级自愈 Token 总预算（0 = 取包内保守缺省，
	// 见 budget 切片；R12 硬上限）。
	HealBudgetTokens int64
	CreatedAt        time.Time
}

// DefaultDryRunRows 是 dry-run 缺省行数（design Open Questions 初值 3，
// 蓝图 11 §3「先跑 1–3 行」保守取值）。
const DefaultDryRunRows = 3
