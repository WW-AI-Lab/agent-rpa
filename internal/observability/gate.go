// gate.go 实现回放 token_cost=0 守门（tasks 5.2，spec「回放 token_cost=0
// 守门告警（I-4）」，design D10）：observability 是 I-4 的守门员——解释器
// RunContext 只有单次进程内计量，跨 Run 断言/告警/持久化视角是治理面职责。
package observability

import (
	"fmt"
	"time"

	"github.com/WW-AI-Lab/Agent-RPA/internal/runmodel"
)

// GateCheck 断言一个 Run 是否满足 I-4：mode=replay 且 token_cost==0 时
// 返回 nil（无告警）；token_cost>0 时返回结构化告警，附 run_id、非零用量
// 与 heal_events 引用。归因规则（spec：区分自愈与真违规）：
//   - 有 heal events → 非零 token 来自自愈的 Agent 侧 heal 账目（合法，
//     计在 heal 账目而非回放路径）；
//   - 无 heal events → 回放路径不存在任何合法 token 来源，疑似被误接
//     LLM，真违规。
//
// 非回放 Run（explore）不受 I-4 约束，恒不告警。
func GateCheck(run *runmodel.Run, healEvents []*runmodel.HealEvent) *Alert {
	if run == nil || run.Mode != runmodel.ModeReplay || run.TokenCost == 0 {
		return nil
	}

	alert := &Alert{
		Kind:      AlertReplayNonZeroToken,
		At:        time.Now().UTC(),
		RunID:     run.RunID,
		SkillRef:  run.SkillRef,
		TokenCost: run.TokenCost,
	}
	for _, ev := range healEvents {
		alert.HealEventRefs = append(alert.HealEventRefs, ev.ID)
	}
	if len(healEvents) > 0 {
		alert.Cause = CauseSelfHeal
		alert.Message = fmt.Sprintf(
			"回放 Run %s token_cost=%d：来源为自愈（%d 个 heal_events，Agent 侧 heal 账目）",
			run.RunID, run.TokenCost, len(healEvents))
	} else {
		alert.Cause = CauseSuspectedViolation
		alert.Message = fmt.Sprintf(
			"回放 Run %s token_cost=%d 且无 heal_events：疑似回放路径被误接 LLM（I-4 真违规），需立即排查",
			run.RunID, run.TokenCost)
	}
	return alert
}
