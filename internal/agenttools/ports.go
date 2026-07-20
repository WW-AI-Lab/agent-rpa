// ports.go 冻结工具语义的依赖注入接缝（mcp-agent-interface 任务 1.1）：
// explore 原语面、skill-registry 读面、orchestration 的 run/approve 面、
// batch 能力面与 cognition Router 面——全部经接口注入，fake 先行、真实
// 实现由 daemon 装配适配（design「接口边界」「测试模式」）。
//
// 消费者定义接口：真实实现（*orchestrator.ExploreService / registry.Registry
// 等）天然满足或经装配层薄适配满足，本包不反向依赖其构造细节。
package agenttools

import (
	"context"

	"github.com/WW-AI-Lab/Agent-RPA/internal/cognition"
	"github.com/WW-AI-Lab/Agent-RPA/internal/orchestrator"
	"github.com/WW-AI-Lab/Agent-RPA/internal/recorder"
	"github.com/WW-AI-Lab/Agent-RPA/internal/registry"
	"github.com/WW-AI-Lab/Agent-RPA/pkg/skillpkg"
)

// ExploreService 是 explore 原语访问面：*orchestrator.ExploreService 天然满足。
// 低层工具（open/close/observe/act/extract）与 explore_task 泵全部薄封装本面，
// 暴露层零决策零加工（spec「低层工具 observe、act 与 extract」）。
type ExploreService interface {
	CreateRun(ctx context.Context, req orchestrator.CreateRunRequest) (*orchestrator.CreateRunResult, error)
	Observe(ctx context.Context, runID string) (*orchestrator.ObserveResult, error)
	Act(ctx context.Context, runID string, req orchestrator.ActRequest) (*orchestrator.ActResult, error)
	Extract(ctx context.Context, runID string, req orchestrator.ExtractCallRequest) (*orchestrator.ExtractCallResult, error)
	MarkStep(runID, stepID string, verdict recorder.StepVerdict) error
	Complete(ctx context.Context, runID string) (*orchestrator.CrystallizeOutcome, error)
	Abandon(ctx context.Context, runID string) error
	State(runID string) (orchestrator.RunState, bool)
}

// PerceptionExploreService 是可信页面状态上线后的可选扩展面。保留
// ExploreService.Observe 的旧签名，避免同时打破高层 explore_task fake；真实
// *orchestrator.ExploreService 实现本接口，低层工具据此把 channels 真正下发。
type PerceptionExploreService interface {
	ObserveWithRequest(ctx context.Context, runID string, req orchestrator.ObserveRequest) (*orchestrator.ObserveResult, error)
}

// SkillCatalog 是 skill-registry 只读子集：registry.Registry 天然满足
// （枚举经 mcp-agent-interface 追加的 ListSkills，spec「技能清单枚举读接口」）。
type SkillCatalog interface {
	ListSkills(ctx context.Context, f registry.SkillListFilter) ([]*registry.SkillListing, error)
	GetSkill(ctx context.Context, skillRef string) (*registry.Skill, error)
	GetVersion(ctx context.Context, skillRef, version string) (*registry.SkillVersion, error)
	ListVersions(ctx context.Context, skillRef string) ([]*registry.SkillVersion, error)
	GetDiff(ctx context.Context, skillRef, fromVersion, toVersion string) (*skillpkg.Diff, error)
}

// RunSkillRequest 是 run_skill 经 orchestration 发起 replay Run 的请求面。
// RunID 由工具层预生成并先行登记会话归属（attached 路由须在回放开始前生效）。
type RunSkillRequest struct {
	RunID    string
	SkillRef string
	Version  string
	Inputs   map[string]any
	Identity string
	Tier     string
}

// EscalationInfo 是 Run 暂停在审批点的结构化信号。
type EscalationInfo struct {
	// Kind 取 needs_human | needs_approval。
	Kind   string
	Reason string
	// Action 是待批动作描述（NEEDS_APPROVAL 适用）。
	Action string
}

// TierChange 是回放期升档信号（M3 tier-selection 经 Run 留痕呈现）。
type TierChange struct {
	From string
	To   string
}

