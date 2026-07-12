package sensing

import (
	"bytes"
	"context"
	"errors"
	"image"
	"image/png"
	"sync"
	"testing"
	"time"

	browsernode "github.com/WW-AI-Lab/Agent-RPA/api/proto"
	"google.golang.org/grpc"
)

// ---------------------------------------------------------------------------
// 测试基座：in-memory BrowserNode stub（I-1：不走 gRPC、不 import 驱动库/
// drivers/；grpc 包仅为满足 client 接口的 CallOption 形参，非驱动依赖）。
// ---------------------------------------------------------------------------

// stubNode 直接实现 browsernode.BrowserNodeClient：记录收到的
// SnapshotRequest 供断言，可编程返回快照序列（第 i 次调用返回 snapshots[i]，
// 越界后重复最后一个）。嵌入接口零值兜底其余 12 个契约方法——编排器只应
// 调用 Capabilities 与 Snapshot，误调其他方法会 panic 暴露问题。
type stubNode struct {
	browsernode.BrowserNodeClient

	mu                sync.Mutex
	caps              *browsernode.Caps
	capabilitiesCalls int
	snapshots         []*browsernode.MultimodalSnapshot
	snapshotCalls     int
	requests          []*browsernode.SnapshotRequest
}

func (s *stubNode) Capabilities(ctx context.Context, in *browsernode.CapabilitiesRequest, opts ...grpc.CallOption) (*browsernode.CapabilitiesResponse, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.capabilitiesCalls++
	return &browsernode.CapabilitiesResponse{Caps: s.caps}, nil
}

func (s *stubNode) Snapshot(ctx context.Context, in *browsernode.SnapshotRequest, opts ...grpc.CallOption) (*browsernode.SnapshotResponse, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.requests = append(s.requests, in)
	idx := s.snapshotCalls
	s.snapshotCalls++
	if idx >= len(s.snapshots) {
		idx = len(s.snapshots) - 1
	}
	if idx < 0 {
		return nil, errors.New("stub: no snapshot programmed")
	}
	return &browsernode.SnapshotResponse{Snapshot: s.snapshots[idx]}, nil
}

func (s *stubNode) snapshotCallCount() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.snapshotCalls
}

func (s *stubNode) lastRequest() *browsernode.SnapshotRequest {
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.requests) == 0 {
		return nil
	}
	return s.requests[len(s.requests)-1]
}

func allCaps() *browsernode.Caps {
	return &browsernode.Caps{
		MultimodalScreenshot:  true,
		MultimodalAxTree:      true,
		MultimodalDom:         true,
		MultimodalOcr:         true,
		MultimodalCoordinates: true,
		MultimodalNetwork:     true,
	}
}

// fakeClock 是可注入时钟：TTL 测试用确定性推进代替 sleep。
type fakeClock struct {
	mu sync.Mutex
	t  time.Time
}

func newFakeClock() *fakeClock { return &fakeClock{t: time.Unix(1_000_000, 0)} }

func (c *fakeClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.t
}

func (c *fakeClock) advance(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.t = c.t.Add(d)
}

func axNode(id int64, name string, box *browsernode.BoundingBox) *browsernode.AxNode {
	return &browsernode.AxNode{
		Ref:  &browsernode.ElementRef{Id: id},
		Role: "button",
		Name: name,
		Box:  box,
	}
}

// mkBox 与切片 C 测试的 box helper 同义；避开同名冲突（同包并行切片）。
func mkBox(x, y, w, h float64) *browsernode.BoundingBox {
	return &browsernode.BoundingBox{X: x, Y: y, Width: w, Height: h}
}

// alignedSnapshot 构造一份通过对齐校验的快照。截图字节是无法被 PNG 解码的
// 占位（模拟 fake 驱动），范围校验被跳过，Ref/Box 存在性校验仍生效。
func alignedSnapshot() *browsernode.MultimodalSnapshot {
	return &browsernode.MultimodalSnapshot{
		AxTree: []*browsernode.AxNode{axNode(1, "提交", mkBox(10, 10, 100, 30))},
		Screenshot: &browsernode.Screenshot{
			Data:             []byte("fake-png-bytes"),
			MimeType:         "image/png",
			DevicePixelRatio: 2,
		},
	}
}

