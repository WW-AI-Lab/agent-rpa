package main

import (
	"context"
	"fmt"
	"reflect"
	"sync"

	"github.com/WW-AI-Lab/Agent-RPA/internal/batch"
	"github.com/WW-AI-Lab/Agent-RPA/internal/orchestrator"
	"github.com/WW-AI-Lab/Agent-RPA/internal/runmodel"
	"github.com/WW-AI-Lab/Agent-RPA/pkg/skillpkg"
)

// batchQueueAdapter 把 batch 的消费者侧窄端口适配到治理面 Work Queue。
// 它只维护行关联账：队列的幂等/重试/退避/身份分片仍由 WorkQueue 拥有。
// WorkQueue 每身份串行，因此同一身份内可按实际消费顺序把 Run 回填到行。
type batchQueueAdapter struct {
	queue      *orchestrator.WorkQueue
	runs       runmodel.Store
	skills     batch.SkillReader
	maxRetries int
	apply      func(context.Context, batch.RowOutcome)

	mu        sync.Mutex
	seq       int64
	pending   map[runmodel.Identity][]*pendingBatchItem
	approvals map[string]*pendingBatchItem // run_id -> 挂起行
}

type pendingBatchItem struct {
	item     batch.WorkItem
	identity runmodel.Identity
	seq      int64
	attempts int
}

func newBatchQueueAdapter(q *orchestrator.WorkQueue, runs runmodel.Store, skills batch.SkillReader, maxRetries int) *batchQueueAdapter {
	if maxRetries <= 0 {
		maxRetries = 3 // 与 orchestrator.QueueConfig 缺省一致。
	}
	return &batchQueueAdapter{
		queue: q, runs: runs, skills: skills, maxRetries: maxRetries,
		pending:   make(map[runmodel.Identity][]*pendingBatchItem),
		approvals: make(map[string]*pendingBatchItem),
	}
}

func (a *batchQueueAdapter) SetOutcomeSink(fn func(context.Context, batch.RowOutcome)) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.apply = fn
}

func (a *batchQueueAdapter) Enqueue(ctx context.Context, item batch.WorkItem) (bool, error) {
	meta, err := a.skillMeta(ctx, item.SkillRef)
	if err != nil {
		return false, err
	}
	identity := runmodel.Identity{Profile: item.IdentityProfile, Seed: item.IdentityProfile}
	if identity.Profile == "" {
		identity = runmodel.Identity{Profile: "default", Seed: "default"}
	}
	ok := a.queue.Enqueue(orchestrator.WorkItem{
		SkillRef:    item.SkillRef,
		Inputs:      item.Inputs,
		Priority:    item.Priority,
		BusinessKey: item.BusinessKey,
		Identity:    identity,
		Tier:        meta.Manifest.DefaultTier,
		Domain:      meta.Manifest.Site,
	})
	if !ok {
		return false, nil
	}
	a.mu.Lock()
	a.seq++
	a.pending[identity] = append(a.pending[identity], &pendingBatchItem{
		item: item, identity: identity, seq: a.seq,
	})
	a.mu.Unlock()
	return true, nil
}

func (a *batchQueueAdapter) PendingRows(_ context.Context, batchID string) ([]string, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	var rows []string
	for _, shard := range a.pending {
		for _, p := range shard {
			if p.item.BatchID == batchID {
				rows = append(rows, p.item.RowID)
			}
		}
	}
	for _, p := range a.approvals {
		if p.item.BatchID == batchID {
			rows = append(rows, p.item.RowID)
		}
	}
	return rows, nil
}

// Drain 驱动治理面队列，并在每轮队列清空后对账 NeedsHuman Run。审批挂起
// 不会触发 RunFinishedListener；对账后回填 NeedsApproval/HardBlock，Dispatcher
// 可继续下发不受审批阻塞的行。若回填产生新队列项则进入下一轮。
func (a *batchQueueAdapter) Drain(ctx context.Context) error {
	for {
		if err := a.queue.Drain(ctx); err != nil {
			return err
		}
		if err := a.reconcilePaused(ctx); err != nil {
			return err
		}
		if a.queue.Len() == 0 {
			return nil
		}
	}
}

