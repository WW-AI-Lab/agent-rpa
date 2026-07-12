package batch

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"

	"github.com/WW-AI-Lab/Agent-RPA/pkg/skillpkg"
)

type dispatchTestEnv struct {
	ctx    context.Context
	store  Store
	reader *fakeSkillReader
	queue  *fakeEnqueuer
	runs   *fakeRunReader
	d      *Dispatcher
	alerts []string
}

// dispatchEnv 与下方 helper 是 dispatch_recover_test.go 的共享夹具。恢复
// 测试与调度测试共用真实内存 SQLite、fake 端口，避免第二套行为模型。
type dispatchEnv struct {
	ctx     context.Context
	store   Store
	queue   *fakeEnqueuer
	runs    *fakeRunReader
	skills  *fakeSkillReader
	budget  *BudgetAccount
	cols    *ColumnSet
	d       *Dispatcher
	alerts  []string
	batchID string
}

func dispatchBatch(batchID string, dryRunRows int, identities []string) *Batch {
	return &Batch{
		BatchID: batchID, SkillRef: testSkill, Status: BatchCreated,
		DryRunRows: dryRunRows, Identities: identities,
		HealBudgetTokens: 10_000,
	}
}

func dispatchRowFixture(rowID, businessKey string) *Row {
	return &Row{
		RowID: rowID,
		Inputs: map[string]any{
			"query": fmt.Sprintf("query-%s", rowID),
			"topN":  float64(10),
		},
		BusinessKey: businessKey,
		Status:      RowPending,
	}
}

func successOutcome(rowID string) RowOutcome {
	return RowOutcome{
		BatchID: "b1", RowID: rowID, RunID: "run-" + rowID,
		Version: "1.0.0", Succeeded: true,
	}
}

func newDispatchEnv(t *testing.T, b *Batch, rows []*Row, window int) *dispatchEnv {
	t.Helper()
	ctx := context.Background()
	store := openTestStore(t)
	reader := newFakeSkillReader()
	reader.add(testSkill, "1.0.0", skillpkg.StatusPublished,
		testSkillDoc(t, testSkill, "1.0.0", searchInputs(), nil, nil))
	cols, err := DeriveColumns(ctx, reader, testSkill)
	if err != nil {
		t.Fatalf("DeriveColumns: %v", err)
	}
	b.Fingerprint = cols.Fingerprint
	if err := store.CreateBatch(ctx, b); err != nil {
		t.Fatalf("CreateBatch: %v", err)
	}
	if err := store.PutRows(ctx, b.BatchID, rows); err != nil {
		t.Fatalf("PutRows: %v", err)
	}
	queue := newFakeEnqueuer()
	runs := newFakeRunReader()
	budget := NewBudgetAccount(b.HealBudgetTokens, len(rows))
	env := &dispatchEnv{
		ctx: ctx, store: store, queue: queue, runs: runs, skills: reader,
		budget: budget, cols: cols, batchID: b.BatchID,
	}
	d, err := NewDispatcher(DispatcherConfig{
		Store: store, Enqueuer: queue, RunReader: runs, SkillReader: reader,
		Budget: budget, Columns: cols, WindowSize: window,
		Alert: func(msg string, err error) {
			env.alerts = append(env.alerts, msg+": "+err.Error())
		},
	})
	if err != nil {
		t.Fatalf("NewDispatcher: %v", err)
	}
	env.d = d
	return env
}

func (e *dispatchEnv) enqueuedRowIDs() []string {
	e.queue.mu.Lock()
	defer e.queue.mu.Unlock()
	ids := make([]string, 0, len(e.queue.items))
	for _, item := range e.queue.items {
		ids = append(ids, item.RowID)
	}
	return ids
}

func (e *dispatchEnv) consume() { e.queue.take() }

func (e *dispatchEnv) batchStatus() BatchStatus {
	b, err := e.store.GetBatch(e.ctx, e.batchID)
	if err != nil {
		return ""
	}
	return b.Status
}

func (e *dispatchEnv) row(rowID string) *Row {
	r, _ := e.store.GetRow(e.ctx, e.batchID, rowID)
	return r
}

