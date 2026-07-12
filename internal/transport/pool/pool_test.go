package pool

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"testing"
	"time"

	"github.com/WW-AI-Lab/Agent-RPA/internal/transport/core"
)

func testLogger() *slog.Logger {
	return slog.New(slog.NewTextHandler(io.Discard, nil))
}

// baseCfg 返回一份"护栏宽松"的配置：不限速、并发充裕、暖复用开、TTL/容量足够，
// 各测试在此基础上只改动自己关心的字段，避免护栏交叉干扰。
func baseCfg() core.RuntimeConfig {
	return core.RuntimeConfig{
		Pool: core.PoolConfig{MaxIdle: 8, ParkedTTL: 5 * time.Minute, WarmReuse: true},
		Guardrail: core.GuardrailConfig{
			DefaultConcurrency: 8,
			DefaultRatePerSec:  0, // 0 = 不限速
			Domains:            map[string]core.DomainGuardrail{},
		},
		Proxy: core.ProxyConfig{Enabled: false},
	}
}

func req(domain, seed string) core.IdentityRequest {
	return core.IdentityRequest{Domain: domain, Identity: seed}
}

// ---- 3.1 调度与暖复用 ----

// TestAcquireWarmReuseHit：同身份且档位兼容的 Parked 会话被暖复用，不新建进程。
func TestAcquireWarmReuseHit(t *testing.T) {
	profiles := &fakeProfileStore{}
	launcher := &fakeLauncher{}
	p := New(baseCfg(), launcher, profiles, testLogger())
	ctx := context.Background()

	s1, err := p.Acquire(ctx, req("d", "A"), core.TierT2)
	if err != nil {
		t.Fatalf("首次冷启动失败: %v", err)
	}
	if err := p.Release(ctx, s1); err != nil {
		t.Fatalf("归还失败: %v", err)
	}

	s2, err := p.Acquire(ctx, req("d", "A"), core.TierT2)
	if err != nil {
		t.Fatalf("暖复用取会话失败: %v", err)
	}
	if s2.ID() != s1.ID() {
		t.Fatalf("应复用同一会话，得到 %s，期望 %s", s2.ID(), s1.ID())
	}
	if got := launcher.count(); got != 1 {
		t.Fatalf("暖复用不应新建进程，launch 次数=%d，期望 1", got)
	}
	fs := s1.(*fakeSession)
	if reuse, _, _, _ := fs.counts(); reuse != 1 {
		t.Fatalf("Reuse 应被调用 1 次，实际 %d", reuse)
	}
	if s2.State() != core.StateReady {
		t.Fatalf("复用后应为 Ready，实际 %s", s2.State())
	}
}

// TestAcquireUnspecifiedTierReuses：期望档位 Unspecified 视为任意兼容，命中复用。
func TestAcquireUnspecifiedTierReuses(t *testing.T) {
	p := New(baseCfg(), &fakeLauncher{}, &fakeProfileStore{}, testLogger())
	ctx := context.Background()

	s1, _ := p.Acquire(ctx, req("d", "A"), core.TierT2)
	_ = p.Release(ctx, s1)

	s2, err := p.Acquire(ctx, req("d", "A"), core.TierUnspecified)
	if err != nil {
		t.Fatalf("Unspecified 复用失败: %v", err)
	}
	if s2.ID() != s1.ID() {
		t.Fatalf("Unspecified 应复用 T2 会话，得到 %s，期望 %s", s2.ID(), s1.ID())
	}
}

// TestAcquireColdStartMiss：无可复用会话时冷启动新建。
func TestAcquireColdStartMiss(t *testing.T) {
	launcher := &fakeLauncher{}
	p := New(baseCfg(), launcher, &fakeProfileStore{}, testLogger())

	s1, err := p.Acquire(context.Background(), req("d", "A"), core.TierT2)
	if err != nil {
		t.Fatalf("冷启动失败: %v", err)
	}
	if launcher.count() != 1 {
		t.Fatalf("应冷启动 1 次，实际 %d", launcher.count())
	}
	if reuse, _, _, _ := s1.(*fakeSession).counts(); reuse != 0 {
		t.Fatalf("未命中不应调用 Reuse，实际 %d", reuse)
	}
}

