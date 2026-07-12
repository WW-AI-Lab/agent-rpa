// runskill.go 实现 run_skill 工具（mcp-agent-interface 任务 3.2，spec
// 「高层工具 run_skill（0 Token 承诺，I-4）」）：经 ReplayLauncher 接缝发起
// replay Run（准入 → 会话 → 0 Token 回放），cost 与 heal_events 的耦合在
// 本层机器强制（cost > 0 必附非空 heal_events，解耦即实现缺陷）。
package agenttools

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"time"

	"github.com/WW-AI-Lab/Agent-RPA/internal/registry"
	"github.com/WW-AI-Lab/Agent-RPA/pkg/skillpkg"
)

func registerRunSkill(reg *Registry, deps Deps) error {
	return reg.Register(Tool{
		Name: "run_skill",
		Description: "0 Token 确定性回放一个已结晶技能（换参复用）。未触发自愈时 cost.tokens == 0；" +
			"发生自愈时 cost 与 heal_events 耦合呈现。命中审批点立即返回 NEEDS_HUMAN/NEEDS_APPROVAL + run_id，" +
			"处置回环经 approve。机密入参只接受 %vault:...% 占位。",
		InputSchema: objectSchema(map[string]any{
			"skill_ref": map[string]any{"type": "string", "description": "技能引用（name@site），可含 @version 后缀"},
			"inputs":    map[string]any{"type": "object", "description": "技能 io.inputs 声明的输入变量"},
			"identity":  map[string]any{"type": "string", "description": "可选：身份别名"},
			"tier":      map[string]any{"type": "string", "description": "可选：隐身档位（T0-T3）"},
		}, "skill_ref"),
		Handler: func(ctx context.Context, call *Call) (any, error) {
			return runSkill(ctx, deps, call)
		},
	})
}

// runSkillResult 是 run_skill 的成功 payload（蓝图 06 §4.2 返回形状）。
// HealEvents 恒为非 nil 空数组起步：JSON 出口必须是 []（cost/heal 耦合的
// 可断言形状），不允许 null。
type runSkillResult struct {
	Result     map[string]any `json:"result"`
	RunID      string         `json:"run_id"`
	HealEvents []HealEvent    `json:"heal_events"`
	Cost       Cost           `json:"cost"`
	// TierEscalated 仅在回放期发生升档且 Run 仍成功时附带（语义码
	// TIER_ESCALATED 的 payload 呈现；失败/待批路径填进 ToolError.From/To）。
	TierEscalated *tierChangeView `json:"tier_escalated,omitempty"`
}

// tierChangeView 是 TierChange 的 JSON 出口形状。
type tierChangeView struct {
	From string `json:"from"`
	To   string `json:"to"`
}

// semverSuffix 判别 skill_ref 最后一个 @ 段是否为版本后缀（形如 semver）。
var semverSuffix = regexp.MustCompile(`^\d+\.\d+\.\d+`)

// splitVersionSuffix 解析 "name@site@1.0.1" 形态：尾段像 semver 时拆出版本，
// 否则整串是 skill_ref（site 段不会匹配三段数字形态）。
func splitVersionSuffix(skillRef string) (ref, version string) {
	i := strings.LastIndex(skillRef, "@")
	if i <= 0 {
		return skillRef, ""
	}
	if tail := skillRef[i+1:]; semverSuffix.MatchString(tail) {
		return skillRef[:i], tail
	}
	return skillRef, ""
}

// newRunID 生成工具层预登记用的 run_ 标识。刻意不 import runmodel：接缝层
// 与 Run 模型解耦（gate 5.1a 前 orchestration 未接线），形态与 runmodel.NewID
// 保持一致。
func newRunID() string {
	var b [8]byte
	if _, err := rand.Read(b[:]); err != nil {
		// 熵源不可用时回退时间戳，保证可用性（与 runmodel.NewID 同策略）。
		return fmt.Sprintf("run_%d", time.Now().UnixNano())
	}
	return fmt.Sprintf("run_%s", hex.EncodeToString(b[:]))
}

// runStatusTerminal 判定 runmodel 状态词汇的终态（succeeded/failed/rejected）。
// 字符串比对而非 import runmodel：同上保持接缝纯净。
func runStatusTerminal(status string) bool {
	return status == "succeeded" || status == "failed" || status == "rejected"
}

