// explore.go 实现探索 Run 会话模型（explore-record-crystallize 任务 2.1）。
//
// 边界（I-6）：本服务不含任何"观察→决策→再动作"循环——CreateRun / Observe /
// Act / Extract / MarkStep / Complete / Abandon 全部由外部调用方逐步显式发起，
// 底座只感知、执行、记录、移交结晶。依赖全部经接缝注入（explore_seams.go）：
// 传输经 NodeDialer（I-1），结晶经 Crystallizer 接口，录制经 recorder.Store。
package orchestrator

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"time"

	browsernode "github.com/WW-AI-Lab/Agent-RPA/api/proto"
	"github.com/WW-AI-Lab/Agent-RPA/internal/actionexec"
	"github.com/WW-AI-Lab/Agent-RPA/internal/recorder"
)

// RunState 是探索 Run 的生命周期状态（spec：创建/进行中/完成/放弃由底座管理）。
type RunState string

const (
	// RunActive：Run 创建即进行中（创建与激活是同一原子步骤，无独立"已创建
	// 未激活"态，避免半初始化会话泄漏）。
	RunActive RunState = "active"
	// RunCompleted：目标达成且结晶成功。
	RunCompleted RunState = "completed"
	// RunCrystallizeFailed：目标达成但结晶失败；轨迹保留，会话已释放。
	RunCrystallizeFailed RunState = "crystallize_failed"
	// RunAbandoned：Agent 放弃；不结晶，轨迹保留供审计。
	RunAbandoned RunState = "abandoned"
)

// ErrCrystallizerNotConfigured 表示结晶器未装配（并行变更 gate 期间 Complete
// 的结构化失败原因，与 ErrNoTransport 同一模式）。
var ErrCrystallizerNotConfigured = errors.New("orchestrator: 结晶器未装配")

// ExploreService 管理探索 Run：绑定隐身浏览器会话与录制上下文，向外部 Agent
// 暴露 observe/act/extract 三原语，Run 达成后把轨迹移交 Crystallizer。
type ExploreService struct {
	dial  NodeDialer
	store *recorder.Store
	// cryst 可为 nil（装配 gate）：nil 时 Complete 返回 ErrCrystallizerNotConfigured。
	cryst Crystallizer

	// now / idgen 可注入以获得确定性测试；idgen 在服务锁内调用，无需自带并发保护。
	now   func() time.Time
	idgen func() string

	mu    sync.Mutex
	runs  map[string]*exploreRun
	idSeq int
}

// ExploreOption 配置 ExploreService 的可注入项。
type ExploreOption func(*ExploreService)

// WithNow 注入时钟（TraceMeta.StartedAt 与 wait 超时边界使用）。
func WithNow(now func() time.Time) ExploreOption {
	return func(s *ExploreService) { s.now = now }
}

// WithIDGen 注入 run_id 生成器；在服务锁内调用。
func WithIDGen(gen func() string) ExploreOption {
	return func(s *ExploreService) { s.idgen = gen }
}

// NewExploreService 构造探索服务。dial 经 explore_seams.go 的 NodeDialer 接缝
// 注入（真实驱动/NoTransportDialer/测试 bufconn 均可）；cryst 允许 nil。
func NewExploreService(dial NodeDialer, store *recorder.Store, cryst Crystallizer, opts ...ExploreOption) *ExploreService {
	s := &ExploreService{
		dial:  dial,
		store: store,
		cryst: cryst,
		now:   time.Now,
		runs:  make(map[string]*exploreRun),
	}
	// 默认 run_id 自增：进程内确定性且无碰撞；持久化命名空间不在本切片。
	s.idgen = func() string {
		s.idSeq++
		return fmt.Sprintf("run-%d", s.idSeq)
	}
	for _, o := range opts {
		o(s)
	}
	return s
}

// CreateRunRequest 是创建探索 Run 的入参：Agent 声明意图与目标站点，底座据此
// 绑定隐身会话（I-3 的 profile/seed 来源标识）并激活录制上下文。
type CreateRunRequest struct {
	Intent string
	Site   string

	Profile string
	Seed    string
	Tier    browsernode.Tier

	// IntentParams 是 Agent 声明的意图可变参数（如 keyword→"机械键盘"）。
	// 仅用于输入来源标注参考（act 缺省标注时比对值），供结晶期参数化。
	IntentParams map[string]string

	// ExploredByModel 进 provenance（哪个模型探索的）。
	ExploredByModel string
}

// CreateRunResult 返回 run_id 与就绪的浏览器会话引用。
type CreateRunResult struct {
	RunID     string
	SessionID string
}

