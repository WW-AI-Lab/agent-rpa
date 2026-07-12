// stealth_escalation.go 是硬挑战升级人工的装配层桥接（tasks 5.4，gate 前兜底）。
//
// stealth 选档器产出的 stealth.EscalationEvent 是确定性、零 Token、无 Agent 亦照常的
// 结构化事件（内包不 import cognition，守 I-6 编译期隔离）。本桥接把它翻译为
// cognition.EscalationEvent 交人工兜底承载（cognition human fallback）——这是 M4
// orchestration-governance 的 Run NeedsHuman 审批点落地前的兜底路径（design D4）。
// M4 落地后由其观测/审批面消费同一事件形状，本桥接零改动可平替。
package transport

import (
	"time"

	"github.com/WW-AI-Lab/Agent-RPA/internal/cognition"
	"github.com/WW-AI-Lab/Agent-RPA/internal/stealth"
)

// NewEscalationBridge 返回一个 stealth.EscalationSink：把 stealth 升级事件翻译为
// cognition.EscalationEvent 并交 record 记录（human fallback 承载）。record 为 nil
// 时安全（事件被静默丢弃，但选档器仍确定性止损，无 Agent 照常，I-6）。
//
// 事件只承载域/档/原因（非机密）：ContextRef 用域标识失败上下文，Reason 保留 stealth
// 侧原因，绝不夹带任何明文凭据（I-5）。now 可注入以确定性测试；nil 用 time.Now。
func NewEscalationBridge(record func(cognition.EscalationEvent), now func() time.Time) stealth.EscalationSink {
	if now == nil {
		now = time.Now
	}
	return func(ev stealth.EscalationEvent) {
		if record == nil {
			return
		}
		record(cognition.EscalationEvent{
			// 升级人工的请求语义：非 outbound 认知请求，用零值 RequestType 表达
			//（本 change 不新增认知请求类型；M4 治理接管后按其枚举归类）。
			Reason:     "stealth tier escalation: " + ev.Reason + " (tier=" + stealth.TierName(ev.Tier) + ")",
			ContextRef: ev.Domain,
			At:         now(),
		})
	}
}
