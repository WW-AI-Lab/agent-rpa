// escalate.go 实现升级人工与 Deprecated 处置（tasks 4.3，切片 D；
// spec「升级人工与 Deprecated 处置」）：L3 失败/护栏耗尽/防振荡直升 →
// 产生结构化 EscalationEvent（含 run_id/失败步/原因，交 Deps.OnEscalation）
// → registry.TransitionStatus(published → deprecated)（版本保留可查）。
// 无驱动配置时 L2/L3 需求经 Router 既有 human fallback 降级（Result.
// NeedsHuman + Result.Escalation），本包零特判分支——escalate 只负责
// 「协调器自身判定失败」时的升级事件与版本处置。
// escalate 的签名为 1.1 冻结 seam（levelEngine 成员）。
package selfheal

import (
	"context"
	"fmt"

	"github.com/WW-AI-Lab/Agent-RPA/internal/cognition"
	"github.com/WW-AI-Lab/Agent-RPA/pkg/skillpkg"
)

// escalate 升级人工：尽力而为，不返回错误（升级路径自身故障只记录，
// 不阻塞失败上报；deprecate 迁移不合法时按状态机语义忽略）。
// 升级路径零 token：不做任何 LLM/Router 调用——I-6 场景（无任何驱动）
// 下该路径必须永远可走通且进程不崩溃。
func (c *Coordinator) escalate(ctx context.Context, f *StepFailure, cause error) {
	// cause wrap 了 ErrNeedsHuman 时 Router 已发过一次升级事件（human
	// fallback 路径）。此处接受重复而非去重：Router 事件只知信封视角
	// （无失败节点引用），本事件携带 node 级 ContextRef 与「自愈整体
	// 失败、版本将被 Deprecated」的终局语义，两者报告的是不同事实；
	// 去重还需跨层信任"事件已发出"的状态传递，复杂度不成比例。
	// Reason 只含节点 id 与包内错误链描述，不含快照/机密明文（I-5）——
	// l2/l3 侧已保证采集与打包内容不并入错误链。
	reason := fmt.Sprintf("selfheal: 节点 %s 自愈失败，升级人工", f.NodeID)
	if cause != nil {
		reason += fmt.Sprintf("：%v", cause)
	}
	if c.deps.OnEscalation != nil {
		c.deps.OnEscalation(cognition.EscalationEvent{
			RunID: c.RunID(),
			// 自愈升级归 healer 类请求语境（RequestType.Category）：
			// 事件消费方按类别分流处理人，与 L3 的请求类型对齐。
			RequestType: cognition.RequestRepairSubflow,
			Reason:      reason,
			ContextRef:  f.SkillRef + "#" + f.NodeID,
			At:          c.now(),
		})
	}

	// Deprecated 处置只对 published 版本有意义：draft/trialing 无
	// deprecate 迁移路径，状态机会以 ErrIllegalTransition 拒绝——属预期，
	// 错误忽略（版本保留可查，蓝图 02 §1「Deprecated 不等于删除」）。
	if c.deps.Registry != nil {
		_ = c.deps.Registry.TransitionStatus(ctx, f.SkillRef, f.Version, skillpkg.StatusDeprecated, nil)
	}
}
