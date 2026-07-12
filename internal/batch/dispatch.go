// dispatch.go 实现行→工作项映射与下发流控（tasks 4.2/4.4，spec batch-execution
// 「行到工作项映射与 Work Queue 消费边界」「失败隔离与硬风控暂停」「一次修复
// 全批受益」「批量自愈边界与预算硬上限（R12）」，design D2/D4/D8）。
//
// 边界（design D2 判别式）：本文件只决定"何时把哪些行放进队列"——滑动窗口
// 分段、dry-run 门槛、自愈期暂缓、硬风控暂停、预算护栏装配；队列决定"怎么
// 可靠地消费"（幂等/退避/身份分片归 orchestration）。零自建重试/退避/幂等
// 执行：入队失败只告警搁置交 Recover 对账，绝不 sleep/自旋重试同一行。
//
// 崩溃窗口一致性（design Risks）：每行"簿记先行"——pending 与预记版本落库
// 之后才入队；恢复时以簿记为准对账（dispatch_recover.go），业务键幂等兜底
// 重复副作用（R13）。
package batch

import (
	"context"
	"errors"
	"fmt"
	"sync"

	"github.com/WW-AI-Lab/Agent-RPA/pkg/skillpkg"
)

// DefaultWindowSize 是滑动窗口的保守缺省段大小（WindowSize == 0 时取用）：
// 窗口越小、自愈期重复烧 Token 的暴露面越小（R12），10 是吞吐与风险的
// 折中初值。
const DefaultWindowSize = 10

// DispatcherConfig 是 Dispatcher 的构造注入面：全部外部能力经 ports.go
// 冻结接口注入（fake 先行，真实实现由 daemon 装配层适配，tasks 6.2）。
type DispatcherConfig struct {
	Store       Store
	Enqueuer    Enqueuer
	RunReader   RunReader
	SkillReader SkillReader
	Escalate    EscalateFunc
	Alert       AlertFunc
	// Budget 是该批次的自愈预算账目（budget.go，批次级 R12 硬上限）。
	Budget *BudgetAccount
	// Columns 是批次创建期锚定的列模型（Batch.Fingerprint 对应），行下发
	// 前的版本兼容性防御校验以此为基准（design Risks：批次执行中技能
	// 升版语义漂移）。
	Columns *ColumnSet
	// WindowSize 是滑动窗口段大小；0 取 DefaultWindowSize。
	WindowSize int
}

// Dispatcher 是单批次的下发流控单点（design「Boundaries」：单批次内下发
// 决策顺序执行）：Budget 与 Columns 都是批次级状态，一个批次一个实例。
type Dispatcher struct {
	store    Store
	queue    Enqueuer
	runs     RunReader
	skills   SkillReader
	escalate EscalateFunc
	alert    AlertFunc
	budget   *BudgetAccount
	columns  *ColumnSet
	window   int

	mu     sync.Mutex
	states map[string]*batchState
}

// batchState 是批次的内存流控状态：只承载"下发决策"所需的在途视图，
// 行状态真理源始终是簿记（崩溃后经 Recover 从簿记+队列对账重建）。
type batchState struct {
	// inflight 是已入队待回执的行（阻塞下一段：段内行全部到终态才放行）。
	inflight map[string]bool
	// healing 是自愈进行中的行（暂缓同批下发，design D4）。
	healing map[string]bool
	// approval 是审批点挂起的行（等待审批回执，不阻塞其余行，R13）。
	approval map[string]bool
	// deferred 是入队/簿记失败被搁置的行：只由 Recover 对账重试，
	// 本进程内绝不自动重试（零自建重试语义）。
	deferred map[string]bool
	// settled 是已收到终态回执或已被本地确定性判终态的行。簿记写入
	// 失败时仍保留该进程内事实，避免 advance 因数据库中的旧 pending
	// 状态立即重复下发、从而改变已完成回放的执行结果。
	settled map[string]bool
	// rrIndex 是批次身份池轮转游标（行未指定 _identity 时分配）。
	rrIndex int
	// paused 表示硬风控整批暂停（Resume 人工处置后解除）。
	paused bool
}

