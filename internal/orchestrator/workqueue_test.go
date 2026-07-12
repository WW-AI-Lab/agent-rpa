// workqueue_test.go 覆盖 spec orchestrator「Work Queue 批量基础设施」四个
// scenario（tasks 2.4）：业务键幂等去重、指数退避重入队、身份分片并行消费
// （每身份内串行）、连续失败健康信号。
package orchestrator

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/WW-AI-Lab/Agent-RPA/internal/runmodel"
)

// Scenario《业务键幂等去重》：同业务键只执行一次，第二项入队即被去重。
func TestBusinessKeyDedup(t *testing.T) {
	runner := &fakeRunner{}
	mgr, store := newTestRunManager(t, &fakeGate{}, newFakeBroker(), runner)
	q := NewWorkQueue(mgr, QueueConfig{})

	item := WorkItem{
		SkillRef:    "skill://order/place",
		Inputs:      map[string]any{"sku": "A-1"},
		BusinessKey: "order-2026-0001",
		Identity:    runmodel.Identity{Profile: "p1", Seed: "s1"},
	}
	if !q.Enqueue(item) {
		t.Fatal("首个业务键入队被拒")
	}
	if q.Enqueue(item) {
		t.Fatal("重复业务键未被去重")
	}
	if err := q.Drain(context.Background()); err != nil {
		t.Fatalf("Drain: %v", err)
	}
	if runner.callCount() != 1 {
		t.Errorf("同业务键执行次数 = %d, want 1（防重复副作用）", runner.callCount())
	}
	runs, err := store.ListRuns(context.Background(), runmodel.RunFilter{SkillRef: "skill://order/place"})
	if err != nil {
		t.Fatal(err)
	}
	if len(runs) != 1 {
		t.Errorf("产生 Run 数 = %d, want 1", len(runs))
	}
}

// Scenario《失败项指数退避重入队》：失败后按 base*2^n 延迟重试，未超上限
// 最终成功。
func TestExponentialBackoffRequeue(t *testing.T) {
	runner := &fakeRunner{
		script: func(call int, _ ReplayRequest) (*ReplayResult, error) {
			if call <= 2 {
				return &ReplayResult{Succeeded: false, FailReason: "站点抖动"}, nil
			}
			return &ReplayResult{Succeeded: true}, nil
		},
	}
	mgr, _ := newTestRunManager(t, &fakeGate{}, newFakeBroker(), runner)

	clock := newFakeClock()
	var mu sync.Mutex
	var sleeps []time.Duration
	q := NewWorkQueue(mgr, QueueConfig{BaseBackoff: 100 * time.Millisecond, MaxRetries: 3},
		WithQueueClock(clock.Now, func(_ context.Context, d time.Duration) error {
			mu.Lock()
			sleeps = append(sleeps, d)
			mu.Unlock()
			clock.Advance(d)
			return nil
		}))

	q.Enqueue(WorkItem{SkillRef: "skill://x", Identity: runmodel.Identity{Profile: "p1"}})
	if err := q.Drain(context.Background()); err != nil {
		t.Fatalf("Drain: %v", err)
	}

	if runner.callCount() != 3 {
		t.Fatalf("执行次数 = %d, want 3（2 次失败 + 1 次成功）", runner.callCount())
	}
	want := []time.Duration{100 * time.Millisecond, 200 * time.Millisecond}
	if len(sleeps) != len(want) {
		t.Fatalf("退避等待序列 = %v, want %v", sleeps, want)
	}
	for i := range want {
		if sleeps[i] != want[i] {
			t.Errorf("第 %d 次退避 = %v, want %v（指数增长）", i+1, sleeps[i], want[i])
		}
	}
	if q.Len() != 0 {
		t.Errorf("Drain 后仍残留 %d 项", q.Len())
	}
}

// 超过重试上限的失败项不再重入队。
func TestRetryLimitDropsItem(t *testing.T) {
	runner := &fakeRunner{
		script: func(int, ReplayRequest) (*ReplayResult, error) {
			return &ReplayResult{Succeeded: false, FailReason: "持续失败"}, nil
		},
	}
	mgr, _ := newTestRunManager(t, &fakeGate{}, newFakeBroker(), runner)
	clock := newFakeClock()
	q := NewWorkQueue(mgr, QueueConfig{BaseBackoff: time.Millisecond, MaxRetries: 2},
		WithQueueClock(clock.Now, func(_ context.Context, d time.Duration) error {
			clock.Advance(d)
			return nil
		}))

	q.Enqueue(WorkItem{SkillRef: "skill://x", Identity: runmodel.Identity{Profile: "p1"}})
	if err := q.Drain(context.Background()); err != nil {
		t.Fatalf("Drain: %v", err)
	}
	// 首次 + 2 次重试 = 3 次执行后终止。
	if runner.callCount() != 3 {
		t.Errorf("执行次数 = %d, want 3", runner.callCount())
	}
	if q.Len() != 0 {
		t.Errorf("超限项仍在队列中")
	}
}

