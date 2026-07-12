// Package shadow 实现发布前影子回放门禁（tasks 4.2/4.3，spec shadow-replay）：
// 对 draft 技能包用探索期输入做一次纯确定性回放（复用 replay-interpreter，
// design D4：不自建执行引擎），全部断言通过且 token_cost==0 才经 skill-registry
// 状态机迁移 draft→trialing→published；任一失败保持不发布、回退 draft 并产出
// 结构化失败报告（指向回退结晶）。
//
// 状态所有权：技能状态在 skill-registry；本包只请求其状态机迁移，不自建
// 状态字段。报告为进程内结构化对象，持久化位置留 M4 orchestration-governance
// （design Open Questions）。
package shadow

import (
	"context"
	"errors"
	"fmt"

	browsernode "github.com/WW-AI-Lab/Agent-RPA/api/proto"
	"github.com/WW-AI-Lab/Agent-RPA/internal/interpreter"
	"github.com/WW-AI-Lab/Agent-RPA/internal/registry"
	"github.com/WW-AI-Lab/Agent-RPA/pkg/skillpkg"
)

// Replayer 是门禁对回放引擎的最小依赖面。*interpreter.Interpreter 满足之；
// 单测可注入 fake 以确定性构造"全过/断言失败/token 违规"三类结局。
type Replayer interface {
	Run(ctx context.Context, req interpreter.RunRequest) (*interpreter.RunResult, error)
}

// StatusStore 是门禁消费的 skill-registry 子集：读版本文档 + 状态机迁移。
type StatusStore interface {
	GetVersion(ctx context.Context, skillRef, version string) (*registry.SkillVersion, error)
	TransitionStatus(ctx context.Context, skillRef, version string, to skillpkg.Status, evidence *registry.ShadowReplayEvidence) error
}

// Gate 是影子回放门禁编排（薄层，复用解释器）。
type Gate struct {
	replayer Replayer
	store    StatusStore
}

// NewGate 构造门禁。与解释器同理，构造期不存在任何 LLM/Cognition 形参（I-4）。
func NewGate(replayer Replayer, store StatusStore) *Gate {
	return &Gate{replayer: replayer, store: store}
}

// Request 是一次门禁请求。ExploredInputs 是探索期记录的输入值（来自结晶
// 产物/录制轨迹侧，spec：使用探索期输入而非要求新输入）；会话由调用方经
// browser-lifecycle 申请注入。
type Request struct {
	SkillRef string
	Version  string
	// ExploredInputs 按技能 io.inputs 的变量名映射探索期实际值。
	ExploredInputs map[string]any

	Client  browsernode.BrowserNodeClient
	Session *browsernode.SessionHandle
	Page    *browsernode.PageRef
}

// NextStep 是失败报告建议的回退结晶动作（spec：报告指向回退结晶）。
type NextStep string

const (
	// NextStepRelocate：定位器全 miss，建议补采定位器。
	NextStepRelocate NextStep = "recollect-locators"
	// NextStepReassert：断言失败，建议补采/修正断言或定位器。
	NextStepReassert NextStep = "recollect-assertions"
	// NextStepReexplore：无法归因到单点（绑定/执行错误），建议重探索。
	NextStepReexplore NextStep = "re-explore"
)

// Report 是门禁的结构化结果：成功与失败都产出（可读、供人类 Review 与
// 回退结晶消费）。
type Report struct {
	SkillRef  string
	Version   string
	Published bool

	TokenCost int64
	// TokenViolation 标记 I-4 违规：回放路径出现非零 token 消耗。
	TokenViolation bool

	// 失败归因（Published=false 时填充）。
	FailedNodeID      string
	FailedNodeType    skillpkg.NodeType
	FailedNodeIntent  string
	FailedAssertion   *skillpkg.Assertion
	AttemptedLocators []interpreter.LocatorAttempt
	Reason            string

	// RollbackToCrystallize 与 Suggestion 指明回退结晶方向，技能不停留在
	// 无法解释的失败态。
	RollbackToCrystallize bool
	Suggestion            NextStep

	// Journal 是逐节点执行档案（已脱敏），供审计与 Review。
	Journal []interpreter.NodeRecord
}

// ErrNotDraft 表示门禁只接受 draft 技能包。
var ErrNotDraft = errors.New("shadow: 影子回放门禁只接受 draft 状态的技能版本")