// TestAcquireTierIncompatibleColdStart：低档 Parked 会话不可服务更高档请求（低档
// 能力不足以承载高档 gate），不复用、改冷启动（stealth-ladder 降档兼容规则、design D6）。
func TestAcquireTierIncompatibleColdStart(t *testing.T) {
	launcher := &fakeLauncher{}
	p := New(baseCfg(), launcher, &fakeProfileStore{}, testLogger())
	ctx := context.Background()

	s1, _ := p.Acquire(ctx, req("d", "A"), core.TierT1)
	_ = p.Release(ctx, s1)

	// 期望 T2，池中只有更低档 T1：T2.Compatible(T1)==false，应冷启动。
	s2, err := p.Acquire(ctx, req("d", "A"), core.TierT2)
	if err != nil {
		t.Fatalf("档位不兼容冷启动失败: %v", err)
	}
	if launcher.count() != 2 {
		t.Fatalf("档位不兼容应冷启动，launch 次数=%d，期望 2", launcher.count())
	}
	if reuse, _, _, _ := s1.(*fakeSession).counts(); reuse != 0 {
		t.Fatalf("档位不兼容不应复用 s1，Reuse 次数=%d", reuse)
	}
	if s2.ID() == s1.ID() {
		t.Fatalf("不应复用 s1")
	}
	if !hasID(parkedIDs(p), s1.ID()) {
		t.Fatalf("未被复用的 s1 应仍在 Parked 池")
	}
}

// TestAcquireTierDowngradeReuse：更高档 Parked 会话可被更低档请求暖复用（降档兼容，
// 高档能力覆盖低档需求；也让升档留下的高档会话被后续低档请求摊薄成本，design D6）。
func TestAcquireTierDowngradeReuse(t *testing.T) {
	launcher := &fakeLauncher{}
	p := New(baseCfg(), launcher, &fakeProfileStore{}, testLogger())
	ctx := context.Background()

	s1, _ := p.Acquire(ctx, req("d", "A"), core.TierT2)
	_ = p.Release(ctx, s1)

	// 期望 T1，池中有更高档 T2：T1.Compatible(T2)==true，应降档复用而非冷启动。
	s2, err := p.Acquire(ctx, req("d", "A"), core.TierT1)
	if err != nil {
		t.Fatalf("降档复用失败: %v", err)
	}
	if s2.ID() != s1.ID() {
		t.Fatalf("应降档复用 T2 会话，得到 %s，期望 %s", s2.ID(), s1.ID())
	}
	if launcher.count() != 1 {
		t.Fatalf("降档复用不应新建进程，launch 次数=%d，期望 1", launcher.count())
	}
	if reuse, _, _, _ := s1.(*fakeSession).counts(); reuse != 1 {
		t.Fatalf("降档复用应调用 Reuse 1 次，实际 %d", reuse)
	}
}

// ---- 3.2 Parked 池 LRU + TTL ----

// TestReleaseLRUEviction：Parked 超过 max_idle 时淘汰最久未用者并关闭其进程。
func TestReleaseLRUEviction(t *testing.T) {
	cfg := baseCfg()
	cfg.Pool.MaxIdle = 1
	launcher := &fakeLauncher{}
	p := New(cfg, launcher, &fakeProfileStore{}, testLogger())
	ctx := context.Background()

	// 同身份两会话并存（第二次 Acquire 时第一会话仍活动，无 Parked 可复用）。
	s1, _ := p.Acquire(ctx, req("d", "A"), core.TierT2)
	s2, _ := p.Acquire(ctx, req("d", "A"), core.TierT2)
	if launcher.count() != 2 {
		t.Fatalf("应冷启动 2 次，实际 %d", launcher.count())
	}

	_ = p.Release(ctx, s1) // Parked=[s1]
	_ = p.Release(ctx, s2) // Park s2 → 超容量，淘汰最旧 s1

	if _, _, closeN, _ := s1.(*fakeSession).counts(); closeN != 1 {
		t.Fatalf("最久未用的 s1 应被关闭 1 次，实际 %d", closeN)
	}
	if _, _, closeN, _ := s2.(*fakeSession).counts(); closeN != 0 {
		t.Fatalf("s2 不应被关闭，实际 %d", closeN)
	}
	ids := parkedIDs(p)
	if len(ids) != 1 || ids[0] != s2.ID() {
		t.Fatalf("Parked 池应只剩 s2，实际 %v", ids)
	}
}

