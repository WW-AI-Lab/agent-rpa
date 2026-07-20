// ports.go 定义 orchestrator 消费的外部能力端口（消费者定义接口）：policy 准入、
// session-pool 会话、replay-interpreter 回放在编排层只以最小接口出现，真实实现
// 由 daemon 装配层适配注入（tasks 6.2）。切片之间由此不互相 import（design
// 「Boundaries and Ownership」）；编排层在编译期不可能依赖认知或驱动细节
// （I-1/I-4/I-6，boundary_test.go 静态守护）。
package orchestrator

import (
	"context"

	browsernode "github.com/WW-AI-Lab/Agent-RPA/api/proto"
	"github.com/WW-AI-Lab/Agent-RPA/internal/runmodel"
)

// AdmissionRequest 是准入判定的最小请求面：只携带 policy 做速率/禁行/高风险/
// 预算/并发判定所需的字段，不携带机密与执行细节（机密只以 %vault:...% 占位
// 存在于 Run.Inputs，不进准入面，I-5）。
type AdmissionRequest struct {
	RunID    string
	SkillRef string
	// Domain 是目标域；崩溃恢复重放请求时可能为空（请求上下文未持久化），
	// policy 实现可按 SkillRef 解析或按保守默认判定。
	Domain   string
	Mode     runmodel.Mode
	Tier     string
	HighRisk bool
	// Origin 标记触发来源（manual/cron/event/webhook/queue/recovery），只作
	// 审计留痕：准入判定对所有触发类型一致生效、无旁路（orchestrator spec
	// 「Scheduler 多触发排程」）。
	Origin string
}

// AdmissionDecision 是准入门的判定结果；Rejected 时 Reason 承载结构化拒绝原因，
// 会被原样记入 Run 的状态迁移审计。
type AdmissionDecision struct {
	Admitted bool
	Reason   string
}

// AdmissionGate 是 policy 准入门端口（切片 B 提供实现，daemon 装配）。
type AdmissionGate interface {
	Admit(ctx context.Context, req AdmissionRequest) (AdmissionDecision, error)
}

// AcquireRequest 是会话申请面。Identity/Tier 必传，使 session-pool 的暖复用
// 与按域护栏计数准确（orchestrator spec「与 session-pool 的调度衔接」，I-3）；
// Domain 允许为空（崩溃恢复场景），适配器可按 SkillRef 从技能包解析目标域。
type AcquireRequest struct {
	RunID    string
	SkillRef string
	Domain   string
	Identity runmodel.Identity
	Tier     string
}

// SessionLease 是一次会话租约。Release 归还会话使并发配额回收；orchestrator
// 保证 Run 到达任何终态（含 Rejected/Failed/审批拒绝）时恰好释放一次。
type SessionLease interface {
	ID() string
	Release(ctx context.Context) error
	// BrowserSession 向护栏内的回放消费方暴露租约底层的 BrowserNode 会话句柄
	// （契约客户端 + 会话句柄 + 当前页面），使 0 Token 回放借用一个经会话池
	// 正常 Acquire 得到的会话执行确定性回放（session-pool spec「会话租约向回放
	// 暴露底层浏览器句柄」，design D1）。只读借用：会话生命周期/护栏/暖复用仍
	// 归会话池单点，回放结束经 Release 归还，配额释放不旁路会话池（守 I-3）。
	// 无驱动/空池（或无浏览器句柄）时返回 (nil, nil, nil)，回放据此安全失败（I-6）。
	BrowserSession() (client browsernode.BrowserNodeClient, session *browsernode.SessionHandle, page *browsernode.PageRef)
}

// SessionBroker 是 session-pool 端口：orchestrator 不自行管理浏览器进程、
// 不绕过会话池护栏（I-1）。
type SessionBroker interface {
	Acquire(ctx context.Context, req AcquireRequest) (SessionLease, error)
}

// EscalationSignal 表示回放在硬挑战/高风险审批点暂停，需要人工处置
// （orchestrator spec「审批点恢复回环」）。
type EscalationSignal struct {
	Kind       runmodel.EscalationKind
	Reason     string
	ContextRef string
}

// ReplayRequest 是一次回放（或续跑）请求。
type ReplayRequest struct {
	RunID    string
	SkillRef string
	Inputs   map[string]any
	Lease    SessionLease
	// Resume 非空时从该检查点续跑：已完成的副作用步骤 MUST NOT 重复执行
	// （design D5 幂等边界）。
	Resume *runmodel.Checkpoint
	// OnProgress 在关键步进度点回调，供编排层持久化检查点（SC5）；实现方
	// 对 nil 回调必须安全。
	OnProgress func(cp runmodel.Checkpoint)
}

// ReplayResult 是一次回放的结果。三种互斥结局：Escalation 非空 = 暂停等待
// 人工；否则 Succeeded 决定 成功/失败。TokenCost 由编排层原样记入 Run 记录
// （回放路径恒为 0，守门告警归 observability，design D10）。
type ReplayResult struct {
	Outputs    map[string]any
	TokenCost  int64
	Succeeded  bool
	FailReason string
	// Escalation 非空表示回放暂停于审批点，此时 Succeeded/FailReason 无意义。
	Escalation *EscalationSignal
	// Checkpoint 是返回时刻的进度（暂停点或最后完成步），供续跑消费。
	Checkpoint *runmodel.Checkpoint
}

// ReplayRunner 是 replay-interpreter 端口：0 Token 确定性回放路径（I-4）。
// 返回 error 表示基础设施失败（传输/契约），业务性失败经 ReplayResult 表达。
type ReplayRunner interface {
	Replay(ctx context.Context, req ReplayRequest) (*ReplayResult, error)
}