func newBatchState() *batchState {
	return &batchState{
		inflight: map[string]bool{},
		healing:  map[string]bool{},
		approval: map[string]bool{},
		deferred: map[string]bool{},
		settled:  map[string]bool{},
	}
}

// NewDispatcher 构造下发流控器；必备依赖缺失立即报错（装配期错误不留到
// 运行期）。Escalate/Alert 缺省为空操作。
func NewDispatcher(cfg DispatcherConfig) (*Dispatcher, error) {
	switch {
	case cfg.Store == nil:
		return nil, errors.New("batch: NewDispatcher 缺少 Store")
	case cfg.Enqueuer == nil:
		return nil, errors.New("batch: NewDispatcher 缺少 Enqueuer")
	case cfg.RunReader == nil:
		return nil, errors.New("batch: NewDispatcher 缺少 RunReader")
	case cfg.SkillReader == nil:
		return nil, errors.New("batch: NewDispatcher 缺少 SkillReader")
	case cfg.Budget == nil:
		return nil, errors.New("batch: NewDispatcher 缺少预算账目")
	case cfg.Columns == nil:
		return nil, errors.New("batch: NewDispatcher 缺少批次锚定列模型")
	}
	escalate := cfg.Escalate
	if escalate == nil {
		escalate = func(EscalationEvent) {}
	}
	alert := cfg.Alert
	if alert == nil {
		alert = func(string, error) {}
	}
	window := cfg.WindowSize
	if window <= 0 {
		window = DefaultWindowSize
	}
	return &Dispatcher{
		store:    cfg.Store,
		queue:    cfg.Enqueuer,
		runs:     cfg.RunReader,
		skills:   cfg.SkillReader,
		escalate: escalate,
		alert:    alert,
		budget:   cfg.Budget,
		columns:  cfg.Columns,
		window:   window,
		states:   map[string]*batchState{},
	}, nil
}

// Start 启动批次下发：从簿记行序下发第一段（DryRunRows > 0 时先下发前 N 行
// 进入 dry-run 门槛，design D7）。
func (d *Dispatcher) Start(ctx context.Context, batchID string) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	if _, err := d.store.GetBatch(ctx, batchID); err != nil {
		return err
	}
	st := d.resetState(batchID)
	d.advance(ctx, batchID, st)
	return nil
}

// Resume 在硬风控暂停被人工处置后恢复批次：批次状态回到可下发相位
// （dry-run 未完成回 dry_run，否则 running），随后复用断点续跑对账从
// 未完成行继续（spec「失败隔离与硬风控暂停」恢复 scenario）。
func (d *Dispatcher) Resume(ctx context.Context, batchID string) error {
	d.mu.Lock()
	b, err := d.store.GetBatch(ctx, batchID)
	if err != nil {
		d.mu.Unlock()
		return err
	}
	if b.Status == BatchPaused {
		rows, err := d.store.ListRows(ctx, batchID)
		if err != nil {
			d.mu.Unlock()
			return err
		}
		want := BatchRunning
		if n := dryRunCount(b, len(rows)); n > 0 {
			for _, r := range rows[:n] {
				if !r.Status.Terminal() {
					want = BatchDryRun
					break
				}
			}
		}
		if err := d.store.UpdateBatchStatus(ctx, batchID, want); err != nil {
			d.mu.Unlock()
			return err
		}
	}
	d.mu.Unlock()
	return d.Recover(ctx, batchID)
}

