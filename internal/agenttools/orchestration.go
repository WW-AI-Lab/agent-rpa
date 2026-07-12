// orchestration.go 是 ReplayLauncher/ApprovalService 接缝的真实实现
// （mcp-agent-interface 任务 5.4）：把 orchestration-governance 的
// RunManager + runmodel.Store 适配为工具面归一化结局——run_skill 走完
// 准入→会话→回放→Run 记录链路，approve 经内部 approve/resume 机制恢复/
// 终止。fake 接缝（各切片单测）与本桥接实现同一 ports.go 契约。
package agenttools

import (
	"context"
	"fmt"
	"sync"

	"github.com/WW-AI-Lab/Agent-RPA/internal/orchestrator"
	"github.com/WW-AI-Lab/Agent-RPA/internal/runmodel"
)

// RunManagerBridge 同时实现 ReplayLauncher 与 ApprovalService。
type RunManagerBridge struct {
	rm    *orchestrator.RunManager
	store runmodel.Store

	mu sync.Mutex
	// outputs 暂存 RunFinishedListener 捕获的回放输出（不落 Run 记录、
	// 内存传递）；Submit/Approve 同步驱动到终态，条目在同一调用内取走。
	outputs map[string]map[string]any
}

var (
	_ ReplayLauncher  = (*RunManagerBridge)(nil)
	_ ApprovalService = (*RunManagerBridge)(nil)
)

// NewRunManagerBridge 构造桥接并订阅 Run 终态输出。
func NewRunManagerBridge(rm *orchestrator.RunManager, store runmodel.Store) *RunManagerBridge {
	b := &RunManagerBridge{rm: rm, store: store, outputs: make(map[string]map[string]any)}
	rm.AddRunFinishedListener(func(ctx context.Context, run *runmodel.Run, outputs map[string]any) {
		if outputs == nil {
			return
		}
		b.mu.Lock()
		b.outputs[run.RunID] = outputs
		b.mu.Unlock()
	})
	return b
}

func (b *RunManagerBridge) takeOutputs(runID string) map[string]any {
	b.mu.Lock()
	defer b.mu.Unlock()
	out := b.outputs[runID]
	delete(b.outputs, runID)
	return out
}

// RunSkill 实现 ReplayLauncher：经 Run Manager 发起 replay Run。
func (b *RunManagerBridge) RunSkill(ctx context.Context, req RunSkillRequest) (*RunOutcome, error) {
	skillRef := req.SkillRef
	if req.Version != "" {
		// Run 记录以版本限定引用留痕；版本内容解析归回放适配层。
		skillRef = req.SkillRef + "@" + req.Version
	}
	run, err := b.rm.Submit(ctx, orchestrator.ExecRequest{
		RunID:    req.RunID,
		Mode:     runmodel.ModeReplay,
		SkillRef: skillRef,
		Inputs:   req.Inputs,
		Tier:     req.Tier,
		Identity: runmodel.Identity{Profile: req.Identity},
		Origin:   orchestrator.OriginManual,
	})
	if err != nil {
		return nil, err
	}
	return b.outcomeFor(ctx, run), nil
}

// Approve 实现 ApprovalService 的恢复分支。comment 的 ESCALATION 留痕通道
// 待 orchestration 处置接口扩展（design Open Questions），当前工具层留痕。
func (b *RunManagerBridge) Approve(ctx context.Context, runID, comment string) (*ApprovalOutcome, error) {
	run, err := b.rm.Approve(ctx, runID)
	if err != nil {
		return nil, b.notPending(ctx, runID, err)
	}
	out := &ApprovalOutcome{
		RunID:   runID,
		Resumed: true,
		Status:  string(run.Status),
		Reason:  lastTransitionReason(run),
	}
	return out, nil
}

// Reject 实现 ApprovalService 的终止分支。
func (b *RunManagerBridge) Reject(ctx context.Context, runID, comment string) (*ApprovalOutcome, error) {
	run, err := b.rm.Reject(ctx, runID)
	if err != nil {
		return nil, b.notPending(ctx, runID, err)
	}
	return &ApprovalOutcome{
		RunID:   runID,
		Resumed: false,
		Status:  string(run.Status),
		Reason:  lastTransitionReason(run),
	}, nil
}

// notPending 把 ErrRunNotPaused 换算为工具面结构化错误（附当前状态）。
func (b *RunManagerBridge) notPending(ctx context.Context, runID string, cause error) error {
	notPending := &ErrNotPending{RunID: runID}
	if run, err := b.store.GetRun(ctx, runID); err == nil {
		notPending.CurrentStatus = string(run.Status)
	}
	return fmt.Errorf("%w（%v）", notPending, cause)
}

// outcomeFor 把 Run 记录投影为工具面归一化结局（result/token_cost/
// heal_events 从 Run 记录与 HEAL_EVENT 持久化读取，spec「高层工具 run_skill」）。
func (b *RunManagerBridge) outcomeFor(ctx context.Context, run *runmodel.Run) *RunOutcome {
	outcome := &RunOutcome{
		RunID:     run.RunID,
		Status:    string(run.Status),
		Reason:    lastTransitionReason(run),
		Outputs:   b.takeOutputs(run.RunID),
		TokenCost: run.TokenCost,
	}
	if events, err := b.store.ListHealEvents(ctx, run.RunID); err == nil {
		for _, ev := range events {
			outcome.HealEvents = append(outcome.HealEvents, HealEvent{
				Step:           ev.Step,
				Level:          string(ev.Level),
				Outcome:        string(ev.Outcome),
				SkillChangeRef: ev.SkillChangeRef,
				Tokens:         ev.TokenCost,
			})
		}
	}
	if run.Status == runmodel.StatusNeedsHuman {
		info := &EscalationInfo{Kind: string(runmodel.EscalationNeedsHuman)}
		if escs, err := b.store.ListEscalations(ctx, runmodel.EscalationFilter{RunID: run.RunID}); err == nil && len(escs) > 0 {
			last := escs[len(escs)-1]
			info.Kind = string(last.Kind)
			info.Reason = last.Reason
			info.Action = last.ContextRef
		}
		outcome.Escalation = info
	}
	return outcome
}

// lastTransitionReason 取 Run 最近一次状态迁移的原因（结构化明细来源）。
func lastTransitionReason(run *runmodel.Run) string {
	if len(run.Transitions) == 0 {
		return ""
	}
	return run.Transitions[len(run.Transitions)-1].Reason
}
