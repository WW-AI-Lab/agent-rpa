// Package actionexec 提供探索与回放共享的安全语义动作编排接缝。
package actionexec

import (
	browsernode "github.com/WW-AI-Lab/Agent-RPA/api/proto"
	"google.golang.org/protobuf/proto"
)

// NormalizeOutcome 把 driver action response 归一化为可审计状态。旧 driver
// 返回空 response 时只能得到 unknown/degraded；不得根据 RPC 无 error 猜测
// input complete、stable 或 asserted。
func NormalizeOutcome(in *browsernode.ActionOutcome, actionID string, expectedEpoch uint64) *browsernode.ActionOutcome {
	if in == nil {
		return legacyDegradedOutcome(actionID, expectedEpoch)
	}
	out := proto.Clone(in).(*browsernode.ActionOutcome)
	if out.GetActionId() == "" {
		out.ActionId = actionID
	}
	if out.GetExpectedEpoch() == 0 {
		out.ExpectedEpoch = expectedEpoch
	}
	if out.GetTerminalState() == browsernode.ActionTerminalState_ACTION_TERMINAL_STATE_UNKNOWN {
		out.Degraded = true
	}
	return out
}

func legacyDegradedOutcome(actionID string, expectedEpoch uint64) *browsernode.ActionOutcome {
	return &browsernode.ActionOutcome{
		ActionId:           actionID,
		ExpectedEpoch:      expectedEpoch,
		TerminalState:      browsernode.ActionTerminalState_ACTION_TERMINAL_STATE_UNKNOWN,
		SideEffectState:    browsernode.SideEffectState_SIDE_EFFECT_STATE_UNKNOWN,
		NavigationState:    browsernode.ActionNavigationState_ACTION_NAVIGATION_STATE_UNKNOWN,
		StabilityState:     browsernode.ActionStabilityState_ACTION_STABILITY_STATE_UNKNOWN,
		PostconditionState: browsernode.ActionPostconditionState_ACTION_POSTCONDITION_STATE_UNKNOWN,
		ErrorCode:          browsernode.ActionErrorCode_ACTION_ERROR_CODE_UNKNOWN,
		Degraded:           true,
	}
}

// Successful 只接受 stable/asserted 终态。accepted/input_started/input_completed
// 与 unknown/degraded 均不是动作成功。
func Successful(out *browsernode.ActionOutcome) bool {
	if out == nil || out.GetDegraded() {
		return false
	}
	switch out.GetTerminalState() {
	case browsernode.ActionTerminalState_ACTION_TERMINAL_STATE_STABLE:
		return out.GetStabilityState() == browsernode.ActionStabilityState_ACTION_STABILITY_STATE_STABLE &&
			out.GetPostconditionState() == browsernode.ActionPostconditionState_ACTION_POSTCONDITION_STATE_NOT_REQUESTED
	case browsernode.ActionTerminalState_ACTION_TERMINAL_STATE_ASSERTED:
		return out.GetStabilityState() == browsernode.ActionStabilityState_ACTION_STABILITY_STATE_STABLE &&
			out.GetPostconditionState() == browsernode.ActionPostconditionState_ACTION_POSTCONDITION_STATE_ASSERTED
	default:
		return false
	}
}