// ApplyOutcome 是行回执入口：更新行簿记（状态/run_id/version/reason/
// duration/outputs）并驱动流控推进。簿记写入失败经 AlertFunc 降级告警，
// 不 panic、不改变已完成回放的执行结果（spec「批次簿记与断点续跑」）。
func (d *Dispatcher) ApplyOutcome(ctx context.Context, out RowOutcome) {
	d.mu.Lock()
	defer d.mu.Unlock()
	st := d.state(out.BatchID)

	row, err := d.store.GetRow(ctx, out.BatchID, out.RowID)
	if err != nil {
		d.alert("batch: 回执定位行失败（已降级为告警）", err)
	}

	// apply 把回执事实落簿记；row 不可得时只推进流控不落库（降级语义）。
	apply := func(status RowStatus, reason string) {
		if row == nil {
			return
		}
		if out.RunID != "" {
			row.RunID = out.RunID
		}
		// 实际使用版本以回执为准覆盖预记（混版本批次审计可见）。
		if out.Version != "" {
			row.Version = out.Version
		}
		if out.Duration > 0 {
			row.Duration = out.Duration
		}
		row.Status = status
		row.Reason = reason
		if status == RowSuccess {
			row.Outputs = out.Outputs
			row.Reason = ""
		}
		if err := d.store.UpdateRow(ctx, out.BatchID, row); err != nil {
			d.alert("batch: 行回执落库失败（已降级为告警，不改变执行结果）", err)
		}
	}

	switch {
	case out.HardBlock:
		// 站点级硬风控：整批暂停、停止下发、升级人工；在途行按其 Run
		// 语义收尾（spec「失败隔离与硬风控暂停」）。
		st.paused = true
		apply(RowRunning, out.Reason)
		if err := d.store.UpdateBatchStatus(ctx, out.BatchID, BatchPaused); err != nil {
			d.alert("batch: 硬风控暂停状态落库失败（已降级为告警）", err)
		}
		d.escalate(EscalationEvent{
			BatchID:    out.BatchID,
			Reason:     out.Reason,
			ContextRef: "row=" + out.RowID + " run=" + out.RunID,
		})
		return
	case out.HealingInProgress:
		// 自愈进行中：该行仍在途，且暂缓下一段下发直至自愈终结
		//（design D4：防并发行对同一漂移重复触发自愈烧钱）。
		st.healing[out.RowID] = true
		apply(RowRunning, "")
		return
	case out.NeedsApproval:
		// 审批点挂起：行保持 running 等审批回执，但移出段阻塞集——
		// 不阻塞无需审批的其余行（R13）。
		delete(st.inflight, out.RowID)
		st.approval[out.RowID] = true
		apply(RowRunning, out.Reason)
	case out.Succeeded:
		// heal token 只在终态回执计入账目（防进行中回执重复记账）。
		d.budget.Settle(out.RowID, out.HealTokens)
		d.clearRow(st, out.RowID)
		apply(RowSuccess, "")
	default:
		// 单行失败不阻塞：结构化原因落簿记（含自愈失败/预算耗尽的
		// Reason 透传），其余行照常。
		d.budget.Settle(out.RowID, out.HealTokens)
		d.clearRow(st, out.RowID)
		apply(RowFailed, out.Reason)
	}
	d.advance(ctx, out.BatchID, st)
}

func (d *Dispatcher) clearRow(st *batchState, rowID string) {
	delete(st.inflight, rowID)
	delete(st.healing, rowID)
	delete(st.approval, rowID)
	st.settled[rowID] = true
}

