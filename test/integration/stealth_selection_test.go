//go:build integration

// stealth_selection_test.go 是 stealth-ladder-tiers 的控制面 e2e（tasks 7.10，对齐
// SC3/SC4）：以 fake 会话池 + fake 探针 + 内存记忆 backend 走通"多站选档 × gate 层、
// 被拦升档路径、硬挑战升级人工止损、记忆命中/定期重探针"整链，证明选档编排在无真实
// 驱动/无 Agent 下确定性、零 Token 成立（I-6/I-4）。
//
// 真实驱动（T0 curl_cffi/T1 Patchright/T3 camoufox）与真实 Chrome e2e 属实施 gate
// 5.3（当前未落地）；本控制面 e2e 用 fake 驱动锁定选档/升档/升级/记忆语义，真实驱动
// 就绪后经 BrowserNode 契约注入、本编排零改动（I-1）。
package integration

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/WW-AI-Lab/Agent-RPA/internal/stealth"
	"github.com/WW-AI-Lab/Agent-RPA/internal/transport/core"
)

// --- e2e fake：会话池 / 探针 / 记忆 backend ---

type e2ePool struct {
	mu       sync.Mutex
	seq      int
	acquired []core.Tier
	released int
}

func (p *e2ePool) Acquire(ctx context.Context, req core.IdentityRequest, tier core.Tier) (core.Session, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.seq++
	p.acquired = append(p.acquired, tier)
	return &e2eSession{id: fmt.Sprintf("s%d", p.seq), tier: tier}, nil
}

func (p *e2ePool) Release(ctx context.Context, s core.Session) error {
	p.mu.Lock()
	p.released++
	p.mu.Unlock()
	return nil
}

type e2eSession struct {
	id   string
	tier core.Tier
}

func (s *e2eSession) ID() string                                            { return s.id }
func (s *e2eSession) State() core.State                                     { return core.StateReady }
func (s *e2eSession) Identity() core.Identity                               { return core.Identity{} }
func (s *e2eSession) Tier() core.Tier                                       { return s.tier }
func (s *e2eSession) MarkBusy(ctx context.Context) error                    { return nil }
func (s *e2eSession) Complete(ctx context.Context) error                    { return nil }
func (s *e2eSession) Recover(ctx context.Context, cp core.Checkpoint) error { return nil }
func (s *e2eSession) Reuse(ctx context.Context) error                       { return nil }
func (s *e2eSession) Drain(ctx context.Context) error                       { return nil }
func (s *e2eSession) Close(ctx context.Context) error                       { return nil }
func (s *e2eSession) Node() core.BrowserNode                                { return nil }
func (s *e2eSession) Handle() core.SessionHandle                            { return core.SessionHandle{ID: s.id} }
func (s *e2eSession) Page() core.PageRef                                    { return core.PageRef{} }

// e2eProbe 按域返回预置探针信号（模拟不同站点的 gate 层）。
type e2eProbe struct {
	byDomain map[string]stealth.ProbeSignal
	mu       sync.Mutex
	calls    map[string]int
}

func (p *e2eProbe) Run(ctx context.Context, domain string) (stealth.ProbeSignal, error) {
	p.mu.Lock()
	if p.calls == nil {
		p.calls = map[string]int{}
	}
	p.calls[domain]++
	p.mu.Unlock()
	return p.byDomain[domain], nil
}

func (p *e2eProbe) countFor(domain string) int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.calls[domain]
}

type e2eMemBackend struct {
	mu   sync.Mutex
	rows map[string][2]string
}

func newE2EMemBackend() *e2eMemBackend { return &e2eMemBackend{rows: map[string][2]string{}} }

func (b *e2eMemBackend) Put(ctx context.Context, domain, tier, identity string) error {
	b.mu.Lock()
	b.rows[domain] = [2]string{tier, identity}
	b.mu.Unlock()
	return nil
}

func (b *e2eMemBackend) Get(ctx context.Context, domain string) (string, string, bool, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	row, ok := b.rows[domain]
	if !ok {
		return "", "", false, nil
	}
	return row[0], row[1], true, nil
}

// TestStealthE2EMultiSiteSelection（SC3）：多站按 gate 层选最小够用档。
func TestStealthE2EMultiSiteSelection(t *testing.T) {
	ctx := context.Background()
	pool := &e2ePool{}
	probe := &e2eProbe{byDomain: map[string]stealth.ProbeSignal{
		"static.example":   {},                    // 无 gate → T0
		"jsonly.example":   {RequiresJS: true},    // ①JS 指纹 → T1
		"protocol.example": {ProtocolBlock: true}, // ③协议层 → T2
	}}
	sel := stealth.NewSelector(pool, stealth.WithProbe(probe))

	want := map[string]core.Tier{
		"static.example":   core.TierT0,
		"jsonly.example":   core.TierT1,
		"protocol.example": core.TierT2,
	}
	for domain, wantTier := range want {
		esc, err := sel.Acquire(ctx, core.IdentityRequest{Domain: domain, Identity: "A"})
		if err != nil {
			t.Fatalf("%s Acquire: %v", domain, err)
		}
		if esc.Tier() != wantTier {
			t.Fatalf("%s 选档 = %s，期望 %s", domain, stealth.TierName(esc.Tier()), stealth.TierName(wantTier))
		}
	}
}

