package sensing

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"

	browsernode "github.com/WW-AI-Lab/Agent-RPA/api/proto"
)

func testKey() CacheKey {
	return CacheKey{
		URLPattern:      "https://example.com/orders/*",
		ContainerAXHash: "hash-v1",
		SessionID:       "session-1",
	}
}

// ---------------------------------------------------------------------------
// 缓存命中 / 失效（spec「快照缓存与失效」）
// ---------------------------------------------------------------------------

func TestSenseSecondCallWithSameKeyHitsCache(t *testing.T) {
	stub := &stubNode{caps: allCaps(), snapshots: []*browsernode.MultimodalSnapshot{alignedSnapshot()}}
	orch := newTestOrchestrator(stub)

	first, err := orch.Sense(context.Background(), &Request{CacheKey: testKey()})
	if err != nil {
		t.Fatalf("first Sense: %v", err)
	}
	if first.FromCache {
		t.Fatal("first Sense must not come from cache")
	}

	second, err := orch.Sense(context.Background(), &Request{CacheKey: testKey()})
	if err != nil {
		t.Fatalf("second Sense: %v", err)
	}
	if !second.FromCache {
		t.Fatal("second Sense with same key must hit cache")
	}
	if got := stub.snapshotCallCount(); got != 1 {
		t.Fatalf("Snapshot called %d times, want 1 (cache hit must not re-collect)", got)
	}
	if second.Snapshot != first.Snapshot {
		t.Fatal("cache hit must return the cached snapshot")
	}
}

func TestSenseContainerHashChangeMissesCacheAndRecollects(t *testing.T) {
	stub := &stubNode{caps: allCaps(), snapshots: []*browsernode.MultimodalSnapshot{alignedSnapshot()}}
	orch := newTestOrchestrator(stub)

	if _, err := orch.Sense(context.Background(), &Request{CacheKey: testKey()}); err != nil {
		t.Fatalf("first Sense: %v", err)
	}

	// 容器内变化 = 调用方传入新的 ContainerAXHash = 新键 = 必然 miss。
	changed := testKey()
	changed.ContainerAXHash = "hash-v2"
	res, err := orch.Sense(context.Background(), &Request{CacheKey: changed})
	if err != nil {
		t.Fatalf("Sense with changed hash: %v", err)
	}
	if res.FromCache {
		t.Fatal("changed container hash must invalidate cache")
	}
	if got := stub.snapshotCallCount(); got != 2 {
		t.Fatalf("Snapshot called %d times, want 2 (re-collect on new key)", got)
	}
}

func TestSenseSessionIsolationKeepsCacheEntriesApart(t *testing.T) {
	stub := &stubNode{caps: allCaps(), snapshots: []*browsernode.MultimodalSnapshot{alignedSnapshot()}}
	orch := newTestOrchestrator(stub)

	if _, err := orch.Sense(context.Background(), &Request{CacheKey: testKey()}); err != nil {
		t.Fatalf("first Sense: %v", err)
	}

	other := testKey()
	other.SessionID = "session-2"
	res, err := orch.Sense(context.Background(), &Request{CacheKey: other})
	if err != nil {
		t.Fatalf("Sense in other session: %v", err)
	}
	if res.FromCache {
		t.Fatal("different session must not share cache entries")
	}
}

func TestSenseTTLExpiryTriggersRecollection(t *testing.T) {
	clock := newFakeClock()
	stub := &stubNode{caps: allCaps(), snapshots: []*browsernode.MultimodalSnapshot{alignedSnapshot()}}
	orch := newTestOrchestrator(stub, WithCacheTTL(30*time.Second), WithNowFunc(clock.Now))

	if _, err := orch.Sense(context.Background(), &Request{CacheKey: testKey()}); err != nil {
		t.Fatalf("first Sense: %v", err)
	}

	clock.advance(29 * time.Second)
	res, err := orch.Sense(context.Background(), &Request{CacheKey: testKey()})
	if err != nil {
		t.Fatalf("Sense before expiry: %v", err)
	}
	if !res.FromCache {
		t.Fatal("entry within TTL must hit cache")
	}

	clock.advance(2 * time.Second) // 累计 31s > 30s TTL
	res, err = orch.Sense(context.Background(), &Request{CacheKey: testKey()})
	if err != nil {
		t.Fatalf("Sense after expiry: %v", err)
	}
	if res.FromCache {
		t.Fatal("expired entry must not hit cache")
	}
	if got := stub.snapshotCallCount(); got != 2 {
		t.Fatalf("Snapshot called %d times, want 2 (expiry triggers re-collection)", got)
	}
}

func TestSenseZeroCacheKeyBypassesCache(t *testing.T) {
	stub := &stubNode{caps: allCaps(), snapshots: []*browsernode.MultimodalSnapshot{alignedSnapshot()}}
	orch := newTestOrchestrator(stub)

	for i := range 2 {
		res, err := orch.Sense(context.Background(), &Request{})
		if err != nil {
			t.Fatalf("Sense #%d: %v", i+1, err)
		}
		if res.FromCache {
			t.Fatal("zero cache key must bypass cache")
		}
	}
	if got := stub.snapshotCallCount(); got != 2 {
		t.Fatalf("Snapshot called %d times, want 2 (no caching without key)", got)
	}
}

// ---------------------------------------------------------------------------
// 通道超集命中条件
// ---------------------------------------------------------------------------