// advance 是流控推进核（调用方须持锁）：评估 dry-run 门槛/完成态，并把
// 在途集合补齐到滑动窗口。已有在途行不阻止补位；只有自愈进行中才冻结
// 未下发段。循环仅在候选同步到终态（skipped/failed）时回环，候选集
// 单调收缩保证终止。
func (d *Dispatcher) advance(ctx context.Context, batchID string, st *batchState) {
	for {
		if st.paused || len(st.healing) > 0 {
			return
		}
		available := d.window - len(st.inflight)
		if available <= 0 {
			return
		}
		b, err := d.store.GetBatch(ctx, batchID)
		if err != nil {
			d.alert("batch: 流控读取批次失败（已降级为告警）", err)
			return
		}
		switch b.Status {
		case BatchPaused, BatchStopped, BatchCompleted:
			return
		}
		rows, err := d.store.ListRows(ctx, batchID)
		if err != nil {
			d.alert("batch: 流控读取行失败（已降级为告警）", err)
			return
		}

		// dry-run 门槛（design D7）：任一 failed 停批不放量（行结果保留、
		// 不重复执行）；全部到终态且无 failed 才放量。skipped 行不产生
		// 执行信号，不算失败也不挡放量。
		scope := rows
		inDryPhase := false
		if n := dryRunCount(b, len(rows)); n > 0 {
			dry := rows[:n]
			for _, r := range dry {
				if r.Status == RowFailed {
					if err := d.store.UpdateBatchStatus(ctx, batchID, BatchStopped); err != nil {
						d.alert("batch: dry-run 停批状态落库失败（已降级为告警）", err)
					}
					return
				}
			}
			for _, r := range dry {
				if !r.Status.Terminal() {
					inDryPhase = true
					break
				}
			}
			if inDryPhase {
				scope = dry
			}
		}

		var candidates []*Row
		for _, r := range scope {
			if r.Status != RowPending {
				continue
			}
			if st.inflight[r.RowID] || st.approval[r.RowID] || st.deferred[r.RowID] || st.settled[r.RowID] {
				continue
			}
			candidates = append(candidates, r)
		}

		if len(candidates) == 0 {
			if allRowsTerminal(rows) {
				if err := d.store.UpdateBatchStatus(ctx, batchID, BatchCompleted); err != nil {
					d.alert("batch: 完成态落库失败（已降级为告警）", err)
				}
			}
			// 其余情形：等待审批/搁置行的后续处置，无事可发。
			return
		}

		want := BatchRunning
		if inDryPhase {
			want = BatchDryRun
		}
		if b.Status != want {
			if err := d.store.UpdateBatchStatus(ctx, batchID, want); err != nil {
				d.alert("batch: 批次相位落库失败（已降级为告警）", err)
			}
		}

		if len(candidates) > available {
			candidates = candidates[:available]
		}
		for _, row := range candidates {
			d.dispatchRow(ctx, b, st, row)
		}
		if len(st.inflight) > 0 {
			return
		}
		// 整段同步到终态（去重 skipped/防御 failed）：回环评估下一段。
	}
}