// RunOutcome 是一次 run_skill 的归一化结局（Run 记录的工具面投影）。
type RunOutcome struct {
	RunID string
	// Status 取 runmodel 状态机词汇：succeeded | failed | rejected | needs_human。
	Status string
	Reason string
	// Outputs 是回放输出（result 数据源，不落 Run 记录、内存传递）。
	Outputs map[string]any
	// TokenCost 是 Run 记录的 token_cost（未自愈恒 0，I-4）。
	TokenCost int64
	// HealEvents 来自 HEAL_EVENT 持久化（cost > 0 必附非空，耦合由工具层断言）。
	HealEvents []HealEvent
	// Escalation 非空表示 Run 暂停在审批点（Status == needs_human）。
	Escalation *EscalationInfo
	// TierEscalated 非空表示回放期发生升档。
	TierEscalated *TierChange
}

// ReplayLauncher 是 orchestration-governance 的 run_skill 请求入口接缝
// （orchestrator.RunManager 经装配层适配满足；gate 5.1a 前以 fake 先行）。
type ReplayLauncher interface {
	RunSkill(ctx context.Context, req RunSkillRequest) (*RunOutcome, error)
}

// ApprovalOutcome 是一次审批处置的结局。
type ApprovalOutcome struct {
	RunID string
	// Resumed：approve 恢复为 true；reject 终止为 false。
	Resumed bool
	// Status 是处置后的 Run 状态（reject → failed 终态；approve → 续跑结局）。
	Status string
	Reason string
}

// ErrNotPending 由 ApprovalService 实现返回：run_id 不存在或不处于待批状态，
// CurrentStatus 供结构化错误指明当前状态（spec「低层工具 approve」）。
type ErrNotPending struct {
	RunID         string
	CurrentStatus string
}

func (e *ErrNotPending) Error() string {
	if e.CurrentStatus == "" {
		return "agenttools: run " + e.RunID + " 不存在或不在待批状态"
	}
	return "agenttools: run " + e.RunID + " 处于 " + e.CurrentStatus + " 状态，不在待批状态"
}

// ApprovalService 是 orchestration 内部 approve/resume 机制的接缝
// （处置结果进 ESCALATION 由 orchestration 承载，本工具只透传 comment）。
type ApprovalService interface {
	Approve(ctx context.Context, runID, comment string) (*ApprovalOutcome, error)
	Reject(ctx context.Context, runID, comment string) (*ApprovalOutcome, error)
}

// TemplateRef 是 generate_template 返回的模板文件引用。
type TemplateRef struct {
	Path    string   `json:"path"`
	Format  string   `json:"format"`
	Columns []string `json:"columns,omitempty"`
}

// RowError 是导入校验的逐行错误（行号+列+原因，结构化不折叠）。
type RowError struct {
	Row    int    `json:"row"`
	Column string `json:"column"`
	Reason string `json:"reason"`
}

// BatchSummary 是批量账目（spec「批量工具」：成功/失败/跳过行数、
// 自愈行数与批次 heal token 汇总——"自愈另计"对 Agent 可见）。
type BatchSummary struct {
	Succeeded  int   `json:"succeeded"`
	Failed     int   `json:"failed"`
	Skipped    int   `json:"skipped"`
	HealedRows int   `json:"healed_rows"`
	HealTokens int64 `json:"heal_tokens"`
}

// BatchRequest 是 run_batch 请求面。
type BatchRequest struct {
	SkillRef       string
	File           string
	IdentityPolicy string
}

// BatchOutcome 是 run_batch 结局：形状按 batch-parameter-template design
// 为本 change 预留的 `batch_id, summary, export_ref`。
type BatchOutcome struct {
	BatchID   string       `json:"batch_id"`
	Summary   BatchSummary `json:"summary"`
	ExportRef string       `json:"export_ref"`
}

// ErrBatchImport 由 BatchService 实现返回：导入校验失败的逐行错误报告
// （不入队执行任何行）。
type ErrBatchImport struct {
	Rows []RowError
}

func (e *ErrBatchImport) Error() string {
	return "agenttools: 批量导入校验失败"
}

// BatchService 是 batch-parameter-template 进程内 Go 能力面的接缝
// （gate 5.1b 前以 fake 先行，真实接线见 tasks 5.5）。
type BatchService interface {
	GenerateTemplate(ctx context.Context, skillRef, format string) (*TemplateRef, error)
	RunBatch(ctx context.Context, req BatchRequest) (*BatchOutcome, error)
}

// CognitionRouter 是 Cognition Port 路由器面（M0 冻结接口的别名）。
// 工具面唯一允许的 Dispatch 调用点在 explore_task 泵实现单元
// （exploretask.go，I-4 静态校验守护）。
type CognitionRouter = cognition.Router
