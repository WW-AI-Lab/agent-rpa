// l3.go 实现 L3 子流程重规划编排（tasks 4.2，主 agent；design D4，
// spec「L3 子流程重规划（patch 事务性应用）」）：构造 RepairSubflow 信封
// （subflow_ref = 失败节点 id，与 M1 action_graph 节点 id 寻址对齐——
// design Open Question 的 M2 落定，详见 patch.go 约定）经 Router.Dispatch；
// 接回 ActionGraphPatch 交 applyPatchTransactional 事务性应用；接受后经
// 注入的 SubflowRetrier 对修复子流程做实际重试验证（断言通过才进入回写）。
// 护栏检查（每 Run 预算/L3 次数）由推进引擎前置于请求发起
// （state.go precheckCognition + noteL3），本文件不重复检查。
package selfheal

import (
	"context"
	"fmt"
	"sort"

	"github.com/WW-AI-Lab/Agent-RPA/internal/cognition"
	"github.com/WW-AI-Lab/Agent-RPA/pkg/skillpkg"
)

// runL3 执行 L3 子流程重规划。
func (c *Coordinator) runL3(ctx context.Context, f *StepFailure) (*levelOutcome, error) {
	if c.deps.Router == nil {
		// 无路由等价无驱动：直升人工而非报依赖错误（I-6 优雅降级）。
		return nil, fmt.Errorf("selfheal: L3 无认知路由: %w", ErrNeedsHuman)
	}
	if c.deps.Retrier == nil {
		return nil, fmt.Errorf("selfheal: L3 重试回调 %w", ErrDependencyMissing)
	}

	base, err := c.loadBase(ctx, f.SkillRef, f.Version)
	if err != nil {
		return nil, fmt.Errorf("selfheal: L3 无法加载基线文档: %w", err)
	}

	// multimodal_ctx 尽力而为：采集/打包失败不阻塞 L3——Agent 凭
	// subflow_ref + 结构化 error 仍可工作，缺上下文只降修复质量。
	var mc *cognition.MultimodalContext
	snap := f.Snapshot
	if c.deps.Snapshots != nil {
		if fresh, serr := c.deps.Snapshots.AlignedSnapshot(ctx); serr == nil && fresh != nil {
			snap = fresh
		}
	}
	if c.deps.Packer != nil && snap != nil {
		if packed, perr := c.deps.Packer.PackContext(ctx, f, snap); perr == nil {
			mc = packed
		}
	}

	env := &cognition.Envelope{
		RequestType:   cognition.RequestRepairSubflow,
		RunID:         c.runID,
		SkillRef:      f.SkillRef,
		Step:          &cognition.StepRef{Intent: f.Intent},
		MultimodalCtx: mc,
		// 每步预算显式携带：attached 模式 Router 不注入驱动预算，
		// 护栏必须对两种在场性一致生效（design D5）。
		Constraints:   cognition.Constraints{BudgetTokens: c.perStepBudget()},
		ReturnSchema:  cognition.SchemaActionGraphPatch,
		RepairSubflow: &cognition.RepairSubflowInput{SubflowRef: f.NodeID, Error: l3ErrorPayload(f)},
	}

	res, err := c.deps.Router.Dispatch(ctx, env)
	if res != nil {
		// 成功失败都计量：token 已在 Agent 侧发生（I-4 heal 计量）。
		c.noteUsage(res.Usage)
	}
	if err != nil {
		return nil, fmt.Errorf("selfheal: L3 认知请求失败: %w", err)
	}
	if res.NeedsHuman {
		// Router 已产生升级事件，只转发不重复制造。
		if res.Escalation != nil && c.deps.OnEscalation != nil {
			c.deps.OnEscalation(*res.Escalation)
		}
		return nil, fmt.Errorf("selfheal: L3 路由降级人工: %w", ErrNeedsHuman)
	}
	patch, ok := res.Value.(*cognition.ActionGraphPatch)
	if !ok || patch == nil {
		return nil, fmt.Errorf("selfheal: L3 返回类型 %T 不是 ActionGraphPatch: %w", res.Value, ErrNoCandidates)
	}

	applied, err := applyPatchTransactional(base, patch)
	if err != nil {
		// patch 校验拒绝即 L3 失败，零写入（design D4）。
		return nil, err
	}

	// 接受 ≠ 可用：修复子流程必须实际重试执行（断言通过）才进入回写。
	affected := affectedNodeIDs(patch, applied.Next, f.NodeID)
	if err := c.deps.Retrier.RetrySubflow(ctx, applied.Next, affected); err != nil {
		return nil, fmt.Errorf("selfheal: L3 修复子流程重试失败: %w", err)
	}

	out := &levelOutcome{
		Patched: applied.Next,
		Change: fmt.Sprintf("L3 子流程重规划：%d 个 patch 操作（%s），影响节点 %v",
			len(patch.Ops), opSummary(patch), affected),
	}
	// 失败节点仍在新图中时，把其（可能被 patch 更新的）定位器束交回解释器
	// 重试；节点被删除时保持原束——重试语义由解释器对原节点 id 执行，
	// 新增节点已由 Retrier 在会话上执行完毕。
	if node, ok := applied.Next.ActionGraph.Nodes[f.NodeID]; ok && len(node.TargetLocators) > 0 {
		out.Locators = node.TargetLocators
	} else {
		out.Locators = f.Locators
	}
	return out, nil
}

// l3ErrorPayload 组装结构化 error 描述：只含技能包元数据（节点/意图/断言
// 表达式，结晶期已脱敏），不含快照文本与任何运行期页面内容（I-5）。
func l3ErrorPayload(f *StepFailure) string {
	msg := fmt.Sprintf("node=%s type=%s intent=%q: locators exhausted", f.NodeID, f.NodeType, f.Intent)
	if f.FailedAssertion != nil {
		msg = fmt.Sprintf("node=%s type=%s intent=%q: assertion %s %q failed (on_fail=heal)",
			f.NodeID, f.NodeType, f.Intent, f.FailedAssertion.Kind, f.FailedAssertion.Expr)
	}
	return msg
}

// affectedNodeIDs 计算修复子流程的节点集合：patch 操作显式触及的节点
// （存在于应用产物中）+ 失败节点本身，按 id 排序保证确定性。
func affectedNodeIDs(patch *cognition.ActionGraphPatch, next *skillpkg.SkillPackage, failedNodeID string) []string {
	set := map[string]bool{}
	for _, op := range patch.Ops {
		if op.Action.TargetRef != "" {
			if _, ok := next.ActionGraph.Nodes[op.Action.TargetRef]; ok {
				set[op.Action.TargetRef] = true
			}
		}
	}
	if _, ok := next.ActionGraph.Nodes[failedNodeID]; ok {
		set[failedNodeID] = true
	}
	out := make([]string, 0, len(set))
	for id := range set {
		out = append(out, id)
	}
	sort.Strings(out)
	return out
}

// opSummary 统计 patch 操作类型（审计描述用，确定性顺序）。
func opSummary(patch *cognition.ActionGraphPatch) string {
	counts := map[string]int{}
	for _, op := range patch.Ops {
		counts[op.Op]++
	}
	parts := make([]string, 0, len(counts))
	for _, op := range []string{"insert", "replace", "delete"} {
		if counts[op] > 0 {
			parts = append(parts, fmt.Sprintf("%s×%d", op, counts[op]))
		}
	}
	if len(parts) == 0 {
		return "无操作"
	}
	return joinParts(parts)
}

func joinParts(parts []string) string {
	out := ""
	for i, p := range parts {
		if i > 0 {
			out += "、"
		}
		out += p
	}
	return out
}
