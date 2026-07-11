// returns.go 是 api/proto/cognition.proto 的 Go 镜像（返回侧）：
// 六种结构化返回类型 + AgentCaps。属 M0 冻结契约面。
package cognition

// Locator 是一个定位器候选。
type Locator struct {
	// 策略标识（css | xpath | aria | text | ...），细化归 locator capability。
	Strategy   string
	Value      string
	Confidence float64
}

// SubTask 是 Plan 拆解出的一个子任务。
type SubTask struct {
	ID   string
	Goal string
}

// SubTasks 是 Plan 的返回。
type SubTasks struct {
	Items []SubTask
}

// Action 是一个动作建议。IsWriteAction 标记业务写动作（下单/支付/提交等），
// 由适配器归一化层标注；allow_write_actions=false 时被护栏拦截。
type Action struct {
	Kind          string
	TargetRef     string
	Value         string
	IsWriteAction bool
}

// ActionDecision 是 DecideStep 的返回。
type ActionDecision struct {
	Action    Action
	Rationale string
}

// LocatorBundle 是 Relocate 的返回。
type LocatorBundle struct {
	Locators []Locator
}

// PatchOp 是动作图的一个修补操作；Op 取值 replace | insert | delete。
type PatchOp struct {
	Op      string
	StepIdx int
	Action  Action
}

// ActionGraphPatch 是 RepairSubflow 的返回。
type ActionGraphPatch struct {
	Ops []PatchOp
}

// VerdictWithReason 是 Validate 的返回。
type VerdictWithReason struct {
	Pass   bool
	Reason string
}

// Assertion 是结晶辅助建议的一条断言。
type Assertion struct {
	Kind   string
	Target string
	Expect string
}

// NamingAndAssertions 是 AssistCrystallize 的返回。
type NamingAndAssertions struct {
	SkillName      string
	ParameterNames []string
	Assertions     []Assertion
}

// AgentCaps 是适配器的能力声明；路由器据此裁剪信封（design 决策 4）。
// LongContext 先以布尔冻结，数值化可作兼容字段追加（design 开放问题）。
type AgentCaps struct {
	Vision           bool
	ToolUse          bool
	LongContext      bool
	StructuredOutput bool
}
