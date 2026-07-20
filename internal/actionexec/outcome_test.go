package actionexec

import (
	"testing"

	browsernode "github.com/WW-AI-Lab/Agent-RPA/api/proto"
	"google.golang.org/protobuf/proto"
)

func TestNormalizeLegacyEmptyOutcomeIsDegradedUnknown(t *testing.T) {
	got := NormalizeOutcome(nil, "action-1", 7)
	if got.GetActionId() != "action-1" || got.GetExpectedEpoch() != 7 || !got.GetDegraded() ||
		got.GetTerminalState() != browsernode.ActionTerminalState_ACTION_TERMINAL_STATE_UNKNOWN ||
		got.GetSideEffectState() != browsernode.SideEffectState_SIDE_EFFECT_STATE_UNKNOWN || Successful(got) {
		t.Fatalf("legacy empty response 被乐观提升: %+v", got)
	}
}

func TestSuccessfulRequiresStableOrAssertedCompletion(t *testing.T) {
	inputComplete := &browsernode.ActionOutcome{
		TerminalState:      browsernode.ActionTerminalState_ACTION_TERMINAL_STATE_UNKNOWN,
		SideEffectState:    browsernode.SideEffectState_SIDE_EFFECT_STATE_COMPLETE,
		StabilityState:     browsernode.ActionStabilityState_ACTION_STABILITY_STATE_WAITING,
		PostconditionState: browsernode.ActionPostconditionState_ACTION_POSTCONDITION_STATE_PENDING,
	}
	if Successful(inputComplete) {
		t.Fatal("input complete 不得推进为 success")
	}
	stable := &browsernode.ActionOutcome{
		TerminalState:      browsernode.ActionTerminalState_ACTION_TERMINAL_STATE_STABLE,
		SideEffectState:    browsernode.SideEffectState_SIDE_EFFECT_STATE_COMPLETE,
		StabilityState:     browsernode.ActionStabilityState_ACTION_STABILITY_STATE_STABLE,
		PostconditionState: browsernode.ActionPostconditionState_ACTION_POSTCONDITION_STATE_NOT_REQUESTED,
	}
	if !Successful(stable) {
		t.Fatal("无 postcondition 的 stable outcome 应成功")
	}
	asserted := protoCloneOutcome(stable)
	asserted.TerminalState = browsernode.ActionTerminalState_ACTION_TERMINAL_STATE_ASSERTED
	asserted.PostconditionState = browsernode.ActionPostconditionState_ACTION_POSTCONDITION_STATE_ASSERTED
	if !Successful(asserted) {
		t.Fatal("asserted outcome 应成功")
	}
}

func protoCloneOutcome(in *browsernode.ActionOutcome) *browsernode.ActionOutcome {
	return proto.Clone(in).(*browsernode.ActionOutcome)
}
