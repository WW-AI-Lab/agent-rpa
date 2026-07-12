// runmanager.go 实现 Run Manager（tasks 2.1/2.5，spec「Run Manager 生命周期
// 编排」「审批点恢复回环」「与 session-pool 的调度衔接」）：Run 生命周期的
// 唯一驱动者。状态只经 runmodel.ApplyTransition 迁移并回写 Store，不自建
// 状态字段（design D2）；持久化写入失败降级为告警、不改变执行结果（守
// I-4/I-6）；准入 Rejected 不申请会话，Run 到达任何终态恰好释放一次会话。
package orchestrator

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"time"

	"github.com/WW-AI-Lab/Agent-RPA/internal/runmodel"
)

// 触发来源取值：只作审计留痕，准入判定对全部来源一致生效、无旁路
// （spec「Scheduler 多触发排程」）。
const (
	OriginManual   = "manual"
	OriginCron     = "cron"
	OriginEvent    = "event"
	OriginWebhook  = "webhook"
	OriginQueue    = "queue"
	OriginRecovery = "recovery"
)

// ErrRunNotPaused：Approve/Reject 只对暂停在 NeedsHuman 的 Run 有意义。
var ErrRunNotPaused = errors.New("orchestrator: run 不在 NeedsHuman 暂停态")

// ExecRequest 是一次执行请求（探索/回放同构承载，蓝图 05 §2）。
// RunID 可选注入以获得确定性测试；Mode 缺省 replay。
type ExecRequest struct {
	RunID    string
	Mode     runmodel.Mode
	SkillRef string
	Inputs   map[string]any
	Tier     string
	Identity runmodel.Identity
	Domain   string
	HighRisk bool
	Origin   string
}

// RunFinishedListener 在 Run 到达终态后被同步回调。outputs 是回放输出——
// 不落 Run 记录、只在内存传递，作为事件触发链的原料（spec「事件触发串联
// 上游输出」）。
type RunFinishedListener func(ctx context.Context, run *runmodel.Run, outputs map[string]any)

// pausedRun 是暂停在 NeedsHuman 的 Run 的内存驻留：保留会话租约与续跑所需
// 上下文。lease 为 nil 表示崩溃恢复后的暂停 Run（原会话已随进程消失），
// Approve 时再按身份申请——暂停期不占会话配额。
type pausedRun struct {
	run          *runmodel.Run
	req          ExecRequest
	lease        SessionLease
	escalationID string
	checkpoint   *runmodel.Checkpoint
}

// RunManager 驱动 Run 生命周期：准入（policy 端口）→ 会话（session-pool
// 端口）→ 0 Token 回放（replay-interpreter 端口）→ 状态机终态。
type RunManager struct {
	store    runmodel.Store
	recorder *runmodel.Recorder
	gate     AdmissionGate
	broker   SessionBroker
	runner   ReplayRunner
	alert    runmodel.AlertFunc
	now      func() time.Time
	newID    func(prefix string) string

	mu        sync.Mutex
	paused    map[string]*pausedRun
	listeners []RunFinishedListener
}

// RunManagerOption 配置 RunManager 的可注入项。
type RunManagerOption func(*RunManager)

// WithRunClock 注入时钟（确定性测试用）。
func WithRunClock(now func() time.Time) RunManagerOption {
	return func(m *RunManager) { m.now = now }
}

// WithRunIDGen 注入 ID 生成器（确定性测试用）。
func WithRunIDGen(gen func(prefix string) string) RunManagerOption {
	return func(m *RunManager) { m.newID = gen }
}

// WithRunAlert 注入持久化降级告警出口；缺省丢弃，装配层应总是注入
// observability 出口。
func WithRunAlert(alert runmodel.AlertFunc) RunManagerOption {
	return func(m *RunManager) { m.alert = alert }
}

