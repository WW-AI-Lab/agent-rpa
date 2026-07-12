// approve.go 实现 approve 工具（mcp-agent-interface 任务 4.3，spec「低层工具
// approve（审批与升级处置回环）」）：经 ApprovalService 接缝处置 NeedsHuman/
// NeedsApproval 的 Run，不自建审批状态、不绕过 Run 状态机；处置结果进
// ESCALATION 由 orchestration 承载，本工具只透传 comment。
package agenttools

import (
	"context"
	"errors"
	"fmt"
)

func registerApprove(reg *Registry, deps Deps) error {
	return reg.Register(Tool{
		Name: "approve",
		Description: "处置处于 NEEDS_HUMAN/NEEDS_APPROVAL 待批状态的 Run：decision=approve 恢复执行" +
			"（resumed: true），decision=reject 终止（resumed: false + 终态）。可经程序化面由人直接调用。",
		InputSchema: objectSchema(map[string]any{
			"run_id":   map[string]any{"type": "string"},
			"decision": map[string]any{"type": "string", "enum": []any{"approve", "reject"}},
			"comment":  map[string]any{"type": "string", "description": "可选：处置说明（进 ESCALATION 审计）"},
		}, "run_id", "decision"),
		Handler: func(ctx context.Context, call *Call) (any, error) {
			return approveTool(ctx, deps, call)
		},
	})
}

// approveResult 是 approve 的成功 payload：处置结局透传（resumed 恒以
// outcome.Resumed 为准——approve 恢复后续跑仍可能失败，status 如实呈现）。
type approveResult struct {
	RunID   string `json:"run_id"`
	Resumed bool   `json:"resumed"`
	Status  string `json:"status"`
	Reason  string `json:"reason"`
}

// approveTool 实现任务 4.3：ApprovalService 薄封装，不自建审批状态、不绕过
// Run 状态机；ESCALATION 审计由 orchestration 承载，本层只透传 comment。
func approveTool(ctx context.Context, deps Deps, call *Call) (any, error) {
	runID, err := requireString(call.Args, "run_id")
	if err != nil {
		return nil, err
	}
	decision, err := requireString(call.Args, "decision")
	if err != nil {
		return nil, err
	}
	if decision != "approve" && decision != "reject" {
		return nil, badArg("decision", "必须是 approve 或 reject")
	}
	comment, err := argString(call.Args, "comment")
	if err != nil {
		return nil, err
	}
	if deps.Approvals == nil {
		return nil, Errf(CodeUnavailable,
			"approve 依赖 orchestration 审批机制未装配（gate 5.1a 未解锁）")
	}

	var outcome *ApprovalOutcome
	if decision == "approve" {
		outcome, err = deps.Approvals.Approve(ctx, runID, comment)
	} else {
		outcome, err = deps.Approvals.Reject(ctx, runID, comment)
	}
	if err != nil {
		var np *ErrNotPending
		if errors.As(err, &np) {
			return nil, &ToolError{
				Code:   CodeRunNotPending,
				RunID:  np.RunID,
				Reason: np.CurrentStatus,
				Message: fmt.Sprintf(
					"run %s 当前处于 %s 状态，不在待批状态，未发生任何状态变更",
					np.RunID, np.CurrentStatus),
			}
		}
		return nil, err
	}
	// 处置后到达终态才释放归属（reject 恒终态；approve 续跑后仍 needs_human
	// 则保留归属供下一轮回环）。
	if runStatusTerminal(outcome.Status) {
		call.releaseRun(runID)
	}
	return approveResult{
		RunID:   runID,
		Resumed: outcome.Resumed,
		Status:  outcome.Status,
		Reason:  outcome.Reason,
	}, nil
}
