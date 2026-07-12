//go:build integration

// Package integration 存放需要"真实进程行为"的运行时集成测试
// （browser-runtime-lifecycle 任务 6.3/6.6）。
//
// 本 change 不含任何真实传输驱动（T0–T3 属 transport-driver-cdp-t2 等），因此这里
// 用 core.FakeNode 作为 BrowserNode 契约边界隔离被测的运行时治理逻辑（design.md：
// integration 测试 + in-memory fake BrowserNode）。当真实 CDP 驱动就绪后，只需把
// 装配处的 node 换成真实驱动客户端（守 I-1），同一批场景即可跑在真实 Chrome 上。
//
// 运行：go test -tags=integration ./test/...
package integration

import (
	"context"
	"testing"
	"time"

	"github.com/WW-AI-Lab/Agent-RPA/internal/transport/core"
	"github.com/WW-AI-Lab/Agent-RPA/internal/transport/lifecycle"
	"github.com/WW-AI-Lab/Agent-RPA/internal/transport/pool"
	"github.com/WW-AI-Lab/Agent-RPA/internal/transport/profile"
)

// resumable 是"从检查点续跑"的观察点：lifecycle 的具体会话类型导出 ResumedURL，
// 集成测试经结构接口断言续跑落点，而不依赖 lifecycle 的非导出类型。
type resumable interface {
	ResumedURL() string
}

func newStack(t *testing.T, node core.BrowserNode, cfg core.RuntimeConfig, opts ...pool.Option) *pool.Pool {
	t.Helper()
	logger := discardLogger()
	profiles := profile.New(cfg, logger)
	mgr := lifecycle.New(node, cfg, logger)
	return pool.New(cfg, mgr, profiles, logger, opts...)
}

// TestIntegrationCrashRecoveryResumesFromCheckpoint 覆盖 6.3(a)：Busy 会话崩溃后
// 从检查点续跑（非从头），且恢复重建后再次经 Warming 自检门（I-3）。
func TestIntegrationCrashRecoveryResumesFromCheckpoint(t *testing.T) {
	node := core.NewFakeNode()
	p := newStack(t, node, core.DefaultRuntimeConfig())
	ctx := context.Background()

	sess, err := p.Acquire(ctx, core.IdentityRequest{Domain: "example.com", Identity: "identity-A"}, core.TierT2)
	if err != nil {
		t.Fatalf("Acquire: %v", err)
	}
	if err := sess.MarkBusy(ctx); err != nil {
		t.Fatalf("MarkBusy: %v", err)
	}

	before := node.SelfCheckCount
	cp := core.Checkpoint{URL: "https://example.com/step/3", Progress: "step-3"}
	if err := sess.Recover(ctx, cp); err != nil {
		t.Fatalf("Recover: %v", err)
	}
	if sess.State() != core.StateReady {
		t.Fatalf("恢复后状态 = %s, want Ready", sess.State())
	}
	if node.SelfCheckCount <= before {
		t.Errorf("恢复路径必须再次经过自检门（I-3）：SelfCheckCount 未增加")
	}
	r, ok := sess.(resumable)
	if !ok {
		t.Fatalf("会话未暴露 ResumedURL 观察点")
	}
	if r.ResumedURL() != cp.URL {
		t.Errorf("续跑落点 = %q, want %q（应从检查点续跑而非从头）", r.ResumedURL(), cp.URL)
	}
}

// TestIntegrationRecoveryRetryExhaustionFails 覆盖 6.3(a) 反面：重建持续失败达上限
// 后判 Failed，且不残留存活进程。
func TestIntegrationRecoveryRetryExhaustionFails(t *testing.T) {
	node := core.NewFakeNode()
	cfg := core.DefaultRuntimeConfig()
	cfg.Recovery.MaxRetries = 2
	p := newStack(t, node, cfg)
	ctx := context.Background()

	sess, err := p.Acquire(ctx, core.IdentityRequest{Domain: "d", Identity: "A"}, core.TierT2)
	if err != nil {
		t.Fatalf("Acquire: %v", err)
	}
	_ = sess.MarkBusy(ctx)

	// 恢复期自检始终不自洽 → 每次重试作废 → 超限判 Failed。
	node.SelfCheckFunc = func(core.SessionHandle) (core.CoherenceReport, error) {
		return core.CoherenceFailReport(), nil
	}
	if err := sess.Recover(ctx, core.Checkpoint{URL: "https://d/x"}); err == nil {
		t.Fatal("恢复重试超限应返回错误")
	}
	if sess.State() != core.StateFailed {
		t.Errorf("状态 = %s, want Failed", sess.State())
	}
	if node.LiveCount() != 0 {
		t.Errorf("恢复失败后不得残留存活会话，LiveCount = %d", node.LiveCount())
	}
}

