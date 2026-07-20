// governance_i4_gate_test.go 守护 orchestration-governance 的 I-4 运行时半边
// 与 I-6（change 任务 8.2/8.4）：
//   - 8.2：mode=replay 的 Run token_cost==0 且守门无告警；非零 token 经
//     observability.GateCheck 产生结构化告警并以 heal_events 区分自愈与
//     真违规；批量（Work Queue）正常路径 token_cost 全为 0。
//   - 8.4：无 cognition 依赖、无 LLM 密钥环境下，Run 创建/准入/0 Token 回放/
//     Vault 解引用/observability 留痕全部完整可用；L2/L3 认知需求经 human
//     fallback 落 pending ESCALATION；HEAL_EVENT/ESCALATION 持久化失败降级
//     为告警、不阻塞执行。
//
// 结构性约束：本文件 MUST NOT import github.com/WW-AI-Lab/Agent-RPA/internal/cognition——
// "全程零 LLM 调用"由编译期依赖形状保证（与 governance_isolation_test.go
// 的静态扫描互为双保险），运行时只断言行为结果。
package invariants

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	browsernode "github.com/WW-AI-Lab/Agent-RPA/api/proto"
	"github.com/WW-AI-Lab/Agent-RPA/internal/observability"
	"github.com/WW-AI-Lab/Agent-RPA/internal/orchestrator"
	"github.com/WW-AI-Lab/Agent-RPA/internal/runmodel"
	"github.com/WW-AI-Lab/Agent-RPA/internal/vault"
)

// ---- 第 8 节 A 组共享 fake 端口（gov 前缀防与既有测试符号碰撞）----
// 全部为纯 Go 实现：I-4/I-6 的"无认知"语义由编译期结构保证。
// governance_sc5_sc8_test.go（同包）复用这些 fake。

// govGate 是全通过准入 fake：本文件用例的焦点在回放路径与守门，
// 真实准入语义由 8.5 用例（真实 policy.Engine + invPolicyGate）覆盖。
type govGate struct{}

func (govGate) Admit(context.Context, orchestrator.AdmissionRequest) (orchestrator.AdmissionDecision, error) {
	return orchestrator.AdmissionDecision{Admitted: true}, nil
}

// govLease 记录每个租约的 Release 次数：8.5/8.6 的"恰好释放一次"断言
// 需要按租约计数，总量计数无法发现"漏一个又多释放一个"的抵消泄漏。
type govLease struct {
	broker   *govBroker
	id       string
	released int
}

func (l *govLease) ID() string { return l.id }

func (l *govLease) BrowserSession() (browsernode.BrowserNodeClient, *browsernode.SessionHandle, *browsernode.PageRef) {
	return nil, nil, nil
}

func (l *govLease) Release(context.Context) error {
	l.broker.mu.Lock()
	defer l.broker.mu.Unlock()
	l.released++
	return nil
}

// govBroker 是 session-pool 端口 fake：缺省全部成功；errFor 可按请求注入
// 失败（8.6 不可恢复场景）。
type govBroker struct {
	mu       sync.Mutex
	errFor   func(req orchestrator.AcquireRequest) error
	acquires []orchestrator.AcquireRequest
	leases   []*govLease
}

func (b *govBroker) Acquire(_ context.Context, req orchestrator.AcquireRequest) (orchestrator.SessionLease, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.acquires = append(b.acquires, req)
	if b.errFor != nil {
		if err := b.errFor(req); err != nil {
			return nil, err
		}
	}
	lease := &govLease{broker: b, id: fmt.Sprintf("gov_sess_%d", len(b.leases)+1)}
	b.leases = append(b.leases, lease)
	return lease, nil
}

func (b *govBroker) acquireReqs() []orchestrator.AcquireRequest {
	b.mu.Lock()
	defer b.mu.Unlock()
	return append([]orchestrator.AcquireRequest(nil), b.acquires...)
}

// leaseReleases 返回每个成功发放租约的 Release 调用次数（按发放顺序）。
func (b *govBroker) leaseReleases() []int {
	b.mu.Lock()
	defer b.mu.Unlock()
	out := make([]int, len(b.leases))
	for i, l := range b.leases {
		out[i] = l.released
	}
	return out
}