// NewRunManager 构造 Run Manager。依赖全部经端口接口注入——本包不感知
// policy/session-pool/interpreter 的实现（切片隔离，daemon 装配适配）。
func NewRunManager(store runmodel.Store, gate AdmissionGate, broker SessionBroker, runner ReplayRunner, opts ...RunManagerOption) *RunManager {
	m := &RunManager{
		store:  store,
		gate:   gate,
		broker: broker,
		runner: runner,
		alert:  func(string, error) {},
		now:    time.Now,
		newID:  runmodel.NewID,
		paused: make(map[string]*pausedRun),
	}
	for _, o := range opts {
		o(m)
	}
	m.recorder = runmodel.NewRecorder(store, m.alert)
	return m
}

// AddRunFinishedListener 订阅 Run 终态事件（Scheduler 的事件触发经此串联）。
func (m *RunManager) AddRunFinishedListener(fn RunFinishedListener) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.listeners = append(m.listeners, fn)
}

// Submit 接受一次执行请求并同步驱动其生命周期，直至终态或 NeedsHuman 暂停；
// 返回的 Run 反映返回时刻已达成的状态。CreateRun 失败阻止生命周期启动——
// 没有记录就没有可恢复的 Run，宁可在入口失败也不产生无留痕执行。
func (m *RunManager) Submit(ctx context.Context, req ExecRequest) (*runmodel.Run, error) {
	if req.Mode == "" {
		req.Mode = runmodel.ModeReplay
	}
	runID := req.RunID
	if runID == "" {
		runID = m.newID("run")
	}
	now := m.now()
	run := &runmodel.Run{
		RunID:     runID,
		Mode:      req.Mode,
		SkillRef:  req.SkillRef,
		Inputs:    req.Inputs,
		Tier:      req.Tier,
		Identity:  req.Identity,
		Status:    runmodel.StatusQueued,
		CreatedAt: now,
		UpdatedAt: now,
	}
	if err := m.store.CreateRun(ctx, run); err != nil {
		return nil, fmt.Errorf("orchestrator: 创建 Run 记录失败: %w", err)
	}
	return m.execute(ctx, run, req), nil
}

// execute 从准入起驱动生命周期（Submit 与崩溃恢复的 Queued Run 共用）。
func (m *RunManager) execute(ctx context.Context, run *runmodel.Run, req ExecRequest) *runmodel.Run {
	decision, err := m.gate.Admit(ctx, AdmissionRequest{
		RunID:    run.RunID,
		SkillRef: run.SkillRef,
		Domain:   req.Domain,
		Mode:     run.Mode,
		Tier:     run.Tier,
		HighRisk: req.HighRisk,
		Origin:   req.Origin,
	})
	if err != nil {
		// 准入门不可用按拒绝处理：绕过准入的代价高于误拒（SC8 无旁路）。
		m.transition(ctx, run, runmodel.StatusRejected, "准入判定失败: "+err.Error())
		m.notifyFinished(ctx, run, nil)
		return run
	}
	if !decision.Admitted {
		reason := decision.Reason
		if reason == "" {
			reason = "策略拒绝（未提供原因）"
		}
		// Rejected 是终态：不申请会话、不发起回放（spec「准入拒绝不申请会话」）。
		m.transition(ctx, run, runmodel.StatusRejected, reason)
		m.notifyFinished(ctx, run, nil)
		return run
	}
	m.transition(ctx, run, runmodel.StatusAdmitted, "准入通过")

	// 先迁 Running 再申请会话：状态机没有 Admitted→Failed 边，会话申请失败
	// 的收尾必须发生在 Running 之后；准入未通过前不会走到这里（不占会话）。
	m.transition(ctx, run, runmodel.StatusRunning, "开始执行")
	lease, err := m.broker.Acquire(ctx, AcquireRequest{
		RunID:    run.RunID,
		SkillRef: run.SkillRef,
		Domain:   req.Domain,
		Identity: run.Identity,
		Tier:     run.Tier,
	})
	if err != nil {
		m.finish(ctx, run, nil, runmodel.StatusFailed, "会话申请失败: "+err.Error(), nil)
		return run
	}
	return m.runReplay(ctx, run, req, lease, run.Checkpoint)
}