// realPNG 编码一张真实 PNG，供包围盒范围校验测试解析出像素尺寸。
func realPNG(t *testing.T, w, h int) []byte {
	t.Helper()
	var buf bytes.Buffer
	if err := png.Encode(&buf, image.NewRGBA(image.Rect(0, 0, w, h))); err != nil {
		t.Fatalf("encode png: %v", err)
	}
	return buf.Bytes()
}

func newTestOrchestrator(stub *stubNode, opts ...Option) Orchestrator {
	return NewOrchestrator(stub, opts...)
}

// ---------------------------------------------------------------------------
// 分级采集编排（spec「分级采集编排」）
// ---------------------------------------------------------------------------

func TestSenseDefaultRequestsOnlyLightChannels(t *testing.T) {
	stub := &stubNode{caps: allCaps(), snapshots: []*browsernode.MultimodalSnapshot{alignedSnapshot()}}
	orch := newTestOrchestrator(stub)

	if _, err := orch.Sense(context.Background(), &Request{}); err != nil {
		t.Fatalf("Sense: %v", err)
	}

	req := stub.lastRequest()
	want := []browsernode.SnapshotChannel{chAXTree, chDOMSummary}
	if len(req.GetChannels()) != len(want) {
		t.Fatalf("channels = %v, want %v", req.GetChannels(), want)
	}
	for i, ch := range want {
		if req.GetChannels()[i] != ch {
			t.Fatalf("channels = %v, want %v", req.GetChannels(), want)
		}
	}
	if len(req.GetOcrRegions()) != 0 {
		t.Fatalf("default request must not carry ocr_regions, got %v", req.GetOcrRegions())
	}
}

func TestSenseWantScreenshotAddsScreenshotChannel(t *testing.T) {
	stub := &stubNode{caps: allCaps(), snapshots: []*browsernode.MultimodalSnapshot{alignedSnapshot()}}
	orch := newTestOrchestrator(stub)

	if _, err := orch.Sense(context.Background(), &Request{WantScreenshot: true}); err != nil {
		t.Fatalf("Sense: %v", err)
	}

	req := stub.lastRequest()
	if !channelListContains(req.GetChannels(), chScreenshot) {
		t.Fatalf("channels = %v, want screenshot channel included", req.GetChannels())
	}
	if channelListContains(req.GetChannels(), chOCR) {
		t.Fatalf("OCR channel must not be requested without regions, channels = %v", req.GetChannels())
	}
}

func TestSenseOCRRegionsAddOCRChannelWithExactRegions(t *testing.T) {
	stub := &stubNode{caps: allCaps(), snapshots: []*browsernode.MultimodalSnapshot{alignedSnapshot()}}
	orch := newTestOrchestrator(stub)

	// 模拟 canvas 元素包围盒：OCR 必须局部化到恰好这个盒（禁止整页）。
	canvasBox := mkBox(40, 60, 320, 200)
	_, err := orch.Sense(context.Background(), &Request{
		OCRRegions: []*browsernode.BoundingBox{canvasBox},
	})
	if err != nil {
		t.Fatalf("Sense: %v", err)
	}

	req := stub.lastRequest()
	if !channelListContains(req.GetChannels(), chOCR) {
		t.Fatalf("channels = %v, want OCR channel included", req.GetChannels())
	}
	regions := req.GetOcrRegions()
	if len(regions) != 1 {
		t.Fatalf("ocr_regions = %v, want exactly the canvas box", regions)
	}
	got := regions[0]
	if got.GetX() != 40 || got.GetY() != 60 || got.GetWidth() != 320 || got.GetHeight() != 200 {
		t.Fatalf("ocr_regions[0] = %+v, want the canvas bounding box", got)
	}
}

func TestSenseWantNetworkAddsNetworkChannel(t *testing.T) {
	stub := &stubNode{caps: allCaps(), snapshots: []*browsernode.MultimodalSnapshot{alignedSnapshot()}}
	orch := newTestOrchestrator(stub)

	if _, err := orch.Sense(context.Background(), &Request{WantNetwork: true}); err != nil {
		t.Fatalf("Sense: %v", err)
	}
	if !channelListContains(stub.lastRequest().GetChannels(), chNetwork) {
		t.Fatalf("channels = %v, want network channel included", stub.lastRequest().GetChannels())
	}
}

// ---------------------------------------------------------------------------
// Caps 协商与降级（spec「驱动能力协商与降级」）
// ---------------------------------------------------------------------------