// govRunner 是 replay-interpreter 端口 fake：缺省成功且 TokenCost=0；
// script 按调用序号（从 1 起）编排结局。
type govRunner struct {
	mu     sync.Mutex
	calls  []orchestrator.ReplayRequest
	script func(call int, req orchestrator.ReplayRequest) (*orchestrator.ReplayResult, error)
}

func (r *govRunner) Replay(_ context.Context, req orchestrator.ReplayRequest) (*orchestrator.ReplayResult, error) {
	r.mu.Lock()
	r.calls = append(r.calls, req)
	n := len(r.calls)
	script := r.script
	r.mu.Unlock()
	if script != nil {
		return script(n, req)
	}
	return &orchestrator.ReplayResult{Succeeded: true}, nil
}

func (r *govRunner) replayCalls() []orchestrator.ReplayRequest {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]orchestrator.ReplayRequest(nil), r.calls...)
}

var (
	_ orchestrator.AdmissionGate = govGate{}
	_ orchestrator.SessionBroker = (*govBroker)(nil)
	_ orchestrator.SessionLease  = (*govLease)(nil)
	_ orchestrator.ReplayRunner  = (*govRunner)(nil)
)

// govNewRunModelStore 打开内存 runmodel 库：8.x 验证跨包闭环，
// 持久化面必须是真实 Store 而非 fake。
func govNewRunModelStore(t *testing.T) runmodel.Store {
	t.Helper()
	store, err := runmodel.OpenSQLite(":memory:")
	if err != nil {
		t.Fatalf("打开内存 runmodel 库: %v", err)
	}
	t.Cleanup(func() { store.Close() })
	return store
}

func govGetRun(t *testing.T, store runmodel.Store, runID string) *runmodel.Run {
	t.Helper()
	run, err := store.GetRun(context.Background(), runID)
	if err != nil {
		t.Fatalf("GetRun(%s): %v", runID, err)
	}
	return run
}

// govGateCheck 以持久化视角执行 I-4 守门：Run 与 heal_events 都从 Store
// 回读——守门员消费的是留痕，不是进程内对象。
func govGateCheck(t *testing.T, store runmodel.Store, runID string) *observability.Alert {
	t.Helper()
	run := govGetRun(t, store, runID)
	heals, err := store.ListHealEvents(context.Background(), runID)
	if err != nil {
		t.Fatalf("ListHealEvents(%s): %v", runID, err)
	}
	return observability.GateCheck(run, heals)
}

// ---- 任务 8.2：I-4 守门（token_cost）----

// TestI4PureReplayZeroTokenNoAlert：纯回放闭环——准入通过、租约成功、
// 0 Token 回放成功后 Run 终态 Succeeded、token_cost==0、GateCheck 无告警
// （spec observability「纯回放 token_cost=0 无告警」）。
func TestI4PureReplayZeroTokenNoAlert(t *testing.T) {
	ctx := context.Background()
	store := govNewRunModelStore(t)
	rm := orchestrator.NewRunManager(store, govGate{}, &govBroker{}, &govRunner{})

	run, err := rm.Submit(ctx, orchestrator.ExecRequest{
		Mode:     runmodel.ModeReplay,
		SkillRef: "skill.price-watch@1",
		Domain:   "shop.example",
		Identity: runmodel.Identity{Profile: "p1", Seed: "s1"},
		Origin:   orchestrator.OriginManual,
	})
	if err != nil {
		t.Fatalf("Submit: %v", err)
	}
	if run.Status != runmodel.StatusSucceeded {
		t.Fatalf("Run 终态 = %s, want succeeded", run.Status)
	}

	persisted := govGetRun(t, store, run.RunID)
	if persisted.TokenCost != 0 {
		t.Errorf("回放 Run token_cost = %d, want 0（I-4）", persisted.TokenCost)
	}
	if alert := govGateCheck(t, store, run.RunID); alert != nil {
		t.Errorf("纯回放不应产生守门告警, got %+v", alert)
	}
}