// TestIntegrationWarmingGateRejectsIncoherent 覆盖 6.3(b)：Warming 自检拒启，
// 分别构造 CoherenceFail 与 GeoMismatch，断言拒启原因可区分且无泄漏。
func TestIntegrationWarmingGateRejectsIncoherent(t *testing.T) {
	cases := []struct {
		name   string
		report core.CoherenceReport
		want   core.RejectReason
	}{
		{"指纹不自洽", core.CoherenceFailReport(), core.RejectCoherenceFail},
		{"地理矛盾", core.GeoMismatchReport(), core.RejectGeoMismatch},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			node := core.NewFakeNode()
			node.SelfCheckFunc = func(core.SessionHandle) (core.CoherenceReport, error) { return tc.report, nil }
			p := newStack(t, node, core.DefaultRuntimeConfig())

			_, err := p.Acquire(context.Background(), core.IdentityRequest{Domain: "d", Identity: "A"}, core.TierT2)
			if err == nil {
				t.Fatal("自检不过应拒启")
			}
			reason, ok := core.RejectReasonOf(err)
			if !ok || reason != tc.want {
				t.Fatalf("拒启原因 = (%v,%v), want %s", reason, ok, tc.want)
			}
			if node.LiveCount() != 0 {
				t.Errorf("拒启后不得残留存活会话，LiveCount = %d", node.LiveCount())
			}
		})
	}
}

// TestIntegrationIdleRecycleNoLeak 覆盖 6.3(c) + 6.6：一轮"启动→空闲→回收→关闭"
// 周期后，底层进程/句柄计数归零（无泄漏）。
func TestIntegrationIdleRecycleNoLeak(t *testing.T) {
	node := core.NewFakeNode()
	cfg := core.DefaultRuntimeConfig()
	// 本用例并发持有多个同域会话验证无泄漏，放开并发护栏（0=不限）以免被排队阻塞；
	// 护栏本身的四路径计数在 pool 切片单测中覆盖。
	cfg.Guardrail.DefaultConcurrency = 0
	p := newStack(t, node, cfg)
	ctx := context.Background()

	// 启动多个会话（冷启动）。
	const n = 5
	var sessions []core.Session
	for i := 0; i < n; i++ {
		s, err := p.Acquire(ctx, core.IdentityRequest{Domain: "shop.example", Identity: seedName(i)}, core.TierT2)
		if err != nil {
			t.Fatalf("Acquire[%d]: %v", i, err)
		}
		sessions = append(sessions, s)
	}
	if node.LiveCount() != n {
		t.Fatalf("启动后存活会话 = %d, want %d", node.LiveCount(), n)
	}

	// 空闲：全部归还进 Parked（仍存活，等待复用或回收）。
	for _, s := range sessions {
		if err := p.Release(ctx, s); err != nil {
			t.Fatalf("Release: %v", err)
		}
	}

	// 回收/关闭：Drain 关闭全部 Parked，进程计数归零。
	closed := p.Drain(ctx)
	if closed != n {
		t.Errorf("Drain 关闭数 = %d, want %d", closed, n)
	}
	if node.LiveCount() != 0 {
		t.Errorf("回收周期结束后不得残留进程/句柄，LiveCount = %d", node.LiveCount())
	}
}

// TestIntegrationParkedTTLReclaim 覆盖 6.3(c)：Parked 会话达 TTL 被回收关闭，
// 用注入时钟制造过期，避免依赖真实时间。
func TestIntegrationParkedTTLReclaim(t *testing.T) {
	node := core.NewFakeNode()
	cfg := core.DefaultRuntimeConfig()
	cfg.Pool.ParkedTTL = time.Minute
	now := time.Now()
	clock := &fakeClock{t: now}
	p := newStack(t, node, cfg, pool.WithClock(clock.now))
	ctx := context.Background()

	s, err := p.Acquire(ctx, core.IdentityRequest{Domain: "d", Identity: "A"}, core.TierT2)
	if err != nil {
		t.Fatalf("Acquire: %v", err)
	}
	if err := p.Release(ctx, s); err != nil {
		t.Fatalf("Release: %v", err)
	}
	if node.LiveCount() != 1 {
		t.Fatalf("Parked 会话应仍存活，LiveCount = %d", node.LiveCount())
	}

	// 时钟推进越过 TTL，Sweep 回收。
	clock.advance(2 * time.Minute)
	p.Sweep()
	if node.LiveCount() != 0 {
		t.Errorf("TTL 回收后不得残留进程，LiveCount = %d", node.LiveCount())
	}
}

func seedName(i int) string {
	return "identity-" + string(rune('A'+i))
}

type fakeClock struct {
	t time.Time
}

func (c *fakeClock) now() time.Time { return c.t }
func (c *fakeClock) advance(d time.Duration) {
	c.t = c.t.Add(d)
}
