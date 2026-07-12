// errors.go 定义映射、归一化与计划构造的结构化错误（任务 1.1，
// spec「非法与未知取值处理」「回沉与变更计划构造」）。
// 全部实现 error 接口且携带机器可读字段：调用方（self-heal / multimodal）
// 按类型分支处理并可将字段写入审计，而非解析错误字符串。
package locator

import (
	"fmt"

	"github.com/WW-AI-Lab/Agent-RPA/pkg/skillpkg"
)

// UnknownKindError 表示 skillpkg 侧输入携带规范集合之外的 kind。
type UnknownKindError struct {
	Kind skillpkg.LocatorKind
}

func (e *UnknownKindError) Error() string {
	return fmt.Sprintf("locator: unknown locator kind %q", e.Kind)
}

// InvalidModalityError 表示 proto 侧 LOCATOR_MODALITY_UNSPECIFIED 或越界枚举值。
type InvalidModalityError struct {
	Modality int32
}

func (e *InvalidModalityError) Error() string {
	return fmt.Sprintf("locator: invalid proto LocatorModality %d", e.Modality)
}

// ConfidenceError 表示 rank/confidence 为 NaN 或负值（>1 按 spec 截断，不报错）。
type ConfidenceError struct {
	Confidence float64
	Reason     string
}

func (e *ConfidenceError) Error() string {
	return fmt.Sprintf("locator: invalid confidence %v: %s", e.Confidence, e.Reason)
}

// PrefixConflictError 表示 ax 定位器的 value 以规范前缀 "text=" 开头，
// 正向映射后将与 text kind 混淆（design D2 风险项，映射层拒绝入 proto 边界）。
type PrefixConflictError struct {
	Value string
}

func (e *PrefixConflictError) Error() string {
	return fmt.Sprintf("locator: ax locator value %q conflicts with the reserved %q prefix", e.Value, textValuePrefix)
}

// ScopeNotResolvedError 表示定位器带未消解的 scope 进入映射。
// spec：scope 是回放期相对容器绑定语义，MUST 由调用方在映射前消解；
// 映射层不承载也不静默丢弃（丢弃会让语义无声丢失）。
type ScopeNotResolvedError struct {
	Kind  skillpkg.LocatorKind
	Value string
	Scope string
}

func (e *ScopeNotResolvedError) Error() string {
	return fmt.Sprintf("locator: locator (%s, %q) carries unresolved scope %q; caller must resolve scope before mapping", e.Kind, e.Value, e.Scope)
}

// RejectedCandidate 记录归一化中被剔除的一个候选（含原始值与位置，可审计）。
type RejectedCandidate struct {
	Index    int    // 候选在输入束中的位置
	Strategy string // 原始 strategy 值（未归一）
	Value    string
	Reason   string
}

// NormalizeReport 是一次候选束归一化的结构化报告。
type NormalizeReport struct {
	Rejected []RejectedCandidate
}

// EmptyBundleError 表示一束候选归一化后为空（全部非法）。
// 携带完整报告：调用方不得误以为归一成功（spec scenario）。
type EmptyBundleError struct {
	Report NormalizeReport
}

func (e *EmptyBundleError) Error() string {
	return fmt.Sprintf("locator: all %d candidates rejected during normalization", len(e.Report.Rejected))
}

// PlanRejectedError 表示计划构造违反技能包约束被拒绝
// （spec「回沉与变更计划构造」：构造期即校验，违反 MUST 拒绝）。
type PlanRejectedError struct {
	SkillRef   string
	NodeID     string
	Constraint string // 被违反的约束，如 "interactive node requires >=2 distinct locator kinds"
	Detail     string
}

func (e *PlanRejectedError) Error() string {
	return fmt.Sprintf("locator: plan rejected for %s node %s: %s (%s)", e.SkillRef, e.NodeID, e.Constraint, e.Detail)
}
