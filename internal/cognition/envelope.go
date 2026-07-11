// envelope.go 是 api/proto/cognition.proto 的 Go 镜像（信封侧）。
// 本文件属 M0 冻结契约面：字段增删须与 proto 同步修订并回到 change 流程。
package cognition

// RequestType 是认知请求的类别，与 proto RequestType 一一对应。
type RequestType string

const (
	RequestPlan              RequestType = "plan"
	RequestDecideStep        RequestType = "decide_step"
	RequestRelocate          RequestType = "relocate"
	RequestRepairSubflow     RequestType = "repair_subflow"
	RequestValidate          RequestType = "validate"
	RequestAssistCrystallize RequestType = "assist_crystallize"
)

// RequestCategory 划分 detached 路由的两类默认驱动（蓝图 10 §6）。
type RequestCategory string

const (
	CategoryHealer   RequestCategory = "healer"
	CategoryExplorer RequestCategory = "explorer"
)

// Category 报告该请求类型在 detached 模式下归属哪个默认驱动：
// healer 类（relocate/repair_subflow/validate）→ default_healer；
// explorer 类（plan/decide_step/assist_crystallize）→ default_explorer。
func (t RequestType) Category() RequestCategory {
	switch t {
	case RequestRelocate, RequestRepairSubflow, RequestValidate:
		return CategoryHealer
	default:
		return CategoryExplorer
	}
}

// ReturnSchema 声明期望的结构化返回类型；返回必须通过校验，
// 不做自由文本兜底（design 决策 2）。
type ReturnSchema string

const (
	SchemaSubTasks            ReturnSchema = "SubTasks"
	SchemaActionDecision      ReturnSchema = "ActionDecision"
	SchemaLocatorBundle       ReturnSchema = "LocatorBundle"
	SchemaActionGraphPatch    ReturnSchema = "ActionGraphPatch"
	SchemaVerdictWithReason   ReturnSchema = "VerdictWithReason"
	SchemaNamingAndAssertions ReturnSchema = "NamingAndAssertions"
)

// ExpectedSchema 返回请求类型对应的唯一合法 return_schema。
func (t RequestType) ExpectedSchema() ReturnSchema {
	switch t {
	case RequestPlan:
		return SchemaSubTasks
	case RequestDecideStep:
		return SchemaActionDecision
	case RequestRelocate:
		return SchemaLocatorBundle
	case RequestRepairSubflow:
		return SchemaActionGraphPatch
	case RequestValidate:
		return SchemaVerdictWithReason
	case RequestAssistCrystallize:
		return SchemaNamingAndAssertions
	default:
		return ""
	}
}

// StepRef 标识触发认知需求的技能步骤。
type StepRef struct {
	Idx    int
	Intent string
}

// OcrSpan 是 OCR 文本通道的一个片段；BBox 为 [x, y, w, h]。
type OcrSpan struct {
	Text string
	BBox [4]int
}

// Candidate 是定位候选（来自 AX 树的可交互元素）。
// BBox 为 [x, y, w, h]，与 OcrSpan.BBox 同一截图坐标系；nil 表示无坐标
// 信息（向后兼容：既有无 bbox 的 Candidate 仍合法）。
type Candidate struct {
	Ref  int
	Role string
	Name string
	BBox []int
}

// MultimodalContext 是多模态上下文：各通道可选、大对象经 artifact 引用
// 间接层；采集与打包由 multimodal-sensing capability 提供（internal/sensing）。
type MultimodalContext struct {
	// artifact://run_.../stepN.png 形式引用；空串表示无截图通道。
	ScreenshotArtifact string
	AXTree             string
	DOMExcerpt         string
	OCR                []OcrSpan
	Candidates         []Candidate
}

// Constraints 是预算与写权限护栏。AllowWriteActions 零值即 false，
// 与「写动作默认禁止」的契约要求一致。
type Constraints struct {
	BudgetTokens      int64
	AllowWriteActions bool
}

// 六种请求型操作的特定输入（proto oneof payload 的镜像）。

type PlanInput struct {
	Goal string
}

type DecideStepInput struct {
	Subtask string
}

type RelocateInput struct {
	StepIntent     string
	FailedLocators []Locator
}

type RepairSubflowInput struct {
	SubflowRef string
	Error      string
}

type ValidateInput struct {
	GoalOrStep string
}

type AssistCrystallizeInput struct {
	RawTraceArtifact string
}

// Envelope 是所有认知请求的唯一输入形态（design 决策 1）。
// 厂商差异（MCP threadId、HTTP header、CLI stdio 帧）全部封装在适配器内，
// 信封不含任何厂商私有字段。
type Envelope struct {
	RequestType   RequestType
	RunID         string
	SkillRef      string
	Step          *StepRef
	MultimodalCtx *MultimodalContext
	Constraints   Constraints
	ReturnSchema  ReturnSchema

	// payload：至多一个非 nil 且必须与 RequestType 一致（proto oneof 镜像）。
	Plan              *PlanInput
	DecideStep        *DecideStepInput
	Relocate          *RelocateInput
	RepairSubflow     *RepairSubflowInput
	Validate          *ValidateInput
	AssistCrystallize *AssistCrystallizeInput
}