// runReplay 发起（或从检查点续跑）一次 0 Token 回放并依结果驱动状态机。
func (m *RunManager) runReplay(ctx context.Context, run *runmodel.Run, req ExecRequest, lease SessionLease, resume *runmodel.Checkpoint) *runmodel.Run {
	res, err := m.runner.Replay(ctx, ReplayRequest{
		RunID:    run.RunID,
		SkillRef: run.SkillRef,
		Inputs:   run.Inputs,
		Lease:    lease,
		Resume:   resume,
		OnProgress: func(cp runmodel.Checkpoint) {
			// 关键步进度点写检查点（SC5）；写失败降级告警，不阻塞回放。
			run.Checkpoint = &cp
			if err := m.store.SaveCheckpoint(ctx, run.RunID, cp); err != nil {
				m.alert("orchestrator: 检查点持久化失败（已降级为告警）", err)
			}
		},
	})
	if err != nil {
		m.finish(ctx, run, lease, runmodel.StatusFailed, "回放执行失败: "+err.Error(), nil)
		return run
	}
	// token_cost 原样累计入 Run 记录：回放路径恒为 0，守门告警归
	// observability（design D10），编排层只如实记录。
	run.TokenCost += res.TokenCost
	if res.Checkpoint != nil {
		run.Checkpoint = res.Checkpoint
	}
	if res.Escalation != nil {
		return m.pause(ctx, run, req, lease, res.Escalation)
	}
	if res.Succeeded {
		m.finish(ctx, run, lease, runmodel.StatusSucceeded, "回放成功", res.Outputs)
		return run
	}
	reason := res.FailReason
	if reason == "" {
		reason = "回放失败"
	}
	m.finish(ctx, run, lease, runmodel.StatusFailed, reason, nil)
	return run
}

// pause 把 Run 暂停到 NeedsHuman：产生 pending ESCALATION（经 Recorder 降级
// 写入，失败告警不阻塞）并保留会话租约等待处置（spec「审批点恢复回环」）。
func (m *RunManager) pause(ctx context.Context, run *runmodel.Run, req ExecRequest, lease SessionLease, sig *EscalationSignal) *runmodel.Run {
	kind := sig.Kind
	if !kind.Valid() {
		kind = runmodel.EscalationNeedsHuman
	}
	m.transition(ctx, run, runmodel.StatusNeedsHuman, sig.Reason)
	esc := &runmodel.Escalation{
		ID:          m.newID("esc"),
		RunID:       run.RunID,
		Kind:        kind,
		Reason:      sig.Reason,
		ContextRef:  sig.ContextRef,
		At:          m.now(),
		Disposition: runmodel.DispositionPending,
	}
	m.recorder.RecordEscalation(ctx, esc)
	run.Escalations = append(run.Escalations, esc.ID)

	m.mu.Lock()
	m.paused[run.RunID] = &pausedRun{
		run:          run,
		req:          req,
		lease:        lease,
		escalationID: esc.ID,
		checkpoint:   run.Checkpoint,
	}
	m.mu.Unlock()
	return run
}