func TestSenseDegradesWhenDriverLacksOCR(t *testing.T) {
	caps := allCaps()
	caps.MultimodalOcr = false
	stub := &stubNode{caps: caps, snapshots: []*browsernode.MultimodalSnapshot{alignedSnapshot()}}
	orch := newTestOrchestrator(stub)

	res, err := orch.Sense(context.Background(), &Request{
		OCRRegions: []*browsernode.BoundingBox{mkBox(0, 0, 10, 10)},
	})
	if err != nil {
		t.Fatalf("single-channel degradation must not fail the call, got %v", err)
	}
	if !channelListContains(res.MissingChannels, chOCR) {
		t.Fatalf("MissingChannels = %v, want OCR channel annotated", res.MissingChannels)
	}
	req := stub.lastRequest()
	if channelListContains(req.GetChannels(), chOCR) {
		t.Fatalf("degraded request must not carry OCR channel, channels = %v", req.GetChannels())
	}
	if len(req.GetOcrRegions()) != 0 {
		t.Fatalf("degraded request must not carry ocr_regions, got %v", req.GetOcrRegions())
	}
}

func TestSenseCapabilitiesFetchedOnce(t *testing.T) {
	stub := &stubNode{caps: allCaps(), snapshots: []*browsernode.MultimodalSnapshot{alignedSnapshot()}}
	orch := newTestOrchestrator(stub)

	for range 3 {
		if _, err := orch.Sense(context.Background(), &Request{}); err != nil {
			t.Fatalf("Sense: %v", err)
		}
	}
	if stub.capabilitiesCalls != 1 {
		t.Fatalf("Capabilities called %d times, want 1 (cached)", stub.capabilitiesCalls)
	}
}

// ---------------------------------------------------------------------------
// 对齐性校验（spec「快照对齐性校验」）
// ---------------------------------------------------------------------------

func TestSenseAlignedSnapshotPassesOnFirstAttempt(t *testing.T) {
	stub := &stubNode{caps: allCaps(), snapshots: []*browsernode.MultimodalSnapshot{alignedSnapshot()}}
	orch := newTestOrchestrator(stub)

	res, err := orch.Sense(context.Background(), &Request{WantScreenshot: true})
	if err != nil {
		t.Fatalf("Sense: %v", err)
	}
	if res.Snapshot == nil {
		t.Fatal("Result.Snapshot is nil")
	}
	if got := stub.snapshotCallCount(); got != 1 {
		t.Fatalf("Snapshot called %d times, want 1", got)
	}
}

func TestSenseRealignsAfterRejectingMisalignedSnapshot(t *testing.T) {
	misaligned := &browsernode.MultimodalSnapshot{
		// 可交互节点缺 Box：无法跨模态交叉印证，必须拒收。
		AxTree:     []*browsernode.AxNode{axNode(1, "提交", nil)},
		Screenshot: alignedSnapshot().GetScreenshot(),
	}
	stub := &stubNode{
		caps:      allCaps(),
		snapshots: []*browsernode.MultimodalSnapshot{misaligned, misaligned, alignedSnapshot()},
	}
	orch := newTestOrchestrator(stub)

	res, err := orch.Sense(context.Background(), &Request{WantScreenshot: true})
	if err != nil {
		t.Fatalf("Sense must succeed after realignment, got %v", err)
	}
	if got := stub.snapshotCallCount(); got != 3 {
		t.Fatalf("Snapshot called %d times, want 3 (2 rejected + 1 accepted)", got)
	}
	if res.Snapshot.GetAxTree()[0].GetBox() == nil {
		t.Fatal("accepted snapshot must be the aligned one")
	}
}

func TestSenseReturnsAlignmentErrorAfterRealignLimit(t *testing.T) {
	misaligned := &browsernode.MultimodalSnapshot{
		AxTree:     []*browsernode.AxNode{{Role: "button", Name: "提交", Box: mkBox(0, 0, 1, 1)}}, // 缺 Ref
		Screenshot: alignedSnapshot().GetScreenshot(),
	}
	stub := &stubNode{caps: allCaps(), snapshots: []*browsernode.MultimodalSnapshot{misaligned}}
	orch := newTestOrchestrator(stub)

	_, err := orch.Sense(context.Background(), &Request{WantScreenshot: true})
	var alignErr *AlignmentError
	if !errors.As(err, &alignErr) {
		t.Fatalf("err = %v, want *AlignmentError", err)
	}
	// 默认重采上限 2（design 初值）：首采 + 2 次重采 = 3 次尝试。
	if alignErr.Attempts != 3 {
		t.Fatalf("Attempts = %d, want 3", alignErr.Attempts)
	}
	if len(alignErr.Reasons) == 0 {
		t.Fatal("Reasons must carry the last validation failures")
	}
	if got := stub.snapshotCallCount(); got != 3 {
		t.Fatalf("Snapshot called %d times, want 3", got)
	}
}

