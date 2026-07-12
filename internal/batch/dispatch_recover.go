// dispatch_recover.go 实现断点续跑与对账（tasks 4.3，spec batch-execution
// 「批次簿记与断点续跑」，design Risks「簿记与队列/Run 状态在崩溃窗口不
// 一致」）：恢复以簿记为准——终态行绝不重复执行；pending 且队列无对应项
// 的行经流控窗口重新入队；running（进程中断时在途）行按 Run 存活状态对账，
// Run 不可查/已终结但回执丢失时重入队，下游业务键/Run 幂等兜底重复副作用
// （R13）。
package batch

import (
	"context"
	"fmt"

	"github.com/WW-AI-Lab/Agent-RPA/internal/runmodel"
)

// Recover 在进程重启/人工恢复后对账并继续批次：枚举簿记非终态行、与队列
// 在途项对照重建内存流控状态，随后按窗口继续下发（恢复后仍受 dry-run
// 门槛与滑动窗口约束）。paused/stopped/completed 批次不自动续跑——paused
// 等 Resume 人工处置、stopped 等用户决策、completed 无事可做。
func (d *Dispatcher) Recover(ctx context.Context, batchID string) error {
	d.mu.Lock()
	defer d.mu.Unlock()

	b, err := d.store.GetBatch(ctx, batchID)
	if err != nil {
		return err
	}
	st := d.resetState(batchID)
	switch b.Status {
	case BatchPaused:
		st.paused = true
		return nil
	case BatchStopped, BatchCompleted:
		return nil
	}

	queued, err := d.queue.PendingRows(ctx, batchID)
	if err != nil {
		return fmt.Errorf("batch: 对账读取队列在途项: %w", err)
	}
	inQueue := make(map[string]bool, len(queued))
	for _, id := range queued {
		inQueue[id] = true
	}

	// ListNonTerminalRows 只回非终态行：终态行天然不进对账、不重复执行
	//（spec「中断后从未完成行续跑」）。
	rows, err := d.store.ListNonTerminalRows(ctx, batchID)
	if err != nil {
		return err
	}
	for _, row := range rows {
		switch {
		case inQueue[row.RowID]:
			// 已入队未消费：在途等回执，不重复入队。
			st.inflight[row.RowID] = true
		case row.Status == RowRunning:
			d.reconcileRunningRow(ctx, b, st, row)
		default:
			// pending 且队列无对应项（崩溃窗口：簿记先行已落、入队丢失，
			// 或从未下发）：留给 advance 按窗口/dry-run 门槛重新入队，
			// 业务键幂等兜底"实际已执行过"的重复。
		}
	}
	d.advance(ctx, batchID, st)
	return nil
}

// reconcileRunningRow 对账一条中断时在途的 running 行：Run 仍存活则只重建
// 在途视图（自愈中暂缓下发、审批挂起不阻塞）；Run 不可查或已终结而回执
// 丢失则重入队——重复副作用由业务键/Run 幂等兜底（R13）。
func (d *Dispatcher) reconcileRunningRow(ctx context.Context, b *Batch, st *batchState, row *Row) {
	if row.RunID != "" {
		if run, err := d.runs.GetRun(ctx, row.RunID); err == nil {
			switch {
			case run.Status == runmodel.StatusHealing:
				// 自愈进行中（spec「自愈进行中暂缓同批下发」的恢复半边）。
				st.inflight[row.RowID] = true
				st.healing[row.RowID] = true
				return
			case run.Status == runmodel.StatusNeedsHuman:
				// 人工/审批挂起：等处置回执，不阻塞其余行。
				st.approval[row.RowID] = true
				return
			case !run.Status.Terminal():
				// Run 存活消费中：等回执。
				st.inflight[row.RowID] = true
				return
			}
		}
	}
	d.dispatchRow(ctx, b, st, row)
}