func newDispatchTestEnv(t *testing.T, rowCount, window int, budgetTokens int64) *dispatchTestEnv {
	t.Helper()
	ctx := context.Background()
	store := openTestStore(t)
	reader := newFakeSkillReader()
	reader.add(testSkill, "1.0.0", skillpkg.StatusPublished,
		testSkillDoc(t, testSkill, "1.0.0", searchInputs(), nil, nil))
	columns, err := DeriveColumns(ctx, reader, testSkill)
	if err != nil {
		t.Fatalf("DeriveColumns: %v", err)
	}
	b := sampleBatch("dispatch-batch")
	b.DryRunRows = 0
	b.HealBudgetTokens = budgetTokens
	b.Identities = []string{"acct-a", "acct-b"}
	if err := store.CreateBatch(ctx, b); err != nil {
		t.Fatalf("CreateBatch: %v", err)
	}
	rows := make([]*Row, 0, rowCount)
	for i := 1; i <= rowCount; i++ {
		r := sampleRowRecord(fmt.Sprint(i), i+2)
		r.Inputs["query"] = fmt.Sprintf("query-%d", i)
		r.BusinessKey = fmt.Sprintf("key-%d", i)
		r.Identity = ""
		rows = append(rows, r)
	}
	if err := store.PutRows(ctx, b.BatchID, rows); err != nil {
		t.Fatalf("PutRows: %v", err)
	}

	queue := newFakeEnqueuer()
	runs := newFakeRunReader()
	env := &dispatchTestEnv{ctx: ctx, store: store, reader: reader, queue: queue, runs: runs}
	d, err := NewDispatcher(DispatcherConfig{
		Store: store, Enqueuer: queue, RunReader: runs, SkillReader: reader,
		Budget: NewBudgetAccount(budgetTokens, rowCount), Columns: columns,
		WindowSize: window,
		Alert: func(msg string, err error) {
			env.alerts = append(env.alerts, msg+": "+err.Error())
		},
	})
	if err != nil {
		t.Fatalf("NewDispatcher: %v", err)
	}
	env.d = d
	return env
}

func (e *dispatchTestEnv) outcome(item WorkItem, succeeded bool, reason string) {
	e.d.ApplyOutcome(e.ctx, RowOutcome{
		BatchID: item.BatchID, RowID: item.RowID,
		RunID: "run-" + item.RowID, Version: "1.0.0",
		Succeeded: succeeded, Reason: reason,
	})
}

// TestDispatcherMapsRowsAndUsesSlidingWindow 覆盖 4.2 的工作项形状、业务键
// 透传、身份分配与滑动窗口。Dispatcher 只调用 Enqueue；没有消费、重试、
// 退避或准入实现。
func TestDispatcherMapsRowsAndUsesSlidingWindow(t *testing.T) {
	env := newDispatchTestEnv(t, 3, 2, 1_000)
	if err := env.d.Start(env.ctx, "dispatch-batch"); err != nil {
		t.Fatalf("Start: %v", err)
	}
	first := env.queue.take()
	if len(first) != 2 {
		t.Fatalf("首段入队 = %d, want 2", len(first))
	}
	for i, item := range first {
		if item.SkillRef != testSkill || item.RowID != fmt.Sprint(i+1) || item.BatchID != "dispatch-batch" {
			t.Fatalf("工作项关联字段错误: %+v", item)
		}
		if item.Inputs["query"] != fmt.Sprintf("query-%d", i+1) || item.BusinessKey != fmt.Sprintf("key-%d", i+1) {
			t.Fatalf("工作项 inputs/business_key 错误: %+v", item)
		}
		if item.Priority != 0 {
			t.Fatalf("缺省 priority = %d, want 0", item.Priority)
		}
		if item.IdentityProfile != []string{"acct-a", "acct-b"}[i] {
			t.Fatalf("身份轮转错误: %+v", item)
		}
	}

	env.outcome(first[0], true, "")
	second := env.queue.take()
	if len(second) != 1 || second[0].RowID != "3" {
		t.Fatalf("滑动窗口空出一席后应立即补位 row3: %+v", second)
	}
	env.outcome(first[1], false, "单行失败")
	if got := env.queue.take(); len(got) != 0 {
		t.Fatalf("单行失败不应制造额外重试/入队，got %+v", got)
	}
}