// TestSweepTTLReclaim：驻留超过 TTL 的 Parked 会话被回收关闭，未过期的保留。
func TestSweepTTLReclaim(t *testing.T) {
	cfg := baseCfg()
	cfg.Pool.ParkedTTL = 60 * time.Second
	clk := newFakeClock()
	p := New(cfg, &fakeLauncher{}, &fakeProfileStore{}, testLogger(), WithClock(clk.now))
	ctx := context.Background()

	s1, _ := p.Acquire(ctx, req("d", "A"), core.TierT2)
	_ = p.Release(ctx, s1) // parked@t0

	clk.advance(30 * time.Second)
	s2, _ := p.Acquire(ctx, req("d", "B"), core.TierT2)
	_ = p.Release(ctx, s2) // parked@t0+30s

	clk.advance(40 * time.Second) // now=t0+70s：s1 龄 70s 过期，s2 龄 40s 未过期
	p.Sweep()

	if _, _, closeN, _ := s1.(*fakeSession).counts(); closeN != 1 {
		t.Fatalf("过期的 s1 应被回收关闭，close 次数=%d", closeN)
	}
	if _, _, closeN, _ := s2.(*fakeSession).counts(); closeN != 0 {
		t.Fatalf("未过期的 s2 不应被回收，close 次数=%d", closeN)
	}
	ids := parkedIDs(p)
	if len(ids) != 1 || ids[0] != s2.ID() {
		t.Fatalf("Parked 池应只剩 s2，实际 %v", ids)
	}
}

// ---- 3.3 按域并发/速率护栏 ----

// TestGuardrailConcurrencyQueue：域并发达上限时 Acquire 阻塞排队，Release 后放行。
func TestGuardrailConcurrencyQueue(t *testing.T) {
	cfg := baseCfg()
	cfg.Pool.WarmReuse = false // 强制每次冷启动，隔离并发行为
	cfg.Guardrail.DefaultConcurrency = 1
	p := New(cfg, &fakeLauncher{}, &fakeProfileStore{}, testLogger())
	ctx := context.Background()

	s1, err := p.Acquire(ctx, req("d", "A"), core.TierT2)
	if err != nil {
		t.Fatalf("首个 Acquire 失败: %v", err)
	}
	if activeCount(p, "d") != 1 {
		t.Fatalf("域 d 活动数应为 1，实际 %d", activeCount(p, "d"))
	}

	result := make(chan core.Session, 1)
	go func() {
		s, err := p.Acquire(ctx, req("d", "A2"), core.TierT2)
		if err != nil {
			result <- nil
			return
		}
		result <- s
	}()

	// 达上限：第二个 Acquire 必须阻塞。正确实现会一直阻塞到 Release，
	// 故此窗口内收到结果即为 bug（该负向断言对正确代码不会 flaky）。
	select {
	case <-result:
		t.Fatal("并发达上限时 Acquire 不应立即返回")
	case <-time.After(100 * time.Millisecond):
	}
	if activeCount(p, "d") != 1 {
		t.Fatalf("阻塞期间域 d 活动数应仍为 1，实际 %d", activeCount(p, "d"))
	}

	if err := p.Release(ctx, s1); err != nil {
		t.Fatalf("Release 失败: %v", err)
	}

	s2 := <-result // Release 释放配额后应放行
	if s2 == nil {
		t.Fatal("Release 后排队的 Acquire 应成功放行")
	}
	if activeCount(p, "d") != 1 {
		t.Fatalf("放行后域 d 活动数应为 1，实际 %d", activeCount(p, "d"))
	}
}

// TestGuardrailRateLimited：超过 RatePerSec 的创建被限流拒绝（ErrRateLimited）。
func TestGuardrailRateLimited(t *testing.T) {
	cfg := baseCfg()
	cfg.Pool.WarmReuse = false
	cfg.Guardrail.DefaultRatePerSec = 5 // 最小间隔 200ms
	clk := newFakeClock()
	launcher := &fakeLauncher{}
	p := New(cfg, launcher, &fakeProfileStore{}, testLogger(), WithClock(clk.now))
	ctx := context.Background()

	if _, err := p.Acquire(ctx, req("d", "A"), core.TierT2); err != nil {
		t.Fatalf("首个请求应放行: %v", err)
	}
	// 同一时刻再来：距上次不足 200ms → 限流。
	_, err := p.Acquire(ctx, req("d", "A"), core.TierT2)
	if !errors.Is(err, ErrRateLimited) {
		t.Fatalf("超速应返回 ErrRateLimited，实际 %v", err)
	}
	if launcher.count() != 1 {
		t.Fatalf("被限流的请求不应进入冷启动，launch 次数=%d", launcher.count())
	}
	if activeCount(p, "d") != 1 {
		t.Fatalf("限流拒绝不应泄漏并发配额，活动数=%d，期望 1", activeCount(p, "d"))
	}

	// 时间推进越过最小间隔后应恢复放行。
	clk.advance(300 * time.Millisecond)
	if _, err := p.Acquire(ctx, req("d", "A"), core.TierT2); err != nil {
		t.Fatalf("间隔已过应放行: %v", err)
	}
	if launcher.count() != 2 {
		t.Fatalf("恢复后应冷启动，launch 次数=%d，期望 2", launcher.count())
	}
}

