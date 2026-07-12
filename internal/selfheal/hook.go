// hook.go 实现 replay-interpreter 冻结的 SelfHealHook 挂载点（tasks 5.2，
// spec「SelfHealHook 实现与注入」）：interpreter.HealRequest ↔ 协调器
// StepFailure/StepFix 的薄适配。接口签名归 M1 拥有（internal/interpreter/
// ports.go），本文件只提供实现——签名或语义需要变更时回 M1 change 流程。
//
// 注入方向：daemon 装配层 interpreter.WithSelfHealHook(NewHook(...))，
// 解释器主体与构造签名零修改；不注入时解释器保持 M1 语义（heal 退化 fail）。
// hook 按 (Run, 技能版本) 构造：HealRequest 只携带节点级上下文，Run 与
// 回写基线标识由装配层在构造期绑定。
package selfheal

import (
	"context"

	"github.com/WW-AI-Lab/Agent-RPA/internal/interpreter"
)

// Hook 把协调器适配为 interpreter.SelfHealHook。
type Hook struct {
	c        *Coordinator
	skillRef string
	version  string
}

var _ interpreter.SelfHealHook = (*Hook)(nil)

// NewHook 为一次回放构造 hook：coordinator 每 Run 一实例，skillRef/version
// 是本次回放的技能版本（自愈回写基线）。
func NewHook(c *Coordinator, skillRef, version string) *Hook {
	return &Hook{c: c, skillRef: skillRef, version: version}
}

// Heal 移交失败上下文给协调器，接回修复供解释器重试该步。
func (h *Hook) Heal(ctx context.Context, req interpreter.HealRequest) (*interpreter.HealFix, error) {
	fix, err := h.c.HealStep(ctx, &StepFailure{
		RunID:           h.c.RunID(),
		SkillRef:        h.skillRef,
		Version:         h.version,
		NodeID:          req.NodeID,
		NodeType:        req.NodeType,
		Intent:          req.Intent,
		Locators:        req.Locators,
		FailedAssertion: req.FailedAssertion,
		Snapshot:        req.Snapshot,
	})
	if err != nil {
		return nil, err
	}
	// TokenCost 有意保持 0（本 change spec「Token 计量边界（I-4）」对 M1
	// 字段语义的裁决）：回放路径 token_cost 恒为 0、不被自愈污染——heal
	// token 由协调器单独计量（HealTokens() 可断言），Agent 侧账目经
	// cognition AuditEntry；双重记账会让同一笔用量出现在两个计量面。
	return &interpreter.HealFix{
		Locators:  fix.Locators,
		Assertion: fix.Assertion,
	}, nil
}