func TestDispatcherPausesForHealingAndHardBlockThenResumes(t *testing.T) {
	t.Run("healing pauses only undispatched segment", func(t *testing.T) {
		env := newDispatchTestEnv(t, 2, 1, 1_000)
		if err := env.d.Start(env.ctx, "dispatch-batch"); err != nil {
			t.Fatal(err)
		}
		first := env.queue.take()[0]
		env.d.ApplyOutcome(env.ctx, RowOutcome{
			BatchID: first.BatchID, RowID: first.RowID, RunID: "run-1",
			HealingInProgress: true,
		})
		if got := env.queue.take(); len(got) != 0 {
			t.Fatalf("自愈中不应下发后续段: %v", got)
		}
		env.outcome(first, true, "")
		if got := env.queue.take(); len(got) != 1 || got[0].RowID != "2" {
			t.Fatalf("自愈终结后应恢复下发: %+v", got)
		}
	})

	t.Run("hard block pauses and escalates", func(t *testing.T) {
		env := newDispatchTestEnv(t, 2, 1, 1_000)
		var events []EscalationEvent
		env.d.escalate = func(ev EscalationEvent) { events = append(events, ev) }
		if err := env.d.Start(env.ctx, "dispatch-batch"); err != nil {
			t.Fatal(err)
		}
		first := env.queue.take()[0]
		// 空业务键避免测试 fake 把一次入队误当成已完成副作用；真实幂等
		// 语义由 orchestrator Work Queue 拥有。
		row, _ := env.store.GetRow(env.ctx, "dispatch-batch", "1")
		row.BusinessKey = ""
		if err := env.store.UpdateRow(env.ctx, "dispatch-batch", row); err != nil {
			t.Fatal(err)
		}
		env.d.ApplyOutcome(env.ctx, RowOutcome{
			BatchID: first.BatchID, RowID: first.RowID, RunID: "run-1",
			HardBlock: true, Reason: "captcha wall",
		})
		b, _ := env.store.GetBatch(env.ctx, "dispatch-batch")
		if b.Status != BatchPaused || len(events) != 1 || !strings.Contains(events[0].ContextRef, "row=1") {
			t.Fatalf("硬风控暂停/升级错误: batch=%+v events=%+v", b, events)
		}
		if got := env.queue.take(); len(got) != 0 {
			t.Fatalf("暂停期间不应下发: %v", got)
		}
		if err := env.d.Resume(env.ctx, "dispatch-batch"); err != nil {
			t.Fatalf("Resume: %v", err)
		}
		if got := env.queue.take(); len(got) != 1 || got[0].RowID != "1" {
			t.Fatalf("人工处置后应从未完成行恢复: %+v", got)
		}
	})
}

type countingErrorQueue struct {
	mu    sync.Mutex
	calls int
	err   error
}

func (q *countingErrorQueue) Enqueue(context.Context, WorkItem) (bool, error) {
	q.mu.Lock()
	defer q.mu.Unlock()
	q.calls++
	return false, q.err
}
func (q *countingErrorQueue) PendingRows(context.Context, string) ([]string, error) { return nil, nil }

func TestDispatcherDoesNotRetryQueueFailures(t *testing.T) {
	env := newDispatchTestEnv(t, 1, 1, 100)
	q := &countingErrorQueue{err: errors.New("queue unavailable")}
	env.d.queue = q
	if err := env.d.Start(env.ctx, "dispatch-batch"); err != nil {
		t.Fatal(err)
	}
	q.mu.Lock()
	calls := q.calls
	q.mu.Unlock()
	if calls != 1 {
		t.Fatalf("一次 Start 的 Enqueue 调用 = %d, want 1（零自建重试）", calls)
	}
	if len(env.alerts) != 1 || !strings.Contains(env.alerts[0], "入队失败") {
		t.Fatalf("入队失败应只降级告警: %v", env.alerts)
	}
}

func TestDispatcherRecoverRequeuesOnlyMissingNonTerminalRows(t *testing.T) {
	env := newDispatchTestEnv(t, 3, 3, 1_000)
	r1, _ := env.store.GetRow(env.ctx, "dispatch-batch", "1")
	r1.Status = RowSuccess
	if err := env.store.UpdateRow(env.ctx, "dispatch-batch", r1); err != nil {
		t.Fatal(err)
	}
	r3, _ := env.store.GetRow(env.ctx, "dispatch-batch", "3")
	r3.Status = RowFailed
	if err := env.store.UpdateRow(env.ctx, "dispatch-batch", r3); err != nil {
		t.Fatal(err)
	}
	// row2 已在队列时，对账不重复入队；终态 row1/row3 也不进入对账。
	env.queue.pending["dispatch-batch"] = []string{"2"}
	if err := env.d.Recover(env.ctx, "dispatch-batch"); err != nil {
		t.Fatalf("Recover queued: %v", err)
	}
	if got := env.queue.take(); len(got) != 0 {
		t.Fatalf("已在队列/已终态行不得重复入队: %+v", got)
	}

	// 队列丢失 pending 项时，显式 Recover 对账重入队一次。
	if err := env.d.Recover(env.ctx, "dispatch-batch"); err != nil {
		t.Fatalf("Recover missing: %v", err)
	}
	got := env.queue.take()
	if len(got) != 1 || got[0].RowID != "2" {
		t.Fatalf("仅缺失 pending 行应重入队: %+v", got)
	}
}

type failUpdateStore struct {
	Store
	mu       sync.Mutex
	failNext bool
}

func (s *failUpdateStore) UpdateRow(ctx context.Context, batchID string, row *Row) error {
	s.mu.Lock()
	fail := s.failNext
	s.failNext = false
	s.mu.Unlock()
	if fail {
		return errors.New("injected bookkeeping failure")
	}
	return s.Store.UpdateRow(ctx, batchID, row)
}