// resolveSkillVersion 做回放前置校验：解析目标版本（缺省 published）并拒绝
// deprecated。返回 *ToolError 时是语义信封（SKILL_NOT_FOUND/SKILL_DEPRECATED），
// 其余 error 协议级透传。输入校验（缺必填/default 填充）归回放器契约，本层
// 不重复实现。
func resolveSkillVersion(ctx context.Context, skills SkillCatalog, ref, version string) (string, error) {
	if version == "" {
		listings, err := skills.ListSkills(ctx, registry.SkillListFilter{})
		if err != nil {
			return "", err
		}
		found := false
		for _, l := range listings {
			if l.SkillRef == ref {
				found = true
				version = l.PublishedVersion
				break
			}
		}
		if !found {
			return "", Errf(CodeSkillNotFound, "技能 %s 不存在", ref)
		}
		if version == "" {
			return "", Errf(CodeSkillNotFound,
				"技能 %s 无 published 版本：可显式指定 @<version>，或经 explore_task 重探索结晶", ref)
		}
	}
	sv, err := skills.GetVersion(ctx, ref, version)
	if err != nil {
		if errors.Is(err, registry.ErrSkillNotFound) || errors.Is(err, registry.ErrVersionNotFound) {
			return "", Errf(CodeSkillNotFound, "技能版本 %s@%s 不存在", ref, version)
		}
		return "", err
	}
	if sv.Status == skillpkg.StatusDeprecated {
		return "", Errf(CodeSkillDeprecated,
			"技能版本 %s@%s 已 deprecated，请改用 explore_task 重探索", ref, version)
	}
	return version, nil
}

// runSkill 实现任务 3.2：前置校验 → 预生成 runID 并登记会话归属 → 经
// ReplayLauncher 发起回放 → 结局映射（cost/heal_events 耦合机器强制，I-4）。
func runSkill(ctx context.Context, deps Deps, call *Call) (any, error) {
	skillRef, err := requireString(call.Args, "skill_ref")
	if err != nil {
		return nil, err
	}
	inputs, err := argMap(call.Args, "inputs")
	if err != nil {
		return nil, err
	}
	identity, err := argString(call.Args, "identity")
	if err != nil {
		return nil, err
	}
	tier, err := argString(call.Args, "tier")
	if err != nil {
		return nil, err
	}
	if deps.Runs == nil || deps.Skills == nil {
		return nil, Errf(CodeUnavailable,
			"run_skill 依赖能力未装配（orchestration/skill-registry 接缝缺席，gate 5.1a 未解锁）")
	}

	ref, version := splitVersionSuffix(skillRef)
	version, err = resolveSkillVersion(ctx, deps.Skills, ref, version)
	if err != nil {
		return nil, err
	}

	// 归属登记先于回放发起：attached 认知路由须自 Run 起点生效（design D5）。
	runID := newRunID()
	call.registerRun(runID)
	outcome, err := deps.Runs.RunSkill(ctx, RunSkillRequest{
		RunID:    runID,
		SkillRef: ref,
		Version:  version,
		Inputs:   inputs,
		Identity: identity,
		Tier:     tier,
	})
	if err != nil {
		// 协议级透传（含回放器输入校验错误）；Run 未知结局，归属留给
		// 会话表容量清理，不在此误判终态。
		return nil, err
	}
	// needs_human 不释放：Run 未终态，approve 回环仍需归属路由。
	if runStatusTerminal(outcome.Status) {
		defer call.releaseRun(runID)
	}

	switch outcome.Status {
	case "succeeded":
		// I-4 耦合机器强制：cost > 0 必附非空 heal_events，解耦即实现缺陷
		//（协议级错误，不进语义信封）。反向（0 token + 非空 heal）合法：L1 自愈。
		if outcome.TokenCost > 0 && len(outcome.HealEvents) == 0 {
			return nil, fmt.Errorf(
				"run_skill: run %s cost=%d > 0 但 heal_events 为空，违反 I-4 可见性约束（实现缺陷）",
				runID, outcome.TokenCost)
		}
		heal := outcome.HealEvents
		if heal == nil {
			heal = []HealEvent{}
		}
		result := runSkillResult{
			Result:     outcome.Outputs,
			RunID:      runID,
			HealEvents: heal,
			Cost:       Cost{Tokens: outcome.TokenCost},
		}
		if outcome.TierEscalated != nil {
			result.TierEscalated = &tierChangeView{
				From: outcome.TierEscalated.From,
				To:   outcome.TierEscalated.To,
			}
		}
		return result, nil
	case "needs_human":
		te := &ToolError{RunID: runID}
		if esc := outcome.Escalation; esc != nil {
			te.Reason = esc.Reason
			if esc.Kind == "needs_approval" {
				te.Code = CodeNeedsApproval
				te.Message = esc.Action
			} else {
				te.Code = CodeNeedsHuman
			}
		} else {
			te.Code = CodeNeedsHuman
			te.Reason = outcome.Reason
		}
		attachTierChange(te, outcome.TierEscalated)
		return nil, te
	case "rejected":
		te := &ToolError{Code: CodePolicyRejected, RunID: runID, Reason: outcome.Reason}
		attachTierChange(te, outcome.TierEscalated)
		return nil, te
	case "failed":
		te := &ToolError{Code: CodeRunFailed, RunID: runID, Reason: outcome.Reason}
		attachTierChange(te, outcome.TierEscalated)
		return nil, te
	default:
		return nil, fmt.Errorf("run_skill: run %s 返回未知状态 %q（接缝契约违例）", runID, outcome.Status)
	}
}

// attachTierChange 把升档信号填进未成功结局的信封 From/To 字段
// （TIER_ESCALATED 语义优先级低于状态码，不覆盖 Code）。
func attachTierChange(te *ToolError, tc *TierChange) {
	if tc != nil {
		te.From, te.To = tc.From, tc.To
	}
}
