// recovery.go 实现崩溃恢复续跑（tasks 2.2，spec「崩溃恢复续跑」，SC5）：
// 重启时经 runmodel.Store.ListRecoverable 枚举全部非终态 Run，可续跑者从
// 检查点恢复（检查点进度传给回放入口，不重复已完成步，design D5），
// 不可续跑者（会话不可重建）安全收尾为 Failed 并记录原因——不留幽灵运行态。
package orchestrator

import (
	"context"
	"fmt"

	"github.com/WW-AI-Lab/Agent-RPA/internal/runmodel"
)

// RecoveryOutcome 汇总一次崩溃恢复的处置结果（run_id 分类），供装配层
// 与观测消费。
type RecoveryOutcome struct {
	// Resumed：会话重建成功、已从检查点续跑到某个结局的 Run。
	Resumed []string
	// Finalized：无法续跑、被安全收尾为 Failed/Rejected 的 Run。
	Finalized []string
	// Paused：重新登记为 NeedsHuman 暂停、等待审批处置的 Run。
	Paused []string
}

// Recover 枚举并处置全部未完成 Run。逐个顺序处理：恢复期以正确性优先，
// 并发恢复对崩溃后的低频路径无收益且使会话计数更难验证。
func (m *RunManager) Recover(ctx context.Context) (*RecoveryOutcome, error) {
	runs, err := m.store.ListRecoverable(ctx)
	if err != nil {
		return nil, fmt.Errorf("orchestrator: 枚举待恢复 Run 失败: %w", err)
	}
	out := &RecoveryOutcome{}
	for _, run := range runs {
		req := requestFromRun(run)
		switch run.Status {
		case runmodel.StatusQueued:
			// 崩溃发生在准入前：从准入起重走生命周期（无旁路）。
			m.execute(ctx, run, req)
			if run.Status == runmodel.StatusNeedsHuman {
				out.Paused = append(out.Paused, run.RunID)
			} else if run.Status == runmodel.StatusRejected {
				out.Finalized = append(out.Finalized, run.RunID)
			} else {
				out.Resumed = append(out.Resumed, run.RunID)
			}

		case runmodel.StatusAdmitted:
			// 已准入未开跑：不重复准入，直接进入执行。
			m.transition(ctx, run, runmodel.StatusRunning, "崩溃恢复：已准入，恢复执行")
			m.classifyResume(ctx, run, req, out)

		case runmodel.StatusRunning:
			m.classifyResume(ctx, run, req, out)

		case runmodel.StatusHealing:
			// 崩溃使进程内自愈上下文丢失：回到 Running 从检查点重放，
			// 失败步会再次触发自愈（自愈编排归 self-heal，不在此重建）。
			m.transition(ctx, run, runmodel.StatusRunning, "崩溃恢复：自愈上下文丢失，从检查点续跑")
			m.classifyResume(ctx, run, req, out)

		case runmodel.StatusNeedsHuman:
			// 审批点暂停是合法驻留态：重新登记等待处置即可。原会话已随
			// 进程消失（lease=nil），Approve 时再按身份申请，暂停期不占配额。
			m.reattachPaused(ctx, run, req)
			out.Paused = append(out.Paused, run.RunID)
		}
	}
	return out, nil
}

// classifyResume 尝试重建会话续跑并把结果归类：会话不可重建即不可续跑，
// 安全收尾为 Failed（spec「不可恢复 Run 安全收尾」）。
func (m *RunManager) classifyResume(ctx context.Context, run *runmodel.Run, req ExecRequest, out *RecoveryOutcome) {
	lease, err := m.broker.Acquire(ctx, AcquireRequest{
		RunID:    run.RunID,
		SkillRef: run.SkillRef,
		Domain:   req.Domain,
		Identity: run.Identity,
		Tier:     run.Tier,
	})
	if err != nil {
		m.finish(ctx, run, nil, runmodel.StatusFailed, "崩溃恢复失败：会话不可重建: "+err.Error(), nil)
		out.Finalized = append(out.Finalized, run.RunID)
		return
	}
	// 检查点进度传给回放入口：已完成的副作用步骤不重复执行（design D5）。
	m.runReplay(ctx, run, req, lease, run.Checkpoint)
	if run.Status == runmodel.StatusNeedsHuman {
		out.Paused = append(out.Paused, run.RunID)
	} else {
		out.Resumed = append(out.Resumed, run.RunID)
	}
}

// reattachPaused 把崩溃前暂停的 Run 重新登记进审批回环，复用其崩溃前的
// pending ESCALATION（处置结果回写要落在同一条记录上，供审计闭环）。
func (m *RunManager) reattachPaused(ctx context.Context, run *runmodel.Run, req ExecRequest) {
	escID := ""
	escs, err := m.store.ListEscalations(ctx, runmodel.EscalationFilter{
		RunID:       run.RunID,
		Disposition: runmodel.DispositionPending,
	})
	if err != nil {
		m.alert("orchestrator: 崩溃恢复查询 ESCALATION 失败（已降级为告警）", err)
	}
	if len(escs) > 0 {
		escID = escs[len(escs)-1].ID
	} else {
		// 崩溃前 ESCALATION 写入丢失：补一条 pending，保证审批回环可闭合。
		esc := &runmodel.Escalation{
			ID:          m.newID("esc"),
			RunID:       run.RunID,
			Kind:        runmodel.EscalationNeedsHuman,
			Reason:      "崩溃恢复补登：原升级记录缺失",
			At:          m.now(),
			Disposition: runmodel.DispositionPending,
		}
		m.recorder.RecordEscalation(ctx, esc)
		escID = esc.ID
	}

	m.mu.Lock()
	m.paused[run.RunID] = &pausedRun{
		run:          run,
		req:          req,
		lease:        nil,
		escalationID: escID,
		checkpoint:   run.Checkpoint,
	}
	m.mu.Unlock()
}

// requestFromRun 从持久化 Run 记录重建执行请求。Domain/HighRisk 未持久化
// （请求上下文字段），恢复路径以零值传给准入/会话端口——端口契约已声明
// 该场景（ports.go）。
func requestFromRun(run *runmodel.Run) ExecRequest {
	return ExecRequest{
		RunID:    run.RunID,
		Mode:     run.Mode,
		SkillRef: run.SkillRef,
		Inputs:   run.Inputs,
		Tier:     run.Tier,
		Identity: run.Identity,
		Origin:   OriginRecovery,
	}
}