// TestI4NonZeroTokenAlertDistinguishesCause：非零 token 告警必须附
// run_id/非零用量/heal_events 引用，且"自愈来源"与"疑似真违规"可区分
// （spec observability「回放出现非零 token 告警」「自愈导致的非零可被区分」）。
func TestI4NonZeroTokenAlertDistinguishesCause(t *testing.T) {
	ctx := context.Background()
	store := govNewRunModelStore(t)

	// 经 fake replay 返回非零 TokenCost（而非直改字段）：让非零值走
	// 编排层"原样累计入 Run 记录"的真实路径。
	submitWithToken := func(runID string, tokens int64) *runmodel.Run {
		runner := &govRunner{script: func(int, orchestrator.ReplayRequest) (*orchestrator.ReplayResult, error) {
			return &orchestrator.ReplayResult{Succeeded: true, TokenCost: tokens}, nil
		}}
		rm := orchestrator.NewRunManager(store, govGate{}, &govBroker{}, runner)
		run, err := rm.Submit(ctx, orchestrator.ExecRequest{
			RunID: runID, Mode: runmodel.ModeReplay, SkillRef: "skill.heal-prone@1",
		})
		if err != nil {
			t.Fatalf("Submit(%s): %v", runID, err)
		}
		return run
	}

	// 场景 A：非零 token 伴随一条 L2 HEAL_EVENT → 归因自愈（Agent 侧 heal 账目）。
	runA := submitWithToken("run_heal", 42)
	const healID = "heal_l2_1"
	if err := store.AppendHealEvent(ctx, &runmodel.HealEvent{
		ID: healID, RunID: runA.RunID, Step: "n3",
		Level: runmodel.HealL2, Outcome: runmodel.HealSucceeded,
		TokenCost: 42, At: time.Now(),
	}); err != nil {
		t.Fatalf("AppendHealEvent: %v", err)
	}
	alertA := govGateCheck(t, store, runA.RunID)
	if alertA == nil {
		t.Fatal("token_cost>0 的回放 Run 必须产生守门告警")
	}
	if alertA.RunID != runA.RunID || alertA.TokenCost != 42 {
		t.Errorf("告警须附 run_id 与非零用量, got run_id=%s token=%d", alertA.RunID, alertA.TokenCost)
	}
	if len(alertA.HealEventRefs) != 1 || alertA.HealEventRefs[0] != healID {
		t.Errorf("告警须附 heal_events 引用 [%s], got %v", healID, alertA.HealEventRefs)
	}
	if alertA.Cause != observability.CauseSelfHeal {
		t.Errorf("有 heal_events 时归因 = %s, want %s", alertA.Cause, observability.CauseSelfHeal)
	}

	// 场景 B：非零 token 且无任何 heal event → 疑似回放路径被误接 LLM。
	runB := submitWithToken("run_violation", 7)
	alertB := govGateCheck(t, store, runB.RunID)
	if alertB == nil {
		t.Fatal("token_cost>0 且无 heal_events 的回放 Run 必须产生守门告警")
	}
	if alertB.Cause != observability.CauseSuspectedViolation {
		t.Errorf("无 heal_events 时归因 = %s, want %s", alertB.Cause, observability.CauseSuspectedViolation)
	}
	if alertA.Cause == alertB.Cause {
		t.Error("自愈来源与疑似真违规必须可区分（Cause 不得相同）")
	}
}