// Scenario《身份分片并行消费》：多身份并行、每身份内部串行其分到的项。
func TestIdentityShardingParallelAcrossSerialWithin(t *testing.T) {
	idA := runmodel.Identity{Profile: "pa", Seed: "sa"}
	idB := runmodel.Identity{Profile: "pb", Seed: "sb"}

	var mu sync.Mutex
	active := map[string]int{}     // profile → 并发中的调用数
	serialViolation := false       // 同身份并发 >1 即违规
	arrived := map[string]bool{}   // 已到达首个调用的身份
	barrier := make(chan struct{}) // 两个身份的首个调用同时在场后放行
	parallelProven := false
	var once sync.Once

	runner := &fakeRunner{
		script: func(_ int, req ReplayRequest) (*ReplayResult, error) {
			// Inputs 携带 profile 供并发观测（fake 专用通道）。
			profile, _ := req.Inputs["profile"].(string)
			mu.Lock()
			active[profile]++
			if active[profile] > 1 {
				serialViolation = true
			}
			if !arrived[profile] {
				arrived[profile] = true
				if len(arrived) == 2 {
					parallelProven = true
					once.Do(func() { close(barrier) })
				}
			}
			mu.Unlock()

			select {
			case <-barrier:
			case <-time.After(2 * time.Second):
				// 兜底防死锁：若消费是全局串行，两个身份不会同时在场。
			}

			mu.Lock()
			active[profile]--
			mu.Unlock()
			return &ReplayResult{Succeeded: true}, nil
		},
	}
	mgr, _ := newTestRunManager(t, &fakeGate{}, newFakeBroker(), runner)
	q := NewWorkQueue(mgr, QueueConfig{})

	for i := 0; i < 2; i++ {
		q.Enqueue(WorkItem{SkillRef: "skill://x", Identity: idA, Inputs: map[string]any{"profile": "pa"}})
		q.Enqueue(WorkItem{SkillRef: "skill://x", Identity: idB, Inputs: map[string]any{"profile": "pb"}})
	}
	if err := q.Drain(context.Background()); err != nil {
		t.Fatalf("Drain: %v", err)
	}

	if !parallelProven {
		t.Error("两个身份未曾并行消费（分片并行未生效）")
	}
	if serialViolation {
		t.Error("同一身份出现并发执行（身份内串行被破坏）")
	}
	if runner.callCount() != 4 {
		t.Errorf("执行次数 = %d, want 4", runner.callCount())
	}
}

// Scenario《连续失败产生健康信号》：同技能连续失败超阈值时产生技能健康
// 下降信号，MUST NOT 静默丢弃。
func TestConsecutiveFailuresEmitHealthSignal(t *testing.T) {
	runner := &fakeRunner{
		script: func(int, ReplayRequest) (*ReplayResult, error) {
			return &ReplayResult{Succeeded: false, FailReason: "选择器全 miss"}, nil
		},
	}
	mgr, _ := newTestRunManager(t, &fakeGate{}, newFakeBroker(), runner)

	clock := newFakeClock()
	var mu sync.Mutex
	var signals []SkillHealthSignal
	q := NewWorkQueue(mgr,
		QueueConfig{BaseBackoff: time.Millisecond, MaxRetries: 3, FailureThreshold: 3},
		WithQueueClock(clock.Now, func(_ context.Context, d time.Duration) error {
			clock.Advance(d)
			return nil
		}),
		WithSkillHealth(func(sig SkillHealthSignal) {
			mu.Lock()
			signals = append(signals, sig)
			mu.Unlock()
		}))

	q.Enqueue(WorkItem{SkillRef: "skill://fragile", Identity: runmodel.Identity{Profile: "p1"}})
	if err := q.Drain(context.Background()); err != nil {
		t.Fatalf("Drain: %v", err)
	}

	mu.Lock()
	defer mu.Unlock()
	if len(signals) == 0 {
		t.Fatal("连续失败超阈值未产生健康信号")
	}
	first := signals[0]
	if first.SkillRef != "skill://fragile" || first.ConsecutiveFailures < 3 {
		t.Errorf("健康信号内容不符: %+v", first)
	}
	if first.LastReason == "" {
		t.Error("健康信号缺少失败原因")
	}
}

// 未注册回调时信号兜底积累可查询取走，仍不静默丢弃。
func TestHealthSignalNotDroppedWithoutCallback(t *testing.T) {
	runner := &fakeRunner{
		script: func(int, ReplayRequest) (*ReplayResult, error) {
			return &ReplayResult{Succeeded: false, FailReason: "持续失败"}, nil
		},
	}
	mgr, _ := newTestRunManager(t, &fakeGate{}, newFakeBroker(), runner)
	clock := newFakeClock()
	q := NewWorkQueue(mgr,
		QueueConfig{BaseBackoff: time.Millisecond, MaxRetries: 3, FailureThreshold: 2},
		WithQueueClock(clock.Now, func(_ context.Context, d time.Duration) error {
			clock.Advance(d)
			return nil
		}))

	q.Enqueue(WorkItem{SkillRef: "skill://fragile", Identity: runmodel.Identity{Profile: "p1"}})
	if err := q.Drain(context.Background()); err != nil {
		t.Fatalf("Drain: %v", err)
	}
	if got := q.HealthSignals(); len(got) == 0 {
		t.Error("无回调时健康信号被静默丢弃")
	}
}

// 消费经 Run Manager 过准入门：被拒项计为失败并重试，不绕过准入。
func TestQueueConsumptionPassesAdmission(t *testing.T) {
	gate := &fakeGate{}
	broker := newFakeBroker()
	mgr, _ := newTestRunManager(t, gate, broker, &fakeRunner{})
	q := NewWorkQueue(mgr, QueueConfig{})

	q.Enqueue(WorkItem{
		SkillRef: "skill://x",
		Identity: runmodel.Identity{Profile: "p1"},
		Tier:     "T1",
		Domain:   "shop.example",
	})
	if err := q.Drain(context.Background()); err != nil {
		t.Fatalf("Drain: %v", err)
	}
	if gate.callCount() != 1 {
		t.Fatalf("队列消费未经准入门")
	}
	if gate.calls[0].Origin != OriginQueue || gate.calls[0].Domain != "shop.example" {
		t.Errorf("准入请求内容不符: %+v", gate.calls[0])
	}
}
