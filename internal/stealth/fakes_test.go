package stealth

import (
	"context"
	"fmt"
	"sync"
	"time"

	"github.com/WW-AI-Lab/Agent-RPA/internal/transport/core"
)

// 本文件是 stealth 单测的契约边界 fake（守 I-1：选档器只依赖注入接口）：
// fakePool / fakeProbe / fakeMemBackend / fakeSession 只做断言所需最小状态维护，
// 不模拟真实进程/网络/自检语义。

// fakeSession 是 core.Session 的最小实现，只承载池调度断言所需的 id/identity/tier。
type fakeSession struct {
	id       string
	identity core.Identity
	tier     core.Tier
}

func (s *fakeSession) ID() string                                            { return s.id }
func (s *fakeSession) State() core.State                                     { return core.StateReady }
func (s *fakeSession) Identity() core.Identity                               { return s.identity }
func (s *fakeSession) Tier() core.Tier                                       { return s.tier }
func (s *fakeSession) MarkBusy(ctx context.Context) error                    { return nil }
func (s *fakeSession) Complete(ctx context.Context) error                    { return nil }
func (s *fakeSession) Recover(ctx context.Context, cp core.Checkpoint) error { return nil }
func (s *fakeSession) Reuse(ctx context.Context) error                       { return nil }
func (s *fakeSession) Drain(ctx context.Context) error                       { return nil }
func (s *fakeSession) Close(ctx context.Context) error                       { return nil }
func (s *fakeSession) Node() core.BrowserNode                                { return nil }
func (s *fakeSession) Handle() core.SessionHandle                            { return core.SessionHandle{ID: s.id} }
func (s *fakeSession) Page() core.PageRef                                    { return core.PageRef{} }

// fakePool 记录每次 Acquire 的 tier 与 Release 的会话，返回携带该 tier 的 fakeSession。
// 用于断言"升档=换会话（Release 旧 + Acquire 新档）"与"选档落地档位"。
type fakePool struct {
	mu           sync.Mutex
	seq          int
	acquireTiers []core.Tier
	released     []string
	acquireErr   error
	releaseErr   error
}

func (p *fakePool) Acquire(ctx context.Context, req core.IdentityRequest, tier core.Tier) (core.Session, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.acquireErr != nil {
		return nil, p.acquireErr
	}
	p.acquireTiers = append(p.acquireTiers, tier)
	p.seq++
	return &fakeSession{
		id:       fmt.Sprintf("sess-%d", p.seq),
		identity: core.Identity{Spec: core.IdentitySpec{Profile: "p", Seed: req.Identity}},
		tier:     tier,
	}, nil
}

func (p *fakePool) Release(ctx context.Context, s core.Session) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.releaseErr != nil {
		return p.releaseErr
	}
	p.released = append(p.released, s.ID())
	return nil
}

func (p *fakePool) tiers() []core.Tier {
	p.mu.Lock()
	defer p.mu.Unlock()
	return append([]core.Tier(nil), p.acquireTiers...)
}

func (p *fakePool) releaseCount() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return len(p.released)
}

// fakeProbe 返回预置信号，并记录被调用次数（断言"命中记忆跳过探针"用）。
type fakeProbe struct {
	sig   ProbeSignal
	err   error
	mu    sync.Mutex
	calls int
}

func (p *fakeProbe) Run(ctx context.Context, domain string) (ProbeSignal, error) {
	p.mu.Lock()
	p.calls++
	p.mu.Unlock()
	return p.sig, p.err
}

func (p *fakeProbe) count() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.calls
}

// fakeMemBackend 是 MemoryBackend 的内存实现（对齐 SITE_MEMORY{domain,best_tier,
// best_identity} 三列），供记忆策略离线单测；记录写入序列以断言更新策略。
type fakeMemBackend struct {
	mu     sync.Mutex
	rows   map[string][2]string // domain → {best_tier, best_identity}
	puts   []string             // 写入序列（"domain=tier/identity"），断言更新顺序
	putErr error
	getErr error
}

func newFakeMemBackend() *fakeMemBackend {
	return &fakeMemBackend{rows: map[string][2]string{}}
}

func (b *fakeMemBackend) Put(ctx context.Context, domain, bestTier, bestIdentity string) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.putErr != nil {
		return b.putErr
	}
	b.rows[domain] = [2]string{bestTier, bestIdentity}
	b.puts = append(b.puts, fmt.Sprintf("%s=%s/%s", domain, bestTier, bestIdentity))
	return nil
}

func (b *fakeMemBackend) Get(ctx context.Context, domain string) (string, string, bool, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.getErr != nil {
		return "", "", false, b.getErr
	}
	row, ok := b.rows[domain]
	if !ok {
		return "", "", false, nil
	}
	return row[0], row[1], true, nil
}

// fakeClock 是可推进的注入时钟，用于重探针 TTL 的确定性测试（不真实 sleep）。
type fakeClock struct {
	mu sync.Mutex
	t  time.Time
}

func newFakeClock() *fakeClock {
	return &fakeClock{t: time.Date(2026, 7, 12, 0, 0, 0, 0, time.UTC)}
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