// TestI4BatchWorkQueueAllZeroToken：批量正常路径——Work Queue 入队 3 个
// 不同业务键工作项并 Drain 后，该技能全部回放 Run token_cost 均为 0 且
// 守门无告警（I-4 对批量路径同样成立）。
func TestI4BatchWorkQueueAllZeroToken(t *testing.T) {
	ctx := context.Background()
	store := govNewRunModelStore(t)
	rm := orchestrator.NewRunManager(store, govGate{}, &govBroker{}, &govRunner{})
	wq := orchestrator.NewWorkQueue(rm, orchestrator.QueueConfig{})

	identity := runmodel.Identity{Profile: "p1", Seed: "s1"}
	for i, key := range []string{"order-1", "order-2", "order-3"} {
		if !wq.Enqueue(orchestrator.WorkItem{
			SkillRef:    "skill.batch@1",
			Inputs:      map[string]any{"row": i},
			BusinessKey: key,
			Identity:    identity,
		}) {
			t.Fatalf("业务键 %s 首次入队不应被去重", key)
		}
	}
	if err := wq.Drain(ctx); err != nil {
		t.Fatalf("Drain: %v", err)
	}

	runs, err := store.ListRuns(ctx, runmodel.RunFilter{
		SkillRef: "skill.batch@1", Mode: runmodel.ModeReplay,
	})
	if err != nil {
		t.Fatalf("ListRuns: %v", err)
	}
	if len(runs) != 3 {
		t.Fatalf("批量应产生 3 个回放 Run, got %d", len(runs))
	}
	for _, run := range runs {
		if run.Status != runmodel.StatusSucceeded {
			t.Errorf("批量 Run %s 终态 = %s, want succeeded", run.RunID, run.Status)
		}
		if run.TokenCost != 0 {
			t.Errorf("批量 Run %s token_cost = %d, want 0", run.RunID, run.TokenCost)
		}
		if alert := govGateCheck(t, store, run.RunID); alert != nil {
			t.Errorf("批量 Run %s 不应产生守门告警, got %+v", run.RunID, alert)
		}
	}
}

// ---- 任务 8.4：I-6 守护 ----

// TestI6GovernanceClosedLoopWithoutCognition：清空全部 LLM 密钥环境变量、
// 端口全为纯 Go fake 的前提下，Run 创建→准入→0 Token 回放→Succeeded、
// Vault 解引用、observability 留痕写读全部完整可用——底座无 Agent 仍能
// 0 Token 回放（I-6）。零 LLM 调用由本文件不 import cognition 结构性保证。
func TestI6GovernanceClosedLoopWithoutCognition(t *testing.T) {
	for _, key := range llmEnvKeys {
		t.Setenv(key, "")
	}
	// 主密钥进程外注入（design D9）：hex 编码的 32 字节。
	t.Setenv(vault.DefaultKeyEnv, strings.Repeat("a5", 32))
	ctx := context.Background()

	// Run 创建 → 准入 → fake 0 Token 回放 → Succeeded。
	store := govNewRunModelStore(t)
	rm := orchestrator.NewRunManager(store, govGate{}, &govBroker{}, &govRunner{})
	run, err := rm.Submit(ctx, orchestrator.ExecRequest{
		Mode: runmodel.ModeReplay, SkillRef: "skill.offline@1",
	})
	if err != nil {
		t.Fatalf("Submit: %v", err)
	}
	persisted := govGetRun(t, store, run.RunID)
	if persisted.Status != runmodel.StatusSucceeded || persisted.TokenCost != 0 {
		t.Errorf("无认知环境回放 = (%s, token %d), want (succeeded, 0)",
			persisted.Status, persisted.TokenCost)
	}

	// Vault 解引用可用：加密写入 → Broker 按 %vault:...% 占位解出明文。
	// vault.Store 接口不含 Close（连接生命周期归装配层），内存库随测试进程释放。
	vaultStore, err := vault.OpenSQLite(":memory:")
	if err != nil {
		t.Fatalf("打开内存 vault 库: %v", err)
	}
	v := vault.NewVault(vaultStore, nil)
	if err := v.PutSecret(ctx, "shop.password", vault.KindCredential, []byte("hunter2")); err != nil {
		t.Fatalf("PutSecret: %v", err)
	}
	got, err := vault.NewBroker(v, nil).Resolve(ctx, "%vault:shop.password%")
	if err != nil {
		t.Fatalf("Resolve: %v", err)
	}
	if got != "hunter2" {
		t.Errorf("解引用明文 = %q, want %q", got, "hunter2")
	}

	// observability RunStore 留痕可写可查。
	obs, err := observability.OpenRunStore(":memory:", nil)
	if err != nil {
		t.Fatalf("打开内存留痕库: %v", err)
	}
	t.Cleanup(func() { obs.Close() })
	steps := []observability.StepTrace{{
		NodeID: "n1", Type: "action", Intent: "打开列表页", Status: "succeeded",
	}}
	if err := obs.SaveTrace(ctx, run.RunID, steps); err != nil {
		t.Fatalf("SaveTrace: %v", err)
	}
	back, err := obs.Trace(ctx, run.RunID)
	if err != nil {
		t.Fatalf("Trace: %v", err)
	}
	if len(back) != 1 || back[0].NodeID != "n1" {
		t.Errorf("留痕回读 = %+v, want 1 条 node n1", back)
	}
}

