// Package pool 是浏览器运行时的 session-pool 能力切片：拥有跨会话调度——
// 暖复用/冷启动决策、Parked 池（LRU+TTL）、按域并发/速率护栏与可选代理出口
// 分配（design.md「Boundaries and Ownership」）。
//
// 本包只消费 core 定义的 Launcher/ProfileStore/Session 接口，不 import 任何
// 具体驱动或其它切片实现（I-1）："选哪个会话/身份"在此决策，"单会话如何演进"
// 归 browser-lifecycle。护栏计数与池容量是本包独占状态：创建/暖复用 +1、
// 归还/回收 -1；崩溃恢复（Session.Recover）是活动态内部事件、不经本包，
// 从而四路径下计数不重复不泄漏（design.md 风险项）。
package pool

import (
	"container/list"
	"context"
	"errors"
	"log/slog"
	"sync"
	"time"

	"github.com/WW-AI-Lab/Agent-RPA/internal/transport/core"
)

// 池的失败语义用导出错误变量表达：调用方以 errors.Is 判定，不解析错误文案。
var (
	// ErrRateLimited：域会话创建速率超过配置的 RatePerSec。速率超限选择快速
	// 拒绝而非排队——排队只会把突发延后放大，快速拒绝让上游（Orchestrator/批量层）
	// 自行退避（session-pool spec「速率上限限流」）。
	ErrRateLimited = errors.New("session-pool: 域会话创建速率超限")
	// ErrNoLauncher：空池形态（无真实驱动装配）下无法冷启动（I-6 合法形态）。
	ErrNoLauncher = errors.New("session-pool: 未装配 launcher，无法冷启动")
	// ErrNoProfiles：空池形态下无法选取身份。
	ErrNoProfiles = errors.New("session-pool: 未装配 profile 库，无法选取身份")
	// ErrUnknownSession：Release 收到不属于本池（或已归还过）的会话。显式报错
	// 以暴露"重复归还导致护栏计数漂移"，而非静默吞掉。
	ErrUnknownSession = errors.New("session-pool: 会话不属于本池或已归还")
)

// EgressAllocator 是可选代理出口池的分配入口。默认本地直连（蓝图 03 §7：本机
// IP 与宿主指纹天然自洽为最优形态），仅站点策略/身份声誉风险时由实现返回
// (proxy, true)。定义在 pool 包内而非 core：出口分配属于调度关注点、消费者只有
// 本包，放 core 会过早扩大共享契约面。
type EgressAllocator interface {
	Allocate(req core.IdentityRequest) (proxy *core.ProxySpec, ok bool)
}

// Option 注入 Pool 的可替换依赖（时钟/出口分配器），让 TTL、速率与出口编排
// 行为可被确定性单测，而非依赖真实时间或真实代理池。
type Option func(*Pool)

// WithClock 注入时钟；缺省 time.Now。TTL 回收与速率限流都读它，测试据此制造
// "过期"与"超速"而不 sleep。
func WithClock(now func() time.Time) Option {
	return func(p *Pool) { p.now = now }
}

// WithEgressAllocator 注入代理出口分配器；缺省无分配器，一律本地直连。
func WithEgressAllocator(a EgressAllocator) Option {
	return func(p *Pool) { p.egress = a }
}

// parkKey 以逻辑身份为 Parked 池主键；档位兼容性按候选逐一用 Tier.Compatible
// 过滤（见 reuseLocked），不并入键——从而天然支持期望档位 Unspecified 的
// "任意兼容"语义，且不产生按档位的键膨胀（session-pool spec「同身份且兼容档位」）。
type parkKey = core.IdentitySpec

// parkedSession 是 Parked 池中的一项：会话句柄 + 复用匹配所需的 (identity, tier)
// + 入池时刻（TTL 判定基准）。
type parkedSession struct {
	session  core.Session
	spec     core.IdentitySpec
	tier     core.Tier
	parkedAt time.Time
}

// activeEntry 记住会话借出时归属的域：Release 据此归还正确域的并发配额，
// 无需调用方重传 Domain（少一处出错面，护栏计数集中在池单点管理）。
type activeEntry struct {
	session core.Session
	domain  string
}

// Pool 是会话池调度器。launcher/profiles 允许为 nil（本 change 无真实驱动时的
// 空池形态，I-6）：此时 Acquire 返回明确错误、Drain 返回 0，组件仍可正常启停。
type Pool struct {
	cfg      core.RuntimeConfig
	launcher core.Launcher
	profiles core.ProfileStore
	logger   *slog.Logger
	now      func() time.Time
	egress   EgressAllocator

	mu     sync.Mutex
	guards map[string]*domainGuard     // 按域护栏（惰性创建，上限固定）
	active map[string]activeEntry      // 已借出未归还，按 session ID 索引
	lru    *list.List                  // Parked 全局 LRU；Front=最近入池，Back=最久未用
	index  map[parkKey][]*list.Element // 身份 → 该身份的 Parked 元素（尾部最新），暖复用快查
}