// TestStealthE2EBlockedUpgradePath（SC3）：被拦逐档升到过 + 记忆上调。
func TestStealthE2EBlockedUpgradePath(t *testing.T) {
	ctx := context.Background()
	pool := &e2ePool{}
	backend := newE2EMemBackend()
	mem := stealth.NewStore(backend)
	probe := &e2eProbe{byDomain: map[string]stealth.ProbeSignal{"climb.example": {RequiresJS: true}}} // 起于 T1
	sel := stealth.NewSelector(pool, stealth.WithMemory(mem), stealth.WithProbe(probe))

	esc, err := sel.Acquire(ctx, core.IdentityRequest{Domain: "climb.example", Identity: "A"})
	if err != nil {
		t.Fatalf("Acquire: %v", err)
	}
	// T1 被拦 → T2；T2 成功。
	if err := esc.OnFailure(ctx, stealth.ProbeSignal{ChallengePage: true}); err != nil {
		t.Fatalf("升档: %v", err)
	}
	if esc.Tier() != core.TierT2 {
		t.Fatalf("被拦应升到 T2，实际 %s", stealth.TierName(esc.Tier()))
	}
	if err := esc.Success(ctx); err != nil {
		t.Fatalf("Success: %v", err)
	}
	// 记忆上调为 T2，后续同域直接命中 T2（跳过探针）。
	esc2, err := sel.Acquire(ctx, core.IdentityRequest{Domain: "climb.example", Identity: "A"})
	if err != nil {
		t.Fatalf("二次 Acquire: %v", err)
	}
	if esc2.Tier() != core.TierT2 {
		t.Fatalf("二次应命中记忆直接用 T2，实际 %s", stealth.TierName(esc2.Tier()))
	}
	if probe.countFor("climb.example") != 1 {
		t.Fatalf("命中记忆应只在首次探针 1 次，实际 %d", probe.countFor("climb.example"))
	}
}

// TestStealthE2EHardChallengeEscalation（SC4）：硬目标命中硬挑战升级人工止损。
func TestStealthE2EHardChallengeEscalation(t *testing.T) {
	ctx := context.Background()
	pool := &e2ePool{}
	var events []stealth.EscalationEvent
	probe := &e2eProbe{byDomain: map[string]stealth.ProbeSignal{"captcha.example": {ProtocolBlock: true}}} // T2
	sel := stealth.NewSelector(pool,
		stealth.WithProbe(probe),
		stealth.WithEscalationSink(func(e stealth.EscalationEvent) { events = append(events, e) }),
	)
	esc, err := sel.Acquire(ctx, core.IdentityRequest{Domain: "captcha.example", Identity: "A"})
	if err != nil {
		t.Fatalf("Acquire: %v", err)
	}
	startTier := esc.Tier()
	err = esc.OnFailure(ctx, stealth.ProbeSignal{HardChallenge: true})
	if !errors.Is(err, stealth.ErrEscalatedToHuman) {
		t.Fatalf("硬挑战应升级人工止损，实际 %v", err)
	}
	if esc.Tier() != startTier {
		t.Fatal("硬挑战不应升档硬闯")
	}
	if len(events) != 1 || events[0].Domain != "captcha.example" {
		t.Fatalf("应产出 1 条含域的升级事件，实际 %+v", events)
	}
}

// TestStealthE2EMemoryHitAndReprobe（SC3/R1）：同域命中记忆直接用档；记忆过期触发重探针复核。
func TestStealthE2EMemoryHitAndReprobe(t *testing.T) {
	ctx := context.Background()
	pool := &e2ePool{}
	backend := newE2EMemBackend()
	clk := &e2eClock{}
	mem := stealth.NewStore(backend, stealth.WithClock(clk.now))
	probe := &e2eProbe{byDomain: map[string]stealth.ProbeSignal{"drift.example": {}}} // 重探针发现无 gate
	sel := stealth.NewSelector(pool, stealth.WithMemory(mem), stealth.WithProbe(probe))

	// 首次成功后记忆 T2。
	_ = mem.Remember(ctx, "drift.example", core.TierT2, "A")
	// 命中记忆直接用 T2、跳过探针。
	esc, _ := sel.Acquire(ctx, core.IdentityRequest{Domain: "drift.example", Identity: "A"})
	if esc.Tier() != core.TierT2 || probe.countFor("drift.example") != 0 {
		t.Fatalf("应命中记忆用 T2 跳过探针，tier=%s probe=%d", stealth.TierName(esc.Tier()), probe.countFor("drift.example"))
	}
	// 时间推进超过重探针周期 → 记忆过期 → 重探针发现更低档够用（无 gate → T0）。
	clk.advance(stealth.ReprobeInterval + time.Second)
	esc2, _ := sel.Acquire(ctx, core.IdentityRequest{Domain: "drift.example", Identity: "A"})
	if probe.countFor("drift.example") != 1 {
		t.Fatalf("记忆过期应重探针 1 次，实际 %d", probe.countFor("drift.example"))
	}
	if esc2.Tier() != core.TierT0 {
		t.Fatalf("重探针发现无 gate 应下调至 T0，实际 %s", stealth.TierName(esc2.Tier()))
	}
}

type e2eClock struct {
	mu sync.Mutex
	t  time.Time
}

func (c *e2eClock) now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.t.IsZero() {
		c.t = time.Date(2026, 7, 12, 0, 0, 0, 0, time.UTC)
	}
	return c.t
}

func (c *e2eClock) advance(d time.Duration) {
	c.mu.Lock()
	if c.t.IsZero() {
		c.t = time.Date(2026, 7, 12, 0, 0, 0, 0, time.UTC)
	}
	c.t = c.t.Add(d)
	c.mu.Unlock()
}