// Run 执行一次影子回放门禁。返回的 Report 永不为 nil（除非前置校验失败）；
// error 表示门禁流程自身故障（存储/状态机），回放失败不算 error——那是门禁
// 的正常判定结果，以 Report 表达。
func (g *Gate) Run(ctx context.Context, req Request) (*Report, error) {
	ver, err := g.store.GetVersion(ctx, req.SkillRef, req.Version)
	if err != nil {
		return nil, fmt.Errorf("shadow: 读取技能版本失败: %w", err)
	}
	if ver.Status != skillpkg.StatusDraft {
		return nil, fmt.Errorf("%w（当前 %s）", ErrNotDraft, ver.Status)
	}

	// draft→trialing：进入试用态后才允许发布迁移（状态机合法路径）。
	if err := g.store.TransitionStatus(ctx, req.SkillRef, req.Version, skillpkg.StatusTrialing, nil); err != nil {
		return nil, fmt.Errorf("shadow: 迁移 draft→trialing 失败: %w", err)
	}

	// 影子回放本体：走完整校验路径（Doc 而非 Package）——契约外节点、
	// I-2 违规字段在遍历前被拒。
	result, runErr := g.replayer.Run(ctx, interpreter.RunRequest{
		Doc:     ver.Document,
		Inputs:  req.ExploredInputs,
		Client:  req.Client,
		Session: req.Session,
		Page:    req.Page,
	})

	report := &Report{SkillRef: req.SkillRef, Version: req.Version}
	if result != nil {
		report.TokenCost = result.TokenCost
		report.Journal = result.Journal
	}

	switch {
	case runErr != nil:
		g.attributeFailure(report, runErr)
	case result.TokenCost != 0:
		// I-4 违规：断言全过但出现 token 消耗，门禁不合规，拒绝发布。
		report.TokenViolation = true
		report.Reason = fmt.Sprintf("I-4 违规：影子回放 token_cost=%d ≠ 0，回放路径疑似接入 LLM", result.TokenCost)
		report.RollbackToCrystallize = true
		report.Suggestion = NextStepReexplore
	default:
		// 全断言通过 + token_cost==0：携带凭据迁移 trialing→published。
		evidence := &registry.ShadowReplayEvidence{
			RunRef:        fmt.Sprintf("shadow:%s@%s", req.SkillRef, req.Version),
			AllAssertions: true,
			Summary:       fmt.Sprintf("影子回放全断言通过，token_cost=0，节点数=%d", len(report.Journal)),
		}
		if err := g.store.TransitionStatus(ctx, req.SkillRef, req.Version, skillpkg.StatusPublished, evidence); err != nil {
			return report, fmt.Errorf("shadow: 迁移 trialing→published 失败: %w", err)
		}
		report.Published = true
		return report, nil
	}

	// 失败路径：回退 trialing→draft（状态机合法回退），标记回退结晶。
	// 回退失败属流程故障，与判定结果一并暴露。
	if err := g.store.TransitionStatus(ctx, req.SkillRef, req.Version, skillpkg.StatusDraft, nil); err != nil {
		return report, fmt.Errorf("shadow: 回退 trialing→draft 失败: %w", err)
	}
	return report, nil
}

// attributeFailure 把回放错误归因进报告：失败节点/断言/尝试定位器/下一步建议。
func (g *Gate) attributeFailure(report *Report, runErr error) {
	report.RollbackToCrystallize = true

	var ne *interpreter.NodeError
	if !errors.As(runErr, &ne) {
		// 校验/绑定级失败：无单点节点可归因，建议重探索。
		report.Reason = runErr.Error()
		report.Suggestion = NextStepReexplore
		return
	}

	report.FailedNodeID = ne.NodeID
	report.FailedNodeType = ne.Type
	report.FailedNodeIntent = ne.Intent
	report.FailedAssertion = ne.FailedAssertion
	report.AttemptedLocators = ne.LocatorAttempts
	report.Reason = ne.Error()

	switch {
	case errors.Is(runErr, interpreter.ErrLocatorsMiss):
		report.Suggestion = NextStepRelocate
	case ne.FailedAssertion != nil:
		report.Suggestion = NextStepReassert
	default:
		report.Suggestion = NextStepReexplore
	}
}
