// statemachine.go 实现 Run 状态机（tasks 1.2，spec「Run 状态机」，蓝图 05 §2）：
// Queued → Admitted|Rejected → Running → Healing|NeedsHuman → Succeeded|Failed。
// 迁移是 Run 状态演进的唯一入口——orchestrator 是唯一驱动者（design D2），
// 不得绕过本状态机直改 Status 字段。
package runmodel

import (
	"errors"
	"fmt"
	"time"
)

// ErrIllegalTransition 是非法迁移哨兵错误：跳过准入、终态复活等一律拒绝。
var ErrIllegalTransition = errors.New("runmodel: illegal run status transition")

// legalTransitions 声明全部合法迁移边。Healing/NeedsHuman 是可恢复中间态：
// 处理完成迁回 Running；自愈失败（护栏耗尽）迁 Failed；自愈升级人工迁
// NeedsHuman；审批 reject 迁 Failed（orchestrator spec「审批点恢复回环」）。
var legalTransitions = map[Status]map[Status]bool{
	StatusQueued:     {StatusAdmitted: true, StatusRejected: true},
	StatusAdmitted:   {StatusRunning: true},
	StatusRunning:    {StatusHealing: true, StatusNeedsHuman: true, StatusSucceeded: true, StatusFailed: true},
	StatusHealing:    {StatusRunning: true, StatusNeedsHuman: true, StatusFailed: true},
	StatusNeedsHuman: {StatusRunning: true, StatusFailed: true},
	// 终态无出边：Succeeded/Failed/Rejected 不可复活。
}

// CanTransition 报告 from → to 是否为合法迁移。
func CanTransition(from, to Status) bool {
	return legalTransitions[from][to]
}

// ApplyTransition 执行一次状态迁移：校验合法性、更新 Status 并追加带时刻与
// 原因的审计记录（spec：每次合法迁移 MUST 记录迁移时刻与原因）。
// 非法迁移返回 ErrIllegalTransition 包装的结构化错误，Run 不被修改。
func (r *Run) ApplyTransition(to Status, reason string, at time.Time) error {
	if r.Status.Terminal() {
		return fmt.Errorf("%w: %s 为终态，不可迁移到 %s", ErrIllegalTransition, r.Status, to)
	}
	if !CanTransition(r.Status, to) {
		return fmt.Errorf("%w: %s → %s", ErrIllegalTransition, r.Status, to)
	}
	r.Transitions = append(r.Transitions, Transition{
		From:   r.Status,
		To:     to,
		Reason: reason,
		At:     at,
	})
	r.Status = to
	r.UpdatedAt = at
	return nil
}