func TestSenseLightChannelCacheDoesNotServeScreenshotRequest(t *testing.T) {
	stub := &stubNode{caps: allCaps(), snapshots: []*browsernode.MultimodalSnapshot{alignedSnapshot()}}
	orch := newTestOrchestrator(stub)

	// 先以轻通道填充缓存，再发截图重通道请求：若命中会拿到一份采集时
	// 未请求截图的快照，掩盖重通道需求——必须 miss 并重新采集。
	if _, err := orch.Sense(context.Background(), &Request{CacheKey: testKey()}); err != nil {
		t.Fatalf("light-channel Sense: %v", err)
	}
	res, err := orch.Sense(context.Background(), &Request{CacheKey: testKey(), WantScreenshot: true})
	if err != nil {
		t.Fatalf("screenshot Sense: %v", err)
	}
	if res.FromCache {
		t.Fatal("light-channel cache entry must not serve a screenshot request")
	}
	if got := stub.snapshotCallCount(); got != 2 {
		t.Fatalf("Snapshot called %d times, want 2", got)
	}
}

func TestSenseSupersetCacheEntryServesLighterRequest(t *testing.T) {
	stub := &stubNode{caps: allCaps(), snapshots: []*browsernode.MultimodalSnapshot{alignedSnapshot()}}
	orch := newTestOrchestrator(stub)

	// 先以重通道填充：后续轻通道请求的所需集合是其子集，命中安全
	// （多出的截图只是附加信息）。
	if _, err := orch.Sense(context.Background(), &Request{CacheKey: testKey(), WantScreenshot: true}); err != nil {
		t.Fatalf("screenshot Sense: %v", err)
	}
	res, err := orch.Sense(context.Background(), &Request{CacheKey: testKey()})
	if err != nil {
		t.Fatalf("light-channel Sense: %v", err)
	}
	if !res.FromCache {
		t.Fatal("superset cache entry must serve a lighter request")
	}
	if got := stub.snapshotCallCount(); got != 1 {
		t.Fatalf("Snapshot called %d times, want 1", got)
	}
}

func TestSenseDifferentOCRRegionsMissCache(t *testing.T) {
	stub := &stubNode{caps: allCaps(), snapshots: []*browsernode.MultimodalSnapshot{alignedSnapshot()}}
	orch := newTestOrchestrator(stub)

	regionA := []*browsernode.BoundingBox{mkBox(0, 0, 100, 100)}
	regionB := []*browsernode.BoundingBox{mkBox(200, 200, 50, 50)}

	if _, err := orch.Sense(context.Background(), &Request{CacheKey: testKey(), OCRRegions: regionA}); err != nil {
		t.Fatalf("Sense region A: %v", err)
	}
	res, err := orch.Sense(context.Background(), &Request{CacheKey: testKey(), OCRRegions: regionB})
	if err != nil {
		t.Fatalf("Sense region B: %v", err)
	}
	if res.FromCache {
		t.Fatal("different OCR regions must miss cache (cached OCR text covers the old region)")
	}
}

func TestSenseMisalignedSnapshotNeverEntersCache(t *testing.T) {
	misaligned := &browsernode.MultimodalSnapshot{
		AxTree:     []*browsernode.AxNode{axNode(1, "提交", nil)},
		Screenshot: alignedSnapshot().GetScreenshot(),
	}
	stub := &stubNode{caps: allCaps(), snapshots: []*browsernode.MultimodalSnapshot{misaligned}}
	orch := newTestOrchestrator(stub)

	_, err := orch.Sense(context.Background(), &Request{CacheKey: testKey(), WantScreenshot: true})
	var alignErr *AlignmentError
	if !errors.As(err, &alignErr) {
		t.Fatalf("err = %v, want *AlignmentError", err)
	}

	// 换一个能通过校验的快照序列再 Sense 同键：若未对齐快照进了缓存，
	// 这里会 FromCache=true 拿到脏快照。
	stub.mu.Lock()
	stub.snapshots = []*browsernode.MultimodalSnapshot{alignedSnapshot()}
	stub.snapshotCalls = 0
	stub.mu.Unlock()

	res, err := orch.Sense(context.Background(), &Request{CacheKey: testKey(), WantScreenshot: true})
	if err != nil {
		t.Fatalf("Sense after recovery: %v", err)
	}
	if res.FromCache {
		t.Fatal("misaligned snapshot must never be cached")
	}
}

// ---------------------------------------------------------------------------
// 并发安全（design：缓存需并发安全，多 Run 共享进程；go test -race 守护）
// ---------------------------------------------------------------------------

func TestSenseConcurrentSameAndDifferentKeys(t *testing.T) {
	stub := &stubNode{caps: allCaps(), snapshots: []*browsernode.MultimodalSnapshot{alignedSnapshot()}}
	orch := newTestOrchestrator(stub)

	const goroutines = 32
	var wg sync.WaitGroup
	errs := make(chan error, goroutines)
	for i := range goroutines {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			key := testKey()
			// 一半 goroutine 同键（读写竞争同一条目），一半各自异键
			// （map 并发写入竞争）。
			if i%2 == 1 {
				key.ContainerAXHash = fmt.Sprintf("hash-%d", i)
			}
			res, err := orch.Sense(context.Background(), &Request{CacheKey: key, WantScreenshot: i%3 == 0})
			if err != nil {
				errs <- err
				return
			}
			if res.Snapshot == nil {
				errs <- errors.New("nil snapshot under concurrency")
			}
		}(i)
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Fatalf("concurrent Sense: %v", err)
	}
}
