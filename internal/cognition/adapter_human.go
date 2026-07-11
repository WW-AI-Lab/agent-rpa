// adapter_human.go 实现内置 Human Escalation 适配器（spec「人工升级适配器
// 为内置兜底」）。设计取向（design 决策：兜底形态）：它实现与厂商适配器
// 完全相同的 Adapter 接口，而非路由器特判分支——让"无驱动"与"有驱动"
// 共用同一条代码路径，契约测试天然覆盖降级路径（I-6 的落点）。
// 零 LLM 调用、零网络：token 恒为 0（I-4）。
package cognition

import (
	"context"
	"fmt"
	"time"
)

// HumanEscalationAdapter 把认知请求转为升级事件并立即返回 needs-human。
type HumanEscalationAdapter struct {
	// onEscalation 是升级事件记录钩子（落日志/通知的占位，通知通道属
	// M4 观测范围）；nil 安全。
	onEscalation func(EscalationEvent)
}

var _ Adapter = (*HumanEscalationAdapter)(nil)

// NewHumanEscalationAdapter 创建人工升级适配器。onEscalation 可为 nil。
func NewHumanEscalationAdapter(onEscalation ...func(EscalationEvent)) *HumanEscalationAdapter {
	a := &HumanEscalationAdapter{}
	if len(onEscalation) > 0 {
		a.onEscalation = onEscalation[0]
	}
	return a
}

// Configure 接受任意配置：人工兜底无连接参数，配置内容与其行为无关，
// 报错只会阻断"无驱动降级"这条必须永远可用的路径。
func (a *HumanEscalationAdapter) Configure(cfg AdapterConfig) error { return nil }

// Probe 恒成功：人工升级路径没有"不可达"状态。
func (a *HumanEscalationAdapter) Probe(ctx context.Context) error { return nil }

// Invoke 不做任何外部调用，立即产出升级事件。尊重 ctx：已取消时不再
// 产生升级事件，直接回报取消错误。
func (a *HumanEscalationAdapter) Invoke(ctx context.Context, env *Envelope) (*Result, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	ev := EscalationEvent{
		RunID:       env.RunID,
		RequestType: env.RequestType,
		Reason:      "no agent driver available; escalated to human",
		ContextRef:  escalationContextRef(env),
		At:          time.Now(),
	}
	if a.onEscalation != nil {
		a.onEscalation(ev)
	}
	return &Result{
		NeedsHuman: true,
		Escalation: &ev,
		Model:      "",
		Usage:      TokenUsage{},
	}, nil
}

// Capabilities 声明全 false：人工处理不对视觉/工具/长上下文/结构化输出
// 做任何机器可依赖的承诺，路由器不得据此裁剪出"可自动消费"的期待。
func (a *HumanEscalationAdapter) Capabilities() AgentCaps { return AgentCaps{} }

// Close 幂等：无会话、无进程资源可释放。
func (a *HumanEscalationAdapter) Close() error { return nil }

// escalationContextRef 用 skill_ref + step 拼出失败上下文的可读引用，
// 供人工回溯；真实 artifact 引用由 M2 多模态采集补齐。
func escalationContextRef(env *Envelope) string {
	if env.Step != nil {
		return fmt.Sprintf("%s#step-%d", env.SkillRef, env.Step.Idx)
	}
	return env.SkillRef
}