// exploreRun 是单个探索 Run 的运行态。
//
// mu 串行化 Run 内全部操作（含跨 RPC 持锁）：一个 Run 独占一个浏览器会话，
// 步骤天然顺序，串行即正确；多 Run 并发互不阻塞（各自独立实例）。
type exploreRun struct {
	id string

	mu      sync.Mutex
	state   RunState
	client  browsernode.BrowserNodeClient
	release func() error
	session *browsernode.SessionHandle
	page    *browsernode.PageRef
	trace   *recorder.Trace
	actions *actionexec.SemanticActionExecutor

	intentParams map[string]string
	// latestPageState 是最近一次由 sensing 校验后的不可变页面事实。它只作
	// 后续 extract 的 snapshot/epoch 绑定依据；epoch 的权威仍完全在 driver。
	latestPageState *browsernode.PageState
	// axCache 是最近一次快照的 ref→AxInfo 索引：act 采集定位器候选时，ref 的
	// 语义（role/name）以 Agent 决策时看到的页面为准。
	axCache map[int64]recorder.AxInfo
	// actionCandidates 保存最近一次可信感知输出中的 safe candidate 完整事实。
	// 与 axCache 的录制用途分离，避免动作门仅凭 role/name 猜测 bbox、遮挡、
	// enabled 或 epoch。值始终为防御性副本。
	actionCandidates map[int64]*browsernode.AxNode
	stepSeq          int
}

// CreateRun 创建探索 Run：拨号→LaunchSession 绑定隐身会话→激活录制上下文。
// 任一环节失败都回滚已获得的资源，不留半初始化 Run。
func (s *ExploreService) CreateRun(ctx context.Context, req CreateRunRequest) (*CreateRunResult, error) {
	if s.dial == nil {
		return nil, ErrNoTransport
	}
	runID := s.nextRunID()

	client, release, err := s.dial(ctx)
	if err != nil {
		return nil, fmt.Errorf("orchestrator: 建立浏览器传输失败: %w", err)
	}
	launched, err := client.LaunchSession(ctx, &browsernode.LaunchSessionRequest{
		Identity: &browsernode.IdentitySpec{Profile: req.Profile, Seed: req.Seed},
		Tier:     req.Tier,
	})
	if err != nil {
		if release != nil {
			_ = release()
		}
		return nil, fmt.Errorf("orchestrator: 绑定隐身会话失败: %w", err)
	}
	session := launched.GetSession()

	trace, err := s.store.Create(recorder.TraceMeta{
		RunID:           runID,
		Site:            req.Site,
		Intent:          req.Intent,
		ExploredByModel: req.ExploredByModel,
		StartedAt:       s.now().UTC().Format(time.RFC3339),
	})
	if err != nil {
		_, _ = client.CloseSession(ctx, &browsernode.CloseSessionRequest{Session: session})
		if release != nil {
			_ = release()
		}
		return nil, fmt.Errorf("orchestrator: 激活录制上下文失败: %w", err)
	}

	params := make(map[string]string, len(req.IntentParams))
	for k, v := range req.IntentParams {
		params[k] = v
	}
	run := &exploreRun{
		id:               runID,
		state:            RunActive,
		client:           client,
		release:          release,
		session:          session,
		trace:            trace,
		intentParams:     params,
		axCache:          map[int64]recorder.AxInfo{},
		actionCandidates: map[int64]*browsernode.AxNode{},
	}
	run.actions, err = actionexec.New(actionexec.Config{Node: client, Now: s.now})
	if err != nil {
		_, _ = client.CloseSession(ctx, &browsernode.CloseSessionRequest{Session: session})
		if release != nil {
			_ = release()
		}
		return nil, fmt.Errorf("orchestrator: 初始化语义动作执行器失败: %w", err)
	}

	s.mu.Lock()
	s.runs[runID] = run
	s.mu.Unlock()

	return &CreateRunResult{RunID: runID, SessionID: session.GetId()}, nil
}

// Complete 承接 Agent 的"目标达成"声明：关闭录制上下文→移交完整轨迹给
// Crystallizer→返回结晶结果引用；无论结晶成败都释放浏览器会话。
// 结晶失败原因原样透传（Run 标记 crystallize_failed，可经 State 查询）。
func (s *ExploreService) Complete(ctx context.Context, runID string) (*CrystallizeOutcome, error) {
	run, err := s.get(runID)
	if err != nil {
		return nil, err
	}
	run.mu.Lock()
	defer run.mu.Unlock()
	if run.state != RunActive {
		return nil, fmt.Errorf("orchestrator: run %s 处于 %s 状态，不能结束", runID, run.state)
	}

	// 先关录制再结晶：移交时刻轨迹已定格，结晶期不会混入新条目。
	run.trace.Close()
	defer run.closeSession(ctx)

	if s.cryst == nil {
		run.state = RunCrystallizeFailed
		return nil, ErrCrystallizerNotConfigured
	}
	outcome, err := s.cryst.Crystallize(ctx, run.trace.Meta(), run.trace.Entries())
	if err != nil {
		run.state = RunCrystallizeFailed
		return nil, err
	}
	run.state = RunCompleted
	return outcome, nil
}