// New 创建会话池。logger 为 nil 时用 slog.Default。
func New(cfg core.RuntimeConfig, launcher core.Launcher, profiles core.ProfileStore, logger *slog.Logger, opts ...Option) *Pool {
	if logger == nil {
		logger = slog.Default()
	}
	p := &Pool{
		cfg:      cfg,
		launcher: launcher,
		profiles: profiles,
		logger:   logger.With("component", "session-pool"),
		now:      time.Now,
		guards:   make(map[string]*domainGuard),
		active:   make(map[string]activeEntry),
		lru:      list.New(),
		index:    make(map[parkKey][]*list.Element),
	}
	for _, opt := range opts {
		opt(p)
	}
	return p
}

// Acquire 为一次请求调度会话。护栏检查顺序为"先速率、后并发"：速率超限快速
// 拒绝（不占并发队列）；并发满则在 ctx 生命内阻塞排队，直到有空位释放或取消。
// 拿到并发配额后再选身份并暖复用/冷启动；任何后续失败都归还配额，不泄漏。
func (p *Pool) Acquire(ctx context.Context, req core.IdentityRequest, tier core.Tier) (core.Session, error) {
	guard := p.guardFor(req.Domain)

	// 速率令牌在入口消费、失败不退还：偏保守的计费保护目标域，避免失败重试
	// 绕过限速（session-pool spec「不超过配置速率」）。
	if err := guard.allowRate(p.now()); err != nil {
		return nil, err
	}
	// 并发配额（暖复用与冷启动都 +1：均为一个进入活动态的会话）。
	if err := guard.acquireSlot(ctx); err != nil {
		return nil, err
	}

	session, err := p.provision(ctx, req, tier)
	if err != nil {
		guard.releaseSlot()
		return nil, err
	}

	p.mu.Lock()
	p.active[session.ID()] = activeEntry{session: session, domain: req.Domain}
	p.mu.Unlock()
	return session, nil
}

// provision 决策暖复用还是冷启动，并处理可选代理出口编排。
// 出口分配必须在 Select 之前：把出口地理写回 req.ProxyGeo，让 profile 库选出
// 地理一致的身份（session-pool spec「策略要求时分配出口并交自检校验」/ I-3）。
func (p *Pool) provision(ctx context.Context, req core.IdentityRequest, tier core.Tier) (core.Session, error) {
	var proxy *core.ProxySpec
	if p.cfg.Proxy.Enabled && p.egress != nil {
		if pr, ok := p.egress.Allocate(req); ok {
			proxy = pr
			// 取副本再取址：避免把分配器内部结构的地址泄漏给下游。
			geo := pr.Geo
			req.ProxyGeo = &geo
		}
	}

	if p.profiles == nil {
		return nil, ErrNoProfiles
	}
	id, err := p.profiles.Select(req)
	if err != nil {
		return nil, err
	}

	if p.cfg.Pool.WarmReuse {
		p.mu.Lock()
		reused := p.reuseLocked(id.Spec, tier)
		p.mu.Unlock()
		if reused != nil {
			// 暖复用：Parked→Ready（复用后仍经 Warming 自检门复检，由 Session 实现）。
			if err := reused.Reuse(ctx); err != nil {
				// 复检不过等失败：关闭该会话并降级为冷启动兜底，不让坏会话上场。
				_ = reused.Close(ctx)
				p.logger.Warn("warm reuse rejected, fallback to cold start",
					"session_id", reused.ID(), "error", err)
			} else {
				p.logger.Debug("warm reuse hit", "session_id", reused.ID())
				return reused, nil
			}
		}
	}

	if p.launcher == nil {
		return nil, ErrNoLauncher
	}
	// 冷启动：Idle→Launching→Warming(自检门)→Ready，proxy 作为自检门地理约束。
	return p.launcher.Launch(ctx, id, tier, proxy)
}

// reuseLocked 在 Parked 池中查找同身份且档位兼容的会话（最近入池优先，贴近
// "同一身份连续在线"），命中则从池与索引移除并返回；未命中返回 nil。调用者持锁。
func (p *Pool) reuseLocked(spec core.IdentitySpec, tier core.Tier) core.Session {
	slice := p.index[spec]
	for i := len(slice) - 1; i >= 0; i-- {
		elem := slice[i]
		ps := elem.Value.(*parkedSession)
		if tier.Compatible(ps.tier) {
			p.removeParkedLocked(elem, ps)
			return ps.session
		}
	}
	return nil
}

