package pool

import (
	"context"
	"fmt"
	"sync"
	"time"

	"github.com/WW-AI-Lab/Agent-RPA/internal/transport/core"
)

// 本文件是 session-pool 单测的契约边界：三个 fake 分别实现 core.Session /
// core.ProfileStore / core.Launcher（守 I-1：池只依赖 core 接口，不碰驱动/切片）。
// fake 只做池断言所需的最小状态维护，不模拟真实进程/自检门语义。

// fakeSession 内部持一个状态字段与各方法调用计数，供池断言复用/回收/关闭发生。
type fakeSession struct {
	id       string
	identity core.Identity
	tier     core.Tier

	mu    sync.Mutex
	state core.State

	// reuseErr 非 nil 时模拟"暖复用复检不过"，触发池的关闭并冷启动兜底。
	reuseErr error

	reuseCount    int
	drainCount    int
	closeCount    int
	recoverCount  int
	markBusyCount int
	completeCount int
}

func (s *fakeSession) ID() string                 { return s.id }
func (s *fakeSession) Identity() core.Identity    { return s.identity }
func (s *fakeSession) Tier() core.Tier            { return s.tier }
func (s *fakeSession) Node() core.BrowserNode     { return nil }
func (s *fakeSession) Handle() core.SessionHandle { return core.SessionHandle{ID: s.id} }
func (s *fakeSession) Page() core.PageRef         { return core.PageRef{} }

func (s *fakeSession) State() core.State {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.state
}

func (s *fakeSession) set(st core.State) {
	s.mu.Lock()
	s.state = st
	s.mu.Unlock()
}

func (s *fakeSession) MarkBusy(ctx context.Context) error {
	s.mu.Lock()
	s.markBusyCount++
	s.state = core.StateBusy
	s.mu.Unlock()
	return nil
}

func (s *fakeSession) Complete(ctx context.Context) error {
	s.mu.Lock()
	s.completeCount++
	s.state = core.StateReady
	s.mu.Unlock()
	return nil
}

func (s *fakeSession) Recover(ctx context.Context, cp core.Checkpoint) error {
	s.mu.Lock()
	s.recoverCount++
	s.state = core.StateReady
	s.mu.Unlock()
	return nil
}

func (s *fakeSession) Reuse(ctx context.Context) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.reuseErr != nil {
		return s.reuseErr
	}
	s.reuseCount++
	s.state = core.StateReady
	return nil
}

func (s *fakeSession) Drain(ctx context.Context) error {
	s.mu.Lock()
	s.drainCount++
	s.state = core.StateParked
	s.mu.Unlock()
	return nil
}

func (s *fakeSession) Close(ctx context.Context) error {
	s.mu.Lock()
	s.closeCount++
	s.state = core.StateIdle
	s.mu.Unlock()
	return nil
}

func (s *fakeSession) counts() (reuse, drain, closeN, recover int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.reuseCount, s.drainCount, s.closeCount, s.recoverCount
}

// fakeProfileStore 回传可控 Identity 并记录每次收到的 req（断言 ProxyGeo）。
// 缺省行为：身份由 req.Identity（seed）派生，便于用不同 seed 造出不同身份。
type fakeProfileStore struct {
	mu         sync.Mutex
	geo        core.Geo
	selectErr  error
	selectFunc func(req core.IdentityRequest) (core.Identity, error)
	reqs       []core.IdentityRequest
}

func (f *fakeProfileStore) Select(req core.IdentityRequest) (core.Identity, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.reqs = append(f.reqs, req)
	if f.selectErr != nil {
		return core.Identity{}, f.selectErr
	}
	if f.selectFunc != nil {
		return f.selectFunc(req)
	}
	return core.Identity{
		Spec:     core.IdentitySpec{Profile: "p", Seed: req.Identity},
		Geo:      f.geo,
		StateDir: "/state/" + req.Identity,
	}, nil
}

func (f *fakeProfileStore) lastReq() (core.IdentityRequest, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.reqs) == 0 {
		return core.IdentityRequest{}, false
	}
	return f.reqs[len(f.reqs)-1], true
}

// fakeLauncher 记录收到的 (identity, tier, proxy) 并返回处于 Ready 的 fakeSession；
// launchErr 非 nil 时模拟自检拒启（可注入 *core.LaunchError）。
type fakeLauncher struct {
	mu          sync.Mutex
	seq         int
	launchCount int
	launchErr   error

	lastID    core.Identity
	lastTier  core.Tier
	lastProxy *core.ProxySpec
	proxies   []*core.ProxySpec
}

func (l *fakeLauncher) Launch(ctx context.Context, id core.Identity, tier core.Tier, proxy *core.ProxySpec) (core.Session, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.launchCount++
	l.lastID = id
	l.lastTier = tier
	l.lastProxy = proxy
	l.proxies = append(l.proxies, proxy)
	if l.launchErr != nil {
		return nil, l.launchErr
	}
	l.seq++
	return &fakeSession{
		id:       fmt.Sprintf("sess-%d", l.seq),
		identity: id,
		tier:     tier,
		state:    core.StateReady,
	}, nil
}

func (l *fakeLauncher) count() int {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.launchCount
}

func (l *fakeLauncher) proxy() *core.ProxySpec {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.lastProxy
}

// fakeEgress 是可注入的出口分配器：Allocate 依 enabled 决定是否给出出口。
type fakeEgress struct {
	spec *core.ProxySpec
	ok   bool
}

func (e fakeEgress) Allocate(req core.IdentityRequest) (*core.ProxySpec, bool) {
	if !e.ok {
		return nil, false
	}
	return e.spec, true
}

// fakeClock 是注入时钟：TTL/速率测试据此确定性地推进时间，不依赖真实 sleep。
type fakeClock struct {
	mu sync.Mutex
	t  time.Time
}

func newFakeClock() *fakeClock {
	return &fakeClock{t: time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)}
}

func (c *fakeClock) now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.t
}

func (c *fakeClock) advance(d time.Duration) {
	c.mu.Lock()
	c.t = c.t.Add(d)
	c.mu.Unlock()
}

// ---- 白盒断言助手（package pool，可访问内部状态） ----

// activeCount 返回某域当前借出未归还的会话数（护栏计数的权威来源）。
func activeCount(p *Pool, domain string) int {
	p.mu.Lock()
	defer p.mu.Unlock()
	n := 0
	for _, e := range p.active {
		if e.domain == domain {
			n++
		}
	}
	return n
}

// parkedIDs 返回 Parked 池中会话 ID（LRU 顺序：Front 最近→Back 最久）。
func parkedIDs(p *Pool) []string {
	p.mu.Lock()
	defer p.mu.Unlock()
	var ids []string
	for e := p.lru.Front(); e != nil; e = e.Next() {
		ids = append(ids, e.Value.(*parkedSession).session.ID())
	}
	return ids
}

func hasID(ids []string, id string) bool {
	for _, x := range ids {
		if x == id {
			return true
		}
	}
	return false
}