// OnRunFinished 接到 RunManager 的终态回调。失败 attempt 在 Work Queue 内
// 尚可能退避重试，只有超过队列 retry 上限才回填 failed；成功立即回填。
func (a *batchQueueAdapter) OnRunFinished(ctx context.Context, run *runmodel.Run, outputs map[string]any) {
	a.mu.Lock()
	p := a.currentLocked(run)
	if p == nil {
		p = a.approvals[run.RunID]
		delete(a.approvals, run.RunID)
	}
	if p == nil {
		a.mu.Unlock()
		return
	}

	terminal := run.Status == runmodel.StatusSucceeded
	if terminal {
		a.removeLocked(p)
	} else {
		p.attempts++
		if p.attempts > a.maxRetries {
			terminal = true
			a.removeLocked(p)
		} else {
			a.rotateLocked(p)
		}
	}
	sink := a.apply
	a.mu.Unlock()
	if !terminal || sink == nil {
		return
	}
	sink(ctx, a.outcome(ctx, p, run, outputs))
}

func (a *batchQueueAdapter) reconcilePaused(ctx context.Context) error {
	runs, err := a.runs.ListRuns(ctx, runmodel.RunFilter{Status: runmodel.StatusNeedsHuman})
	if err != nil {
		return err
	}
	for _, run := range runs {
		a.mu.Lock()
		if a.approvals[run.RunID] != nil {
			a.mu.Unlock()
			continue
		}
		p := a.findLocked(run)
		if p == nil {
			a.mu.Unlock()
			continue
		}
		a.removeLocked(p)
		a.approvals[run.RunID] = p
		sink := a.apply
		a.mu.Unlock()

		if sink == nil {
			continue
		}
		out := a.outcome(ctx, p, run, nil)
		escs, err := a.runs.ListEscalations(ctx, runmodel.EscalationFilter{RunID: run.RunID})
		if err != nil {
			return err
		}
		out.NeedsApproval = true
		for _, esc := range escs {
			if esc.Kind == runmodel.EscalationNeedsHuman {
				out.NeedsApproval = false
				out.HardBlock = true
				break
			}
		}
		sink(ctx, out)
	}
	return nil
}

func (a *batchQueueAdapter) outcome(ctx context.Context, p *pendingBatchItem, run *runmodel.Run, outputs map[string]any) batch.RowOutcome {
	out := batch.RowOutcome{
		BatchID: p.item.BatchID, RowID: p.item.RowID, RunID: run.RunID,
		Succeeded: run.Status == runmodel.StatusSucceeded, Reason: lastRunReason(run),
		Outputs: outputs, TokenCost: run.TokenCost,
	}
	if events, err := a.runs.ListHealEvents(ctx, run.RunID); err == nil {
		out.Healed = len(events) > 0
		for _, ev := range events {
			out.HealTokens += ev.TokenCost
		}
	}
	return out
}

func (a *batchQueueAdapter) currentLocked(run *runmodel.Run) *pendingBatchItem {
	shard := a.pending[run.Identity]
	// batch Dispatcher 当前所有项 priority=0；仍按 Work Queue 的高优先级、
	// 同级入队序规则挑选，保持适配器对未来 priority 调用方兼容。
	var best *pendingBatchItem
	for _, p := range shard {
		if p.item.SkillRef != run.SkillRef || !reflect.DeepEqual(p.item.Inputs, run.Inputs) {
			continue
		}
		if best == nil || p.item.Priority > best.item.Priority ||
			(p.item.Priority == best.item.Priority && p.seq < best.seq) {
			best = p
		}
	}
	return best
}

func (a *batchQueueAdapter) findLocked(run *runmodel.Run) *pendingBatchItem {
	return a.currentLocked(run)
}

func (a *batchQueueAdapter) removeLocked(target *pendingBatchItem) {
	shard := a.pending[target.identity]
	for i, p := range shard {
		if p == target {
			a.pending[target.identity] = append(shard[:i], shard[i+1:]...)
			return
		}
	}
}

func (a *batchQueueAdapter) rotateLocked(target *pendingBatchItem) {
	shard := a.pending[target.identity]
	for i, p := range shard {
		if p == target {
			a.pending[target.identity] = append(append(shard[:i], shard[i+1:]...), p)
			return
		}
	}
}

func (a *batchQueueAdapter) skillMeta(ctx context.Context, skillRef string) (*skillpkg.SkillPackage, error) {
	versions, err := a.skills.ListVersions(ctx, skillRef)
	if err != nil {
		return nil, err
	}
	for i := len(versions) - 1; i >= 0; i-- {
		if versions[i].Status != skillpkg.StatusPublished {
			continue
		}
		pkg, err := skillpkg.Parse(versions[i].Document)
		if err != nil {
			return nil, fmt.Errorf("batch adapter: parse %s@%s: %w", skillRef, versions[i].Version, err)
		}
		return pkg, nil
	}
	return nil, fmt.Errorf("batch adapter: skill %s has no published version", skillRef)
}

func lastRunReason(run *runmodel.Run) string {
	if n := len(run.Transitions); n > 0 {
		return run.Transitions[n-1].Reason
	}
	return string(run.Status)
}