// TestI6EscalationFallsBackToHuman：L2/L3 认知需求在无 Agent 环境经 human
// fallback 升级人工——Run 进 NeedsHuman、pending ESCALATION 落库、进程
// 不崩溃（测试正常返回即证明）。
func TestI6EscalationFallsBackToHuman(t *testing.T) {
	for _, key := range llmEnvKeys {
		t.Setenv(key, "")
	}
	ctx := context.Background()
	store := govNewRunModelStore(t)
	runner := &govRunner{script: func(int, orchestrator.ReplayRequest) (*orchestrator.ReplayResult, error) {
		return &orchestrator.ReplayResult{Escalation: &orchestrator.EscalationSignal{
			Kind:   runmodel.EscalationNeedsHuman,
			Reason: runmodel.ReasonGuardrailExhausted,
		}}, nil
	}}
	rm := orchestrator.NewRunManager(store, govGate{}, &govBroker{}, runner)

	run, err := rm.Submit(ctx, orchestrator.ExecRequest{
		Mode: runmodel.ModeReplay, SkillRef: "skill.hard@1",
	})
	if err != nil {
		t.Fatalf("Submit: %v", err)
	}
	if run.Status != runmodel.StatusNeedsHuman {
		t.Fatalf("Run 状态 = %s, want needs_human", run.Status)
	}
	escs, err := store.ListEscalations(ctx, runmodel.EscalationFilter{
		RunID: run.RunID, Disposition: runmodel.DispositionPending,
	})
	if err != nil {
		t.Fatalf("ListEscalations: %v", err)
	}
	if len(escs) != 1 {
		t.Fatalf("pending ESCALATION 数 = %d, want 1", len(escs))
	}
	if escs[0].Kind != runmodel.EscalationNeedsHuman {
		t.Errorf("升级类型 = %s, want needs_human", escs[0].Kind)
	}
}

// govFailingStore 让事件写入必败：嵌入真实 Store，只覆写两个 Append*。
// 从跨包视角复现 runmodel 单测的降级语义（spec run-model「HEAL_EVENT 完整
// 持久化」持久化失败 scenario）。
type govFailingStore struct {
	runmodel.Store
}

var govErrDiskFull = errors.New("gov: 磁盘已满（注入故障）")

func (*govFailingStore) AppendHealEvent(context.Context, *runmodel.HealEvent) error {
	return govErrDiskFull
}

func (*govFailingStore) AppendEscalation(context.Context, *runmodel.Escalation) error {
	return govErrDiskFull
}

// TestI6PersistenceFailureDegradesToAlert：HEAL_EVENT/ESCALATION 写入失败时
// Recorder 降级为告警——Record* 不 panic 不传播错误（走到断言即证明）、
// 告警回调收到降级消息且携带注入的故障。
func TestI6PersistenceFailureDegradesToAlert(t *testing.T) {
	ctx := context.Background()
	failing := &govFailingStore{Store: govNewRunModelStore(t)}
	var alerts []string
	rec := runmodel.NewRecorder(failing, func(msg string, err error) {
		if !errors.Is(err, govErrDiskFull) {
			t.Errorf("告警应携带注入的故障, got %v", err)
		}
		alerts = append(alerts, msg)
	})

	now := time.Now()
	rec.RecordHealEvent(ctx, &runmodel.HealEvent{
		ID: "heal_x", RunID: "run_x", Level: runmodel.HealL1,
		Outcome: runmodel.HealSucceeded, At: now,
	})
	rec.RecordEscalation(ctx, &runmodel.Escalation{
		ID: "esc_x", RunID: "run_x", Kind: runmodel.EscalationNeedsHuman, At: now,
	})

	if len(alerts) != 2 {
		t.Fatalf("降级告警数 = %d, want 2（heal + escalation 各一）", len(alerts))
	}
}
