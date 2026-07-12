package observability

import (
	"testing"

	"github.com/WW-AI-Lab/Agent-RPA/internal/runmodel"
)

func replayRun(id string, tokenCost int64) *runmodel.Run {
	return &runmodel.Run{
		RunID:     id,
		Mode:      runmodel.ModeReplay,
		SkillRef:  "ecom-x.example/checkout@1.2.0",
		TokenCost: tokenCost,
		Status:    runmodel.StatusSucceeded,
	}
}

// TestGateCheckZeroTokenNoAlert 覆盖 spec「纯回放 token_cost=0 无告警」。
func TestGateCheckZeroTokenNoAlert(t *testing.T) {
	if alert := GateCheck(replayRun("r1", 0), nil); alert != nil {
		t.Fatalf("token_cost=0 不应告警: %+v", alert)
	}

	// explore Run 不受 I-4 约束：非零也不告警。
	explore := replayRun("r2", 500)
	explore.Mode = runmodel.ModeExplore
	if alert := GateCheck(explore, nil); alert != nil {
		t.Fatalf("explore Run 不应触发守门告警: %+v", alert)
	}
}

// TestGateCheckNonZeroTokenAlert 覆盖 spec「回放出现非零 token 告警」：
// 结构化告警附 run_id、非零用量与 heal_events 引用。
func TestGateCheckNonZeroTokenAlert(t *testing.T) {
	heals := []*runmodel.HealEvent{
		{ID: "heal_1", RunID: "r1", Level: runmodel.HealL2, Outcome: runmodel.HealSucceeded, TokenCost: 120},
	}
	alert := GateCheck(replayRun("r1", 120), heals)
	if alert == nil {
		t.Fatal("token_cost>0 必须告警")
	}
	if alert.Kind != AlertReplayNonZeroToken {
		t.Fatalf("Kind = %s", alert.Kind)
	}
	if alert.RunID != "r1" || alert.TokenCost != 120 {
		t.Fatalf("告警缺 run_id/用量: %+v", alert)
	}
	if len(alert.HealEventRefs) != 1 || alert.HealEventRefs[0] != "heal_1" {
		t.Fatalf("告警缺 heal_events 引用: %+v", alert.HealEventRefs)
	}
}

// TestGateCheckDistinguishesHealFromViolation 覆盖 spec「自愈导致的非零
// 可被区分」：有 heal_events → 自愈来源；无 → 疑似回放路径被误接 LLM。
func TestGateCheckDistinguishesHealFromViolation(t *testing.T) {
	heals := []*runmodel.HealEvent{
		{ID: "heal_1", RunID: "r1", Level: runmodel.HealL2, Outcome: runmodel.HealSucceeded, TokenCost: 80},
	}
	healAlert := GateCheck(replayRun("r1", 80), heals)
	if healAlert == nil || healAlert.Cause != CauseSelfHeal {
		t.Fatalf("有 heal_events 应归因自愈: %+v", healAlert)
	}

	violation := GateCheck(replayRun("r2", 42), nil)
	if violation == nil || violation.Cause != CauseSuspectedViolation {
		t.Fatalf("无 heal_events 应归因真违规: %+v", violation)
	}
	if len(violation.HealEventRefs) != 0 {
		t.Fatalf("真违规不应携带 heal 引用: %+v", violation.HealEventRefs)
	}
	if violation.Cause == healAlert.Cause {
		t.Fatal("两种归因必须可区分")
	}
}