func TestOutcomeBookkeepingFailureAlertsButDoesNotRedispatchCompletedRow(t *testing.T) {
	env := newDispatchTestEnv(t, 2, 1, 1_000)
	wrapped := &failUpdateStore{Store: env.store}
	env.d.store = wrapped
	if err := env.d.Start(env.ctx, "dispatch-batch"); err != nil {
		t.Fatal(err)
	}
	first := env.queue.take()[0]
	wrapped.mu.Lock()
	wrapped.failNext = true
	wrapped.mu.Unlock()
	env.outcome(first, true, "")
	got := env.queue.take()
	if len(got) != 1 || got[0].RowID != "2" {
		t.Fatalf("簿记失败后不得立即重复下发已完成 row1，应继续 row2: %+v", got)
	}
	if len(env.alerts) == 0 || !strings.Contains(env.alerts[len(env.alerts)-1], "回执落库失败") {
		t.Fatalf("簿记失败应告警: %v", env.alerts)
	}
}

func TestDispatcherBudgetGuardrailAndVersionResolution(t *testing.T) {
	t.Run("budget exhaustion disables cognitive heal", func(t *testing.T) {
		env := newDispatchTestEnv(t, 2, 1, 100)
		if err := env.d.Start(env.ctx, "dispatch-batch"); err != nil {
			t.Fatal(err)
		}
		first := env.queue.take()[0]
		if first.Guardrail.DisableCognitive || first.Guardrail.PerRunTokens != 100 {
			t.Fatalf("未超限行护栏 = %+v", first.Guardrail)
		}
		env.d.ApplyOutcome(env.ctx, RowOutcome{
			BatchID: first.BatchID, RowID: first.RowID, RunID: "run-1",
			Version: "1.0.0", Succeeded: true, HealTokens: 100,
		})
		second := env.queue.take()[0]
		if !second.Guardrail.DisableCognitive || second.Guardrail.PerRunTokens != 0 {
			t.Fatalf("预算耗尽后必须禁用认知级: %+v", second.Guardrail)
		}
		// fake self-heal 观察到禁用护栏后不发认知请求，直接给出预算耗尽回执。
		env.d.ApplyOutcome(env.ctx, RowOutcome{
			BatchID: second.BatchID, RowID: second.RowID, RunID: "run-2",
			Version: "1.0.0", Reason: "自愈预算耗尽", Succeeded: false,
		})
		row, _ := env.store.GetRow(env.ctx, "dispatch-batch", "2")
		if row.Status != RowFailed || !strings.Contains(row.Reason, "预算耗尽") {
			t.Fatalf("预算耗尽行 = %+v", row)
		}
	})

	t.Run("each row resolves latest published without pinning", func(t *testing.T) {
		env := newDispatchTestEnv(t, 2, 1, 1_000)
		if err := env.d.Start(env.ctx, "dispatch-batch"); err != nil {
			t.Fatal(err)
		}
		first := env.queue.take()[0]
		row1, _ := env.store.GetRow(env.ctx, "dispatch-batch", "1")
		if row1.Version != "1.0.0" {
			t.Fatalf("row1 version = %s", row1.Version)
		}
		env.reader.add(testSkill, "1.0.1", skillpkg.StatusPublished,
			testSkillDoc(t, testSkill, "1.0.1", searchInputs(), nil, nil))
		env.outcome(first, true, "")
		second := env.queue.take()[0]
		if second.RowID != "2" {
			t.Fatalf("second item = %+v", second)
		}
		row2, _ := env.store.GetRow(env.ctx, "dispatch-batch", "2")
		if row2.Version != "1.0.1" {
			t.Fatalf("row2 应解析新 published，got %s", row2.Version)
		}
	})

	t.Run("incompatible published version fails as stale template", func(t *testing.T) {
		env := newDispatchTestEnv(t, 1, 1, 1_000)
		v2 := searchInputs()
		v2["required_new"] = skillpkg.InputSpec{Type: "string", Required: true}
		env.reader.add(testSkill, "2.0.0", skillpkg.StatusPublished,
			testSkillDoc(t, testSkill, "2.0.0", v2, nil, nil))
		if err := env.d.Start(env.ctx, "dispatch-batch"); err != nil {
			t.Fatal(err)
		}
		if got := env.queue.take(); len(got) != 0 {
			t.Fatalf("不兼容行不得入队: %+v", got)
		}
		row, _ := env.store.GetRow(env.ctx, "dispatch-batch", "1")
		if row.Status != RowFailed || !strings.Contains(row.Reason, "模板过期") {
			t.Fatalf("不兼容行 = %+v", row)
		}
		if len(env.alerts) == 0 || !strings.Contains(env.alerts[0], "模板过期") {
			t.Fatalf("版本不兼容应告警: %v", env.alerts)
		}
	})
}