// dispatchRow 下发单行（调用方须持锁）：版本解析→兼容性防御→护栏装配→
// 簿记先行→入队。每步失败都把行移出候选（failed/skipped/deferred），
// 保证 advance 终止且零自旋重试。
func (d *Dispatcher) dispatchRow(ctx context.Context, b *Batch, st *batchState, row *Row) {
	// 每行 Run 版本解析不 pin（design D4「一次修复全批受益」）：自愈回写
	// 升版发布后，后续行在此处解析到新 published 版本。
	ver, err := ResolvePublished(ctx, d.skills, b.SkillRef)
	if err != nil {
		var npe *NotPublishedError
		if errors.As(err, &npe) {
			// 技能已无可执行版本：确定性失败，不搁置等待。
			d.failRow(ctx, b.BatchID, st, row, err.Error())
			return
		}
		d.alert("batch: 行版本解析失败，行搁置待恢复", err)
		st.deferred[row.RowID] = true
		return
	}
	pkg, err := skillpkg.Parse(ver.Document)
	if err != nil {
		d.failRow(ctx, b.BatchID, st, row,
			fmt.Sprintf("技能文档解析失败（%s@%s）: %v", b.SkillRef, ver.Version, err))
		return
	}

	// 版本 io 与批次列 schema 兼容性防御校验（design Risks：minor/major
	// 升版语义漂移）：指纹相同直接放行；不同则以 Diff 判兼容——不兼容的
	// 行以结构化"模板过期"failed 并告警，绝不静默按旧语义执行。
	cur := DeriveColumnsFromPackage(pkg, ver.Version)
	if cur.Fingerprint != d.columns.Fingerprint {
		if drift := cur.Diff(d.columns.Columns); drift != nil {
			d.alert("batch: 行版本兼容性防御拦截（模板过期）", drift)
			d.failRow(ctx, b.BatchID, st, row, drift.Error())
			return
		}
	}

	// 身份分片归属：行 _identity 别名优先，未指定时批次身份池轮转分配
	//（只透传别名，解引用归 vault，I-5）。
	identity := row.Identity
	if identity == "" && len(b.Identities) > 0 {
		identity = b.Identities[st.rrIndex%len(b.Identities)]
		st.rrIndex++
	}

	// 簿记先行（design Risks 崩溃窗口一致性）：pending 与预记版本落库
	// 之后才入队；写入失败则不入队、搁置交 Recover。
	row.Status = RowPending
	row.Version = ver.Version
	if err := d.store.UpdateRow(ctx, b.BatchID, row); err != nil {
		d.alert("batch: 行簿记先行写入失败，行搁置待恢复", err)
		st.deferred[row.RowID] = true
		return
	}

	// 自愈护栏装配（design D8）：在真正入队前为该行预留批次额度，
	// PerRunTokens 交 self-heal 参数化护栏强制；无剩余额度时禁用认知级。
	// 预留发生在簿记先行之后，未产生 Run 的失败路径会立即释放额度。
	guardrail := d.budget.Reserve(row.RowID)

	ok, err := d.queue.Enqueue(ctx, WorkItem{
		SkillRef:        b.SkillRef,
		Inputs:          row.Inputs,
		BusinessKey:     row.BusinessKey,
		IdentityProfile: identity,
		BatchID:         b.BatchID,
		RowID:           row.RowID,
		Guardrail:       guardrail,
	})
	if err != nil {
		// 零自建重试/退避：入队失败只告警搁置，恢复经 Recover 对账。
		d.budget.Release(row.RowID)
		d.alert("batch: 入队失败，行搁置待恢复", err)
		st.deferred[row.RowID] = true
		return
	}
	if !ok {
		// 业务键已见：队列幂等去重生效（跨重试/续跑/重入队防重复副作用，
		// R13），该行标记 skipped 不再执行。
		row.Status = RowSkipped
		row.Reason = "业务键已执行，经 Work Queue 幂等去重跳过"
		d.budget.Release(row.RowID)
		st.settled[row.RowID] = true
		if err := d.store.UpdateRow(ctx, b.BatchID, row); err != nil {
			d.alert("batch: skipped 行落库失败（已降级为告警）", err)
			st.deferred[row.RowID] = true
		}
		return
	}
	st.inflight[row.RowID] = true
}

func (d *Dispatcher) failRow(ctx context.Context, batchID string, st *batchState, row *Row, reason string) {
	row.Status = RowFailed
	row.Reason = reason
	st.settled[row.RowID] = true
	if err := d.store.UpdateRow(ctx, batchID, row); err != nil {
		d.alert("batch: failed 行落库失败（已降级为告警）", err)
		st.deferred[row.RowID] = true
	}
}

// dryRunCount 返回生效的 dry-run 行数（声明值封顶于总行数；0 = 不做 dry-run）。
func dryRunCount(b *Batch, total int) int {
	n := b.DryRunRows
	if n > total {
		n = total
	}
	if n < 0 {
		n = 0
	}
	return n
}

func allRowsTerminal(rows []*Row) bool {
	for _, r := range rows {
		if !r.Status.Terminal() {
			return false
		}
	}
	return true
}

func (d *Dispatcher) resetState(batchID string) *batchState {
	st := newBatchState()
	d.states[batchID] = st
	return st
}

func (d *Dispatcher) state(batchID string) *batchState {
	st, ok := d.states[batchID]
	if !ok {
		st = newBatchState()
		d.states[batchID] = st
	}
	return st
}