// Abandon 承接 Agent 的"放弃"声明：不触发结晶，关闭录制上下文但保留轨迹
// （Store 里仍可查，供审计），释放浏览器会话。
func (s *ExploreService) Abandon(ctx context.Context, runID string) error {
	run, err := s.get(runID)
	if err != nil {
		return err
	}
	run.mu.Lock()
	defer run.mu.Unlock()
	if run.state != RunActive {
		return fmt.Errorf("orchestrator: run %s 处于 %s 状态，不能放弃", runID, run.state)
	}
	run.trace.Close()
	run.state = RunAbandoned
	run.closeSession(ctx)
	return nil
}

// MarkStep 把 Agent 的步级成功/失败判定写进轨迹。判定本身是 Agent 的思考
// 产物（I-6）：底座只承接标记，绝不自行推断哪步是死胡同。
func (s *ExploreService) MarkStep(runID, stepID string, verdict recorder.StepVerdict) error {
	run, err := s.get(runID)
	if err != nil {
		return err
	}
	return run.trace.Mark(stepID, verdict)
}

// State 返回 Run 的当前状态，供调用方查询结晶成败等结局。
func (s *ExploreService) State(runID string) (RunState, bool) {
	run, err := s.get(runID)
	if err != nil {
		return "", false
	}
	run.mu.Lock()
	defer run.mu.Unlock()
	return run.state, true
}

func (s *ExploreService) nextRunID() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.idgen()
}

func (s *ExploreService) get(runID string) (*exploreRun, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	run, ok := s.runs[runID]
	if !ok {
		return nil, fmt.Errorf("orchestrator: 探索 run %q 不存在", runID)
	}
	return run, nil
}

// closeSession 尽力释放浏览器会话与传输连接。释放失败只能吞掉：Run 结局
// （结晶结果/放弃）不应被清理噪声覆盖；泄漏兜底属 browser-runtime-lifecycle。
// 调用方须持有 run.mu。
func (r *exploreRun) closeSession(ctx context.Context) {
	if r.client != nil {
		_, _ = r.client.CloseSession(ctx, &browsernode.CloseSessionRequest{Session: r.session})
		r.client = nil
	}
	if r.release != nil {
		_ = r.release()
		r.release = nil
	}
}

// nextStepID 生成 Run 内自增步 ID（调用方未显式提供 step_id 时）。
// 调用方须持有 run.mu。
func (r *exploreRun) nextStepID() string {
	r.stepSeq++
	return fmt.Sprintf("step-%d", r.stepSeq)
}

// snapshotResponse 经 BrowserNode.Snapshot 采集原始响应。调用方须持有
// run.mu。Observe 需要同时保留 request/response，才能由 sensing 对调用方
// 声明的 channels 做完整性与 snapshot/epoch 对齐校验。
func (r *exploreRun) snapshotResponse(ctx context.Context, channels []browsernode.SnapshotChannel, ocrRegions []*browsernode.BoundingBox) (*browsernode.SnapshotRequest, *browsernode.SnapshotResponse, error) {
	req := &browsernode.SnapshotRequest{
		Session:    r.session,
		Page:       r.page,
		Channels:   append([]browsernode.SnapshotChannel(nil), channels...),
		OcrRegions: append([]*browsernode.BoundingBox(nil), ocrRegions...),
	}
	resp, err := r.client.Snapshot(ctx, req)
	if err != nil {
		return req, nil, err
	}
	return req, resp, nil
}

// snapshot 保留 act 等既有调用方的兼容语义：空 channels 由 BrowserNode 按
// 旧契约采集至少 AX-tree 与 screenshot。
func (r *exploreRun) snapshot(ctx context.Context) (*browsernode.MultimodalSnapshot, error) {
	_, resp, err := r.snapshotResponse(ctx, nil, nil)
	if err != nil {
		return nil, err
	}
	return resp.GetSnapshot(), nil
}

// rememberAx 用最新快照整体替换 ref 缓存：旧页面的 ref 语义随导航/重渲染
// 失效，保留会让定位器候选采到过期 role/name。调用方须持有 run.mu。
func (r *exploreRun) rememberAx(views []AxNodeView) {
	m := make(map[int64]recorder.AxInfo, len(views))
	for _, v := range views {
		m[v.Ref] = recorder.AxInfo{Ref: v.Ref, Role: v.Role, Name: v.Name}
	}
	r.axCache = m
}

// rememberActionCandidates 用最新感知结果整体替换动作候选缓存。只有 sensing
// 判为 safe 的候选进入此缓存；旧页面 ref 随快照替换立即失效。
func (r *exploreRun) rememberActionCandidates(nodes []*browsernode.AxNode) {
	m := make(map[int64]*browsernode.AxNode, len(nodes))
	for _, node := range nodes {
		if node == nil || node.GetRef() == nil || node.GetRef().GetId() == 0 {
			continue
		}
		m[node.GetRef().GetId()] = cloneAxNode(node)
	}
	r.actionCandidates = m
}

// rememberPageState 保存 sensing 已归一化的页面事实副本，避免调用方修改
// ObserveResult 后污染 Run 内 extract 绑定。调用方须持有 run.mu。
func (r *exploreRun) rememberPageState(state *browsernode.PageState) {
	if state == nil {
		r.latestPageState = nil
		return
	}
	r.latestPageState = clonePageState(state)
}
