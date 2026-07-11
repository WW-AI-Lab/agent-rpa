// errors.go 定义自愈协调器的结构化错误（tasks 1.1，主 agent 定稿冻结）。
// 调用方（hook 适配层、推进引擎、审计）按错误类别分流，不解析自由文本。
package selfheal

import (
	"errors"
	"fmt"
	"strings"
)

// 哨兵错误：升级判定与守护测试按 errors.Is 消费。
var (
	// ErrBudgetExhausted：每 Run 自愈 token 总预算耗尽（发起认知请求前
	// 检查，超限跳过请求直接升级人工，spec「成本递增与预算护栏」）。
	ErrBudgetExhausted = errors.New("selfheal: 每 Run 自愈 token 总预算已耗尽")
	// ErrL3LimitReached：每 Run L3 次数达上限（不再发起 RepairSubflow）。
	ErrL3LimitReached = errors.New("selfheal: 每 Run L3 次数已达上限")
	// ErrStepAlreadyHealed：同一步本 Run 内修复后再失败，不重复自愈、
	// 直接升级人工（防振荡，design D10）。
	ErrStepAlreadyHealed = errors.New("selfheal: 该步本 Run 内已修复过，直接升级人工")
	// ErrLowConfidence：融合候选最高置信低于 L1 判定阈值。
	ErrLowConfidence = errors.New("selfheal: 融合候选置信低于 L1 判定阈值")
	// ErrModalityConflict：融合结果携带模态冲突标注（不以冲突候选强行重试）。
	ErrModalityConflict = errors.New("selfheal: 融合结果携带模态冲突标注")
	// ErrL1Exhausted：L1 时间预算或候选尝试上限耗尽。
	ErrL1Exhausted = errors.New("selfheal: L1 时间预算或尝试上限耗尽")
	// ErrNoCandidates：本级无可验证候选或全部候选验证不通过。
	ErrNoCandidates = errors.New("selfheal: 无验证通过的修复候选")
	// ErrNeedsHuman：认知路由返回 needs-human（无驱动降级/护栏拦截）。
	ErrNeedsHuman = errors.New("selfheal: 认知路由降级人工")
	// ErrDependencyMissing：所需注入依赖缺席（按级降级的原因标注）。
	ErrDependencyMissing = errors.New("selfheal: 依赖未注入")

	// errNotImplemented 仅供切片骨架占位；全部切片落地后不得再被引用。
	errNotImplemented = errors.New("selfheal: not implemented")
)

// LevelFailure 记录某一级修复失败的原因（升级依据与审计原料）。
type LevelFailure struct {
	Level Level
	Err   error
}

// HealFailedError 表示一次自愈整体失败（含防振荡直升与护栏直升）：
// 各级失败原因逐条携带，Escalated 标记升级人工路径已走完。
type HealFailedError struct {
	RunID     string
	NodeID    string
	Attempts  []LevelFailure
	Escalated bool
}

func (e *HealFailedError) Error() string {
	parts := make([]string, 0, len(e.Attempts))
	for _, a := range e.Attempts {
		parts = append(parts, fmt.Sprintf("%s: %v", a.Level, a.Err))
	}
	suffix := ""
	if e.Escalated {
		suffix = "，已升级人工"
	}
	return fmt.Sprintf("selfheal: 节点 %q 自愈失败（%s）%s", e.NodeID, strings.Join(parts, "；"), suffix)
}

// Unwrap 暴露最后一级失败原因（errors.Is 判定升级来由）。
func (e *HealFailedError) Unwrap() error {
	if len(e.Attempts) == 0 {
		return nil
	}
	return e.Attempts[len(e.Attempts)-1].Err
}

// PatchRejectedError 表示 L3 patch 被事务性应用拒绝（校验失败/寻址非法），
// 拒绝即零写入：注册表无新版本、技能包文档无部分修改（design D4）。
type PatchRejectedError struct {
	Reason string
	Err    error
}

func (e *PatchRejectedError) Error() string {
	msg := "selfheal: L3 patch 被拒绝（零写入）: " + e.Reason
	if e.Err != nil {
		msg += ": " + e.Err.Error()
	}
	return msg
}

func (e *PatchRejectedError) Unwrap() error { return e.Err }

// WritebackError 表示回写升版失败。修复执行结果不受影响（本 Run 照常
// 完成产出），错误降级为"修复未沉淀"告警（design Risks）。
type WritebackError struct {
	SkillRef string
	Version  string // 回写基线版本
	Err      error
}

func (e *WritebackError) Error() string {
	return fmt.Sprintf("selfheal: %s@%s 回写失败（修复未沉淀）: %v", e.SkillRef, e.Version, e.Err)
}

func (e *WritebackError) Unwrap() error { return e.Err }

// GateFailedError 表示 L3 版本影子回放门禁判定失败：版本已由门禁回退
// draft，原 published 版本不受影响，调用方升级人工（design D7）。
type GateFailedError struct {
	SkillRef string
	Version  string // 门禁失败的新版本
}

func (e *GateFailedError) Error() string {
	return fmt.Sprintf("selfheal: %s@%s 未过影子回放门禁，版本回退 draft", e.SkillRef, e.Version)
}
