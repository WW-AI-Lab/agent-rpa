// assist.go 实现可选认知辅助（任务 4.6，spec「结晶无 Agent 亦可完成」）：
// Assist 未注入时零调用直接走确定性默认（I-6）；注入时仅发一次
// AssistCrystallize 信封，成功则按采纳规则优化命名/补全断言，
// 失败/NeedsHuman/类型不符/超时一律回退默认策略——辅助永不使结晶失败。
// 计量审计不在本包：AssistFunc 与 cognition.Router.Dispatch 同形，
// 经 Router 注入时每次调用天然产生审计条目（I-4，单点收敛在 Port 层）。
package crystallizer

import (
	"context"

	"github.com/WW-AI-Lab/Agent-RPA/internal/cognition"
	"github.com/WW-AI-Lab/Agent-RPA/internal/recorder"
	"github.com/WW-AI-Lab/Agent-RPA/pkg/skillpkg"
)

// assistAdoption 是辅助结果的采纳集合；零值即"未采纳任何辅助"（默认路径）。
type assistAdoption struct {
	used      bool
	skillName string
	// assertions 按节点 id 追加的补全断言。
	assertions map[string][]skillpkg.Assertion
}

// assist 发起一次 AssistCrystallize 并按规则采纳返回。采纳规则（确定性）：
//   - SkillName 非空 → 作为 manifest.name（skill_ref 随 slug 变化）。
//   - ParameterNames 按 io.inputs 首次出现顺序逐个对位采纳；仅当新名是
//     合法标识符、与现有输入名不冲突且确有变化时生效。
//   - Assertions 仅当 Target 恰好匹配某节点 id、Kind 是合法断言种类且
//     Expect 非空时追加（Expr=Expect）。
func (p *Pipeline) assist(ctx context.Context, meta recorder.TraceMeta, plan *paramPlan, nodeIDs map[string]string) assistAdoption {
	if p.opts.Assist == nil {
		return assistAdoption{}
	}
	env := &cognition.Envelope{
		RequestType:  cognition.RequestAssistCrystallize,
		RunID:        meta.RunID,
		ReturnSchema: cognition.SchemaNamingAndAssertions,
		AssistCrystallize: &cognition.AssistCrystallizeInput{
			// 轨迹经 artifact 引用间接传递，原始录制不进信封文本通道。
			RawTraceArtifact: "artifact://run-" + meta.RunID + "/trace.json",
		},
		Constraints: cognition.Constraints{BudgetTokens: p.opts.AssistBudgetTokens},
	}
	res, err := p.opts.Assist(ctx, env)
	if err != nil || res == nil || res.NeedsHuman {
		return assistAdoption{}
	}
	na, ok := res.Value.(*cognition.NamingAndAssertions)
	if !ok || na == nil {
		return assistAdoption{}
	}

	var a assistAdoption
	if na.SkillName != "" {
		a.skillName = na.SkillName
		a.used = true
	}

	for i, newName := range na.ParameterNames {
		if i >= len(plan.inputOrder) {
			break
		}
		old := plan.inputOrder[i]
		if newName == old || !identPattern.MatchString(newName) {
			continue
		}
		if _, exists := plan.inputs[newName]; exists {
			continue
		}
		plan.rename(old, newName)
		a.used = true
	}

	validIDs := map[string]bool{}
	for _, id := range nodeIDs {
		validIDs[id] = true
	}
	for _, sa := range na.Assertions {
		kind := skillpkg.AssertionKind(sa.Kind)
		if !validIDs[sa.Target] || !validAssertionKind(kind) || sa.Expect == "" {
			continue
		}
		if a.assertions == nil {
			a.assertions = map[string][]skillpkg.Assertion{}
		}
		a.assertions[sa.Target] = append(a.assertions[sa.Target], skillpkg.Assertion{
			Kind: kind,
			Expr: sa.Expect,
		})
		a.used = true
	}
	return a
}