// Approve 恢复一个 NeedsHuman Run：经状态机迁回 Running、回写 ESCALATION
// 处置结果为已恢复，并从暂停检查点续跑。
func (m *RunManager) Approve(ctx context.Context, runID string) (*runmodel.Run, error) {
	p := m.takePaused(runID)
	if p == nil {
		return nil, fmt.Errorf("%w: %s", ErrRunNotPaused, runID)
	}
	m.transition(ctx, p.run, runmodel.StatusRunning, "审批通过，恢复执行")
	m.setDisposition(ctx, p.escalationID, runmodel.DispositionResumed)

	lease := p.lease
	if lease == nil {
		// 崩溃恢复后的暂停 Run 无存活会话，此刻按身份重新申请。
		var err error
		lease, err = m.broker.Acquire(ctx, AcquireRequest{
			RunID:    p.run.RunID,
			SkillRef: p.run.SkillRef,
			Domain:   p.req.Domain,
			Identity: p.run.Identity,
			Tier:     p.run.Tier,
		})
		if err != nil {
			m.finish(ctx, p.run, nil, runmodel.StatusFailed, "审批恢复失败：会话不可重建: "+err.Error(), nil)
			return p.run, nil
		}
	}
	return m.runReplay(ctx, p.run, p.req, lease, p.checkpoint), nil
}

// Reject 终止一个 NeedsHuman Run：迁 Failed、回写处置结果为已拒绝并释放
// 其会话（配额回收）。
func (m *RunManager) Reject(ctx context.Context, runID string) (*runmodel.Run, error) {
	p := m.takePaused(runID)
	if p == nil {
		return nil, fmt.Errorf("%w: %s", ErrRunNotPaused, runID)
	}
	m.setDisposition(ctx, p.escalationID, runmodel.DispositionRejected)
	m.finish(ctx, p.run, p.lease, runmodel.StatusFailed, "审批拒绝", nil)
	return p.run, nil
}

func (m *RunManager) takePaused(runID string) *pausedRun {
	m.mu.Lock()
	defer m.mu.Unlock()
	p := m.paused[runID]
	delete(m.paused, runID)
	return p
}

// setDisposition 回写 ESCALATION 处置结果；写失败降级告警，不阻塞审批回环
// （ESCALATION 写入失败不得阻塞执行的约束延伸到处置回写）。
func (m *RunManager) setDisposition(ctx context.Context, escID string, d runmodel.Disposition) {
	if escID == "" {
		return
	}
	if err := m.store.SetEscalationDisposition(ctx, escID, d, m.now()); err != nil {
		m.alert("orchestrator: ESCALATION 处置结果回写失败（已降级为告警）", err)
	}
}

// finish 把 Run 收尾到终态并释放会话租约：Run 到达任何终态（含 Rejected/
// Failed/审批拒绝）恰好释放一次，使 session-pool 并发配额正确回收
// （spec「Run 结束释放会话配额」）。
func (m *RunManager) finish(ctx context.Context, run *runmodel.Run, lease SessionLease, to runmodel.Status, reason string, outputs map[string]any) {
	m.transition(ctx, run, to, reason)
	if lease != nil {
		if err := lease.Release(ctx); err != nil {
			m.alert("orchestrator: 会话释放失败", err)
		}
	}
	m.notifyFinished(ctx, run, outputs)
}

// transition 经 runmodel 状态机迁移并回写 Store。回写失败降级为告警不阻塞
// 执行（design：持久化失败 MUST NOT 影响执行结果）；非法迁移意味着编排器
// 自身缺陷，告警暴露而不 panic。
func (m *RunManager) transition(ctx context.Context, run *runmodel.Run, to runmodel.Status, reason string) {
	if err := run.ApplyTransition(to, reason, m.now()); err != nil {
		m.alert("orchestrator: 状态迁移被状态机拒绝", err)
		return
	}
	if err := m.store.UpdateRun(ctx, run); err != nil {
		m.alert("orchestrator: Run 持久化失败（已降级为告警）", err)
	}
}

func (m *RunManager) notifyFinished(ctx context.Context, run *runmodel.Run, outputs map[string]any) {
	if !run.Status.Terminal() {
		return
	}
	m.mu.Lock()
	listeners := make([]RunFinishedListener, len(m.listeners))
	copy(listeners, m.listeners)
	m.mu.Unlock()
	for _, fn := range listeners {
		fn(ctx, run, outputs)
	}
}