func TestSenseRejectsEmptyScreenshotWhenChannelRequested(t *testing.T) {
	noShot := &browsernode.MultimodalSnapshot{
		AxTree: []*browsernode.AxNode{axNode(1, "提交", mkBox(0, 0, 10, 10))},
	}
	stub := &stubNode{caps: allCaps(), snapshots: []*browsernode.MultimodalSnapshot{noShot}}
	orch := newTestOrchestrator(stub, WithRealignLimit(0))

	_, err := orch.Sense(context.Background(), &Request{WantScreenshot: true})
	var alignErr *AlignmentError
	if !errors.As(err, &alignErr) {
		t.Fatalf("err = %v, want *AlignmentError for empty screenshot", err)
	}
}

func TestSenseRejectsNonPositiveDevicePixelRatio(t *testing.T) {
	snap := alignedSnapshot()
	snap.Screenshot.DevicePixelRatio = 0
	stub := &stubNode{caps: allCaps(), snapshots: []*browsernode.MultimodalSnapshot{snap}}
	orch := newTestOrchestrator(stub, WithRealignLimit(0))

	_, err := orch.Sense(context.Background(), &Request{WantScreenshot: true})
	var alignErr *AlignmentError
	if !errors.As(err, &alignErr) {
		t.Fatalf("err = %v, want *AlignmentError for DPR<=0", err)
	}
}

func TestSenseRejectsBoxExceedingDecodableScreenshotBounds(t *testing.T) {
	snap := &browsernode.MultimodalSnapshot{
		// 真实 100x80 PNG：包围盒右缘 150 超出像素范围，必须拒收。
		AxTree: []*browsernode.AxNode{axNode(1, "提交", mkBox(50, 10, 100, 30))},
		Screenshot: &browsernode.Screenshot{
			Data:             realPNG(t, 100, 80),
			MimeType:         "image/png",
			DevicePixelRatio: 1,
		},
	}
	stub := &stubNode{caps: allCaps(), snapshots: []*browsernode.MultimodalSnapshot{snap}}
	orch := newTestOrchestrator(stub, WithRealignLimit(0))

	_, err := orch.Sense(context.Background(), &Request{WantScreenshot: true})
	var alignErr *AlignmentError
	if !errors.As(err, &alignErr) {
		t.Fatalf("err = %v, want *AlignmentError for out-of-bounds box", err)
	}
}

func TestSenseAcceptsBoxWithinDecodableScreenshotBounds(t *testing.T) {
	snap := &browsernode.MultimodalSnapshot{
		AxTree: []*browsernode.AxNode{axNode(1, "提交", mkBox(10, 10, 80, 60))},
		Screenshot: &browsernode.Screenshot{
			Data:             realPNG(t, 100, 80),
			MimeType:         "image/png",
			DevicePixelRatio: 1,
		},
	}
	stub := &stubNode{caps: allCaps(), snapshots: []*browsernode.MultimodalSnapshot{snap}}
	orch := newTestOrchestrator(stub, WithRealignLimit(0))

	if _, err := orch.Sense(context.Background(), &Request{WantScreenshot: true}); err != nil {
		t.Fatalf("in-bounds box must pass, got %v", err)
	}
}

func TestSenseSkipsBoundsCheckForUndecodableScreenshotBytes(t *testing.T) {
	// fake 驱动的占位截图字节无法解码出尺寸：范围校验跳过（存在性校验
	// 仍生效），巨大包围盒不导致拒收。
	snap := &browsernode.MultimodalSnapshot{
		AxTree:     []*browsernode.AxNode{axNode(1, "提交", mkBox(0, 0, 99999, 99999))},
		Screenshot: alignedSnapshot().GetScreenshot(),
	}
	stub := &stubNode{caps: allCaps(), snapshots: []*browsernode.MultimodalSnapshot{snap}}
	orch := newTestOrchestrator(stub, WithRealignLimit(0))

	if _, err := orch.Sense(context.Background(), &Request{WantScreenshot: true}); err != nil {
		t.Fatalf("undecodable screenshot must skip bounds check, got %v", err)
	}
}