// Release 归还会话：先释放该域并发配额，再 Drain（Ready→Draining→Parked）并入
// Parked 池；入池后若超 max_idle 则 LRU 淘汰最久未用者并关闭。Drain 失败则直接
// 关闭以防泄漏。会话不属于本池（或重复归还）返回 ErrUnknownSession。
func (p *Pool) Release(ctx context.Context, s core.Session) error {
	p.mu.Lock()
	entry, ok := p.active[s.ID()]
	if ok {
		delete(p.active, s.ID())
	}
	p.mu.Unlock()
	if !ok {
		return ErrUnknownSession
	}

	// 归还并发配额（-1）：会话即将离开活动态，放行可能在排队的 Acquire。
	p.guardFor(entry.domain).releaseSlot()

	if err := s.Drain(ctx); err != nil {
		_ = s.Close(ctx)
		p.logger.Warn("drain failed, session closed", "session_id", s.ID(), "error", err)
		return err
	}

	p.mu.Lock()
	p.parkLocked(s)
	victims := p.evictOverCapacityLocked()
	p.mu.Unlock()

	for _, v := range victims {
		_ = v.Close(ctx) // 锁外关闭：Close 可能触及进程 I/O，不占池锁。
		p.logger.Debug("parked session evicted (LRU)", "session_id", v.ID())
	}
	return nil
}

// Sweep 回收驻留超过 ParkedTTL 的 Parked 会话并关闭（按注入时钟判定）。
// 导出以便测试与上层定时器触发；ParkedTTL<=0 表示不设 TTL、直接返回。
func (p *Pool) Sweep() {
	ttl := p.cfg.Pool.ParkedTTL
	if ttl <= 0 {
		return
	}
	now := p.now()

	p.mu.Lock()
	var expired []core.Session
	for e := p.lru.Front(); e != nil; {
		next := e.Next()
		ps := e.Value.(*parkedSession)
		if now.Sub(ps.parkedAt) >= ttl {
			p.removeParkedLocked(e, ps)
			expired = append(expired, ps.session)
		}
		e = next
	}
	p.mu.Unlock()

	for _, s := range expired {
		_ = s.Close(context.Background())
		p.logger.Debug("parked session reclaimed (TTL)", "session_id", s.ID())
	}
}

// Drain 关闭全部会话（Parked + 活动），返回成功关闭数。用于 daemon 优雅停止：
// 停机后无残留 Parked 进程（守无泄漏 / 回滚验证）。空池返回 0。
func (p *Pool) Drain(ctx context.Context) int {
	p.mu.Lock()
	var all []core.Session
	for e := p.lru.Front(); e != nil; e = e.Next() {
		all = append(all, e.Value.(*parkedSession).session)
	}
	for _, entry := range p.active {
		all = append(all, entry.session)
	}
	// 全量收尾：清空池结构并重置护栏（活动会话已被纳入关闭列表，配额随之归零）。
	p.lru.Init()
	p.index = make(map[parkKey][]*list.Element)
	p.active = make(map[string]activeEntry)
	p.guards = make(map[string]*domainGuard)
	p.mu.Unlock()

	closed := 0
	for _, s := range all {
		if err := s.Close(ctx); err != nil {
			p.logger.Warn("close failed during drain", "session_id", s.ID(), "error", err)
			continue
		}
		closed++
	}
	return closed
}

// parkLocked 把会话按身份索引放入 Parked 池并置于 LRU 最前（最近使用）。持锁调用。
func (p *Pool) parkLocked(s core.Session) {
	ps := &parkedSession{
		session:  s,
		spec:     s.Identity().Spec,
		tier:     s.Tier(),
		parkedAt: p.now(),
	}
	elem := p.lru.PushFront(ps)
	p.index[ps.spec] = append(p.index[ps.spec], elem)
}

// evictOverCapacityLocked 在 Parked 池超过 max_idle 时淘汰最久未用者，返回待关闭
// 的会话（关闭在锁外做）。MaxIdle<=0 视为不限容量（不淘汰），避免与暖复用相悖。
func (p *Pool) evictOverCapacityLocked() []core.Session {
	max := p.cfg.Pool.MaxIdle
	if max <= 0 {
		return nil
	}
	var victims []core.Session
	for p.lru.Len() > max {
		back := p.lru.Back()
		ps := back.Value.(*parkedSession)
		p.removeParkedLocked(back, ps)
		victims = append(victims, ps.session)
	}
	return victims
}

// removeParkedLocked 从 LRU 与身份索引中同时移除一个 Parked 元素。持锁调用。
func (p *Pool) removeParkedLocked(elem *list.Element, ps *parkedSession) {
	p.lru.Remove(elem)
	slice := p.index[ps.spec]
	for i, e := range slice {
		if e == elem {
			slice = append(slice[:i], slice[i+1:]...)
			break
		}
	}
	if len(slice) == 0 {
		delete(p.index, ps.spec)
	} else {
		p.index[ps.spec] = slice
	}
}

// guardFor 惰性获取/创建目标域护栏；护栏上限在创建时按配置固定，之后不再变更。
func (p *Pool) guardFor(domain string) *domainGuard {
	p.mu.Lock()
	defer p.mu.Unlock()
	if g, ok := p.guards[domain]; ok {
		return g
	}
	g := newDomainGuard(p.cfg.Guardrail.For(domain))
	p.guards[domain] = g
	return g
}
