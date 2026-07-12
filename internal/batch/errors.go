// errors.go 冻结 internal/batch 的结构化错误类型（tasks 1.1）。错误面是
// 四个切片与 M5 工具面的共同契约：拒绝生成/模板过期/未知列/行级校验错误
// 全部结构化承载，调用方按类型分派，不解析错误文案。
package batch

import (
	"errors"
	"fmt"
	"strings"
)

// 哨兵错误：调用方按类别决定重试/回退，不感知存储引擎细节。
var (
	ErrBatchNotFound   = errors.New("batch: batch not found")
	ErrRowNotFound     = errors.New("batch: row not found")
	ErrListUnavailable = errors.New("batch: list capability unavailable")
)

// MaxRowErrors 是单次导入聚合行错误的上限（design Risks：错误报告膨胀）；
// 超限截断并提示分批导入。
const MaxRowErrors = 1000

// NotPublishedError 表示技能无可执行的 published 版本，模板生成/导入被拒绝
// （spec「模板列派生」：技能不存在、无 published 或仅 deprecated）。
type NotPublishedError struct {
	SkillRef string
	// Statuses 是该技能现存全部版本的状态集合（空 = 技能不存在）。
	Statuses []string
}

func (e *NotPublishedError) Error() string {
	if len(e.Statuses) == 0 {
		return fmt.Sprintf("batch: 技能 %s 不存在，无法生成/导入参数模板", e.SkillRef)
	}
	return fmt.Sprintf("batch: 技能 %s 无 published 版本（现有状态: %s），拒绝生成/导入参数模板",
		e.SkillRef, strings.Join(e.Statuses, ", "))
}

// DriftError 是结构化"模板过期"错误（spec「导入解析与模板漂移检测」，
// design D6）：模板列集合/指纹与当前 published 版本 io.inputs 不兼容时
// 指明差异，绝不以旧列语义静默执行。
type DriftError struct {
	SkillRef string
	// MissingRequired 是当前 io 要求而模板缺失的必填列。
	MissingRequired []string
	// TypeChanged 是同名列类型变化描述（"col: old -> new"）。
	TypeChanged []string
	// ConstraintChanged 是同名列枚举/范围约束变化的列名。
	ConstraintChanged []string
	// Removed 是模板存在但当前 io 已不声明的输入列。
	Removed []string
}

func (e *DriftError) Error() string {
	var parts []string
	if len(e.MissingRequired) > 0 {
		parts = append(parts, "缺失必填列: "+strings.Join(e.MissingRequired, ", "))
	}
	if len(e.TypeChanged) > 0 {
		parts = append(parts, "列类型已变化: "+strings.Join(e.TypeChanged, ", "))
	}
	if len(e.ConstraintChanged) > 0 {
		parts = append(parts, "列约束已变化: "+strings.Join(e.ConstraintChanged, ", "))
	}
	if len(e.Removed) > 0 {
		parts = append(parts, "列已从技能移除: "+strings.Join(e.Removed, ", "))
	}
	return fmt.Sprintf("batch: 模板过期（技能 %s 的 io.inputs 已不兼容，请重新生成模板）：%s",
		e.SkillRef, strings.Join(parts, "；"))
}

// Empty 报告是否无任何差异（无差异 = 兼容，不应作为错误返回）。
func (e *DriftError) Empty() bool {
	return len(e.MissingRequired) == 0 && len(e.TypeChanged) == 0 &&
		len(e.ConstraintChanged) == 0 && len(e.Removed) == 0
}

// UnknownColumnError 表示导入文件含既非 io.inputs 派生、亦非保留列的表头
// （spec：未知列报错而非静默丢弃）。
type UnknownColumnError struct {
	Columns []string
}

func (e *UnknownColumnError) Error() string {
	return fmt.Sprintf("batch: 导入文件含未知列 %s（既非技能输入列亦非保留列），不静默丢弃",
		strings.Join(e.Columns, ", "))
}

// RowError 是一行的一个校验错误（spec「逐行严格校验与规范化」：行号+列+
// 原因+原始内容）。Raw 在错误报告出口前必须经 Redact 脱敏（I-5）。
type RowError struct {
	// Line 是源文件物理行号（1 起，含表头/注释行计数）。
	Line int
	// RowID 是数据行标识（与 Row.RowID 同域，增量重传对齐用）。
	RowID  string
	Column string
	Reason string
	// Raw 是该行该列的原始内容。
	Raw string
}

func (e RowError) Error() string {
	return fmt.Sprintf("batch: 第 %d 行 列 %s: %s（原始值 %q）", e.Line, e.Column, e.Reason, e.Raw)
}

// RowErrors 是一次导入聚合的全部行错误（不首错即停）；Truncated 表示错误数
// 超过 MaxRowErrors 被截断，提示分批导入。
type RowErrors struct {
	Errors    []RowError
	Truncated bool
}

func (e *RowErrors) Error() string {
	msg := fmt.Sprintf("batch: 导入校验发现 %d 个行错误", len(e.Errors))
	if e.Truncated {
		msg += fmt.Sprintf("（已达聚合上限 %d，其余截断，建议分批导入）", MaxRowErrors)
	}
	return msg
}
