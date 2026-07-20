// ports.go 冻结回放解释器与下游变更的接口边界（tasks 1.2/1.3，design D2/D3）：
//   - BehaviorSynthesizer 供 M3 behavior-synthesis 注入行为合成本体；
//   - SelfHealHook 供 M2 self-heal-tiered 注入 L1/L2/L3 自愈；
//   - VaultResolver 供 vault 能力注入机密解引用。
//
// 三者都保持最小面：解释器只传"做什么"与必要上下文，不泄漏引擎内部状态。
// 接口语义由本变更的守护测试锁定（design Risks），下游替换实现不改接口。
package interpreter

import (
	"context"

	browsernode "github.com/WW-AI-Lab/Agent-RPA/api/proto"
	"github.com/WW-AI-Lab/Agent-RPA/internal/actionexec"
	"github.com/WW-AI-Lab/Agent-RPA/pkg/skillpkg"
)

// Action 是一次交互动作的意图描述：只含"做什么"与语义档位提示（I-2）。
// 类型层面不存在任何轨迹/时序字段——合成器无从消费逐帧数据。
type Action struct {
	Type   skillpkg.NodeType // click / type / select / scroll
	Intent string
	Hint   *skillpkg.BehaviorHint

	// Semantic 是冻结后的完整语义动作。行为合成器只能读取它来采样，
	// 不得改写 select/scroll、wait policy 或 postcondition。
	Semantic *browsernode.ActionIntent

	// type 专用：Text 与 SecretRef 二选一。SecretRef 是 %vault:...% 占位，
	// 经契约 oneof 的 secret_ref 分支过边界，明文不进传输层（I-5）。
	Text      string
	SecretRef string
	// Option 仅保留给旧调用方；新路径以 Semantic.Select 为真理源。
	Option string
}

// Target 是动作落点：会话/页面/元素句柄，全部为契约不透明引用（I-1）。
type Target struct {
	Session *browsernode.SessionHandle
	Page    *browsernode.PageRef
	Element *browsernode.ElementRef
}

// BehaviorSynthesizer 把动作意图转化为经 BrowserNode 契约的拟人执行。
// 实现 MUST 在每次调用时重新采样轨迹/时序（I-2：重采样非复刻）；
// 采样参数只允许来自 behavior_hint 语义档位与身份画像，禁止逐帧数据。
// 本变更提供满足该不变量的最小占位（synth.go）；生物力学本体属 M3。
type BehaviorSynthesizer interface {
	Perform(ctx context.Context, client browsernode.BrowserNodeClient, target Target, act Action) error
}

// SemanticBehaviorSynthesizer 是共享 action executor 所需的纯采样接缝。
// 它只返回 BehaviorParams，不注入输入；旧 SelfHeal 路径仍可消费 Perform。
type SemanticBehaviorSynthesizer interface {
	Synthesize(ctx context.Context, target Target, act Action) (*browsernode.BehaviorParams, error)
}

// SemanticActionExecutor 是 interpreter 对共享 internal/actionexec 的最小
// 可注入接缝。默认实现直接使用 actionexec.SemanticActionExecutor；测试可用
// fake 精确注入 stable/asserted/stale/unknown outcome。
type SemanticActionExecutor interface {
	Execute(context.Context, *actionexec.Request) (*browsernode.ActionOutcome, error)
}

// HealRequest 是自愈挂载点的失败上下文契约（spec「自愈挂载点接口」）：
// 失败步的意图、定位器束与可用多模态上下文。
type HealRequest struct {
	NodeID   string
	NodeType skillpkg.NodeType
	Intent   string
	Locators []skillpkg.Locator
	// FailedAssertion 是触发 heal 的断言；定位器全 miss 触发时为 nil。
	FailedAssertion *skillpkg.Assertion
	// Snapshot 是失败时刻的多模态上下文（采集失败时可为 nil，不阻塞移交）。
	Snapshot *browsernode.MultimodalSnapshot
}

// HealFix 是修复结果：替换定位器束与/或替换判据，供解释器重试该步。
type HealFix struct {
	Locators  []skillpkg.Locator
	Assertion *skillpkg.Assertion
	// TokenCost 是本次自愈消耗的 token（外部 Agent 侧计量），计入
	// RunContext——触发自愈的回放不再是 0 Token，零断言可暴露之（I-4）。
	TokenCost int64
}

// SelfHealHook 是 M2 self-heal-tiered 的挂载点。本变更 MUST NOT 实现
// L1/L2/L3 分级逻辑；未注册（nil）时 on_fail=heal 退化为 fail
// （design D3：诚实失败而非静默吞错，守 I-6）。
type SelfHealHook interface {
	Heal(ctx context.Context, req HealRequest) (*HealFix, error)
}

// VaultResolver 把 %vault:<path>% 引用解引用为机密明文。实现属 vault 能力；
// 解释器只保证解引用结果仅入 RunContext 运行内存、回放结束清零（I-5）。
// 未注入（nil）时机密引用以占位形态穿透到传输层，由驱动侧解引用。
type VaultResolver interface {
	Resolve(ctx context.Context, ref string) (string, error)
}