// TestGuardrailReleaseFreesQuota：回收后并发配额可复用。
func TestGuardrailReleaseFreesQuota(t *testing.T) {
	cfg := baseCfg()
	cfg.Pool.WarmReuse = false
	cfg.Guardrail.DefaultConcurrency = 1
	p := New(cfg, &fakeLauncher{}, &fakeProfileStore{}, testLogger())
	ctx := context.Background()

	s1, err := p.Acquire(ctx, req("d", "A"), core.TierT2)
	if err != nil {
		t.Fatalf("Acquire s1 失败: %v", err)
	}
	if activeCount(p, "d") != 1 {
		t.Fatalf("活动数应为 1，实际 %d", activeCount(p, "d"))
	}

	if err := p.Release(ctx, s1); err != nil {
		t.Fatalf("Release 失败: %v", err)
	}
	if activeCount(p, "d") != 0 {
		t.Fatalf("回收后活动数应为 0，实际 %d", activeCount(p, "d"))
	}

	// 配额已释放：单容量下应能立即再取一个而不阻塞。
	s2, err := p.Acquire(ctx, req("d", "B"), core.TierT2)
	if err != nil {
		t.Fatalf("配额释放后 Acquire s2 应成功: %v", err)
	}
	if s2 == nil || activeCount(p, "d") != 1 {
		t.Fatalf("复用释放的配额失败，活动数=%d", activeCount(p, "d"))
	}
}

// TestRecoveryDoesNotDoubleCount：崩溃恢复是活动态内部事件，不改变域并发计数。
func TestRecoveryDoesNotDoubleCount(t *testing.T) {
	cfg := baseCfg()
	cfg.Pool.WarmReuse = false
	cfg.Guardrail.DefaultConcurrency = 2
	p := New(cfg, &fakeLauncher{}, &fakeProfileStore{}, testLogger())
	ctx := context.Background()

	s1, _ := p.Acquire(ctx, req("d", "A"), core.TierT2)
	if activeCount(p, "d") != 1 {
		t.Fatalf("Acquire 后活动数应为 1，实际 %d", activeCount(p, "d"))
	}

	// 恢复不经 Acquire/Release，直接作用于会话；池计数不得变化。
	if err := s1.Recover(ctx, core.Checkpoint{URL: "https://x", Progress: "p1"}); err != nil {
		t.Fatalf("Recover 失败: %v", err)
	}
	if _, _, _, rec := s1.(*fakeSession).counts(); rec != 1 {
		t.Fatalf("Recover 应被调用 1 次，实际 %d", rec)
	}
	if activeCount(p, "d") != 1 {
		t.Fatalf("恢复后活动数应仍为 1（不重复计数），实际 %d", activeCount(p, "d"))
	}

	// 配额未被恢复偷走：仍可占满剩余 1 个并发位。
	s2, err := p.Acquire(ctx, req("d", "B"), core.TierT2)
	if err != nil {
		t.Fatalf("Acquire s2 失败: %v", err)
	}
	if activeCount(p, "d") != 2 {
		t.Fatalf("活动数应为 2，实际 %d", activeCount(p, "d"))
	}

	if err := p.Release(ctx, s1); err != nil {
		t.Fatalf("Release s1 失败: %v", err)
	}
	if activeCount(p, "d") != 1 {
		t.Fatalf("回收 s1 后活动数应为 1，实际 %d", activeCount(p, "d"))
	}
	_ = s2
}

// ---- 3.4 可选代理出口（本地优先） ----

// TestEgressDefaultDirect：默认（Proxy 关闭/无分配器）冷启动传 nil proxy（本地直连）。
func TestEgressDefaultDirect(t *testing.T) {
	launcher := &fakeLauncher{}
	profiles := &fakeProfileStore{}
	p := New(baseCfg(), launcher, profiles, testLogger()) // Proxy.Enabled=false

	if _, err := p.Acquire(context.Background(), req("d", "A"), core.TierT2); err != nil {
		t.Fatalf("默认直连 Acquire 失败: %v", err)
	}
	if launcher.proxy() != nil {
		t.Fatalf("默认应本地直连，launcher 应收到 nil proxy，实际 %+v", launcher.proxy())
	}
	if r, _ := profiles.lastReq(); r.ProxyGeo != nil {
		t.Fatalf("默认不应设置 ProxyGeo，实际 %+v", r.ProxyGeo)
	}
}

// TestEgressPolicyAllocates：策略启用且分配器给出出口时，proxy 传入 Launch，
// 且 Select 收到的 req.ProxyGeo 已被设为出口地理（保证选地理一致身份）。
func TestEgressPolicyAllocates(t *testing.T) {
	cfg := baseCfg()
	cfg.Proxy.Enabled = true
	launcher := &fakeLauncher{}
	profiles := &fakeProfileStore{}
	egressGeo := core.Geo{Timezone: "America/Los_Angeles", Language: "en-US", Country: "US"}
	egress := fakeEgress{spec: &core.ProxySpec{URL: "socks5://exit", Geo: egressGeo}, ok: true}
	p := New(cfg, launcher, profiles, testLogger(), WithEgressAllocator(egress))

	if _, err := p.Acquire(context.Background(), req("d", "A"), core.TierT3); err != nil {
		t.Fatalf("策略分配出口 Acquire 失败: %v", err)
	}

	gotProxy := launcher.proxy()
	if gotProxy == nil {
		t.Fatal("策略要求时 launcher 应收到非 nil proxy")
	}
	if gotProxy.Geo != egressGeo {
		t.Fatalf("launcher 收到的出口地理不符，实际 %+v，期望 %+v", gotProxy.Geo, egressGeo)
	}
	r, ok := profiles.lastReq()
	if !ok || r.ProxyGeo == nil {
		t.Fatal("Select 收到的 req.ProxyGeo 应已设置")
	}
	if *r.ProxyGeo != egressGeo {
		t.Fatalf("Select 收到的 ProxyGeo 不符，实际 %+v，期望 %+v", *r.ProxyGeo, egressGeo)
	}
}

// TestEgressDeclinedDirect：即便策略启用，分配器返回 ok=false 时仍本地直连。
func TestEgressDeclinedDirect(t *testing.T) {
	cfg := baseCfg()
	cfg.Proxy.Enabled = true
	launcher := &fakeLauncher{}
	p := New(cfg, launcher, &fakeProfileStore{}, testLogger(), WithEgressAllocator(fakeEgress{ok: false}))

	if _, err := p.Acquire(context.Background(), req("d", "A"), core.TierT2); err != nil {
		t.Fatalf("分配器拒绝时 Acquire 失败: %v", err)
	}
	if launcher.proxy() != nil {
		t.Fatalf("分配器拒绝应回退直连，launcher 应收到 nil proxy，实际 %+v", launcher.proxy())
	}
}

// ---- 空池形态（I-6）与 API 契约 ----

// TestEmptyPoolAcquireErrors：nil profiles/launcher 时冷启动返回明确错误、Drain 返回 0。
func TestEmptyPoolAcquireErrors(t *testing.T) {
	ctx := context.Background()

	// 无 profile 库：无法选身份。
	empty := New(baseCfg(), nil, nil, testLogger())
	if _, err := empty.Acquire(ctx, req("d", "A"), core.TierT2); !errors.Is(err, ErrNoProfiles) {
		t.Fatalf("空池应返回 ErrNoProfiles，实际 %v", err)
	}
	if n := empty.Drain(ctx); n != 0 {
		t.Fatalf("空池 Drain 应返回 0，实际 %d", n)
	}

	// 有 profile 库但无 launcher：无法冷启动。
	noLauncher := New(baseCfg(), nil, &fakeProfileStore{}, testLogger())
	if _, err := noLauncher.Acquire(ctx, req("d", "A"), core.TierT2); !errors.Is(err, ErrNoLauncher) {
		t.Fatalf("无 launcher 应返回 ErrNoLauncher，实际 %v", err)
	}
}

// TestDrainClosesAll：Drain 关闭 Parked 与活动会话，返回关闭数。
func TestDrainClosesAll(t *testing.T) {
	cfg := baseCfg()
	cfg.Pool.WarmReuse = false
	p := New(cfg, &fakeLauncher{}, &fakeProfileStore{}, testLogger())
	ctx := context.Background()

	s1, _ := p.Acquire(ctx, req("d", "A"), core.TierT2) // 活动
	s2, _ := p.Acquire(ctx, req("d", "B"), core.TierT2) // 活动
	_ = p.Release(ctx, s2)                              // Parked

	n := p.Drain(ctx)
	if n != 2 {
		t.Fatalf("Drain 应关闭 2 个会话，实际 %d", n)
	}
	if _, _, c1, _ := s1.(*fakeSession).counts(); c1 != 1 {
		t.Fatalf("活动会话 s1 应被关闭，实际 %d", c1)
	}
	if len(parkedIDs(p)) != 0 || activeCount(p, "d") != 0 {
		t.Fatalf("Drain 后池应为空")
	}
}
