// fakenode_test.go 提供测试内可记录请求的 fake BrowserNode（参考
// drivers/fake/harness.go 的 bufconn 模式）。特意走真实 gRPC 序列化路径：
// I-5 断言（HumanType 收到的是 secret_ref oneof 而非明文）要在线路层捕获。
package orchestrator

import (
	"context"
	stdjson "encoding/json"
	"net"
	"sort"
	"sync"
	"testing"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/test/bufconn"

	browsernode "github.com/WW-AI-Lab/Agent-RPA/api/proto"
	"github.com/WW-AI-Lab/Agent-RPA/internal/recorder"
)

// fakeNode 记录收到的全部请求，供测试断言"驱动端到底收到了什么"。
type fakeNode struct {
	browsernode.UnimplementedBrowserNodeServer

	mu    sync.Mutex
	calls []string

	launchReqs   []*browsernode.LaunchSessionRequest
	navigateReqs []*browsernode.NavigateRequest
	clickReqs    []*browsernode.HumanClickRequest
	typeReqs     []*browsernode.HumanTypeRequest
	scrollReqs   []*browsernode.HumanScrollRequest
	snapshotReqs []*browsernode.SnapshotRequest
	extractReqs  []*browsernode.ExtractRequest
	assertReqs   []*browsernode.AssertRequest
	closeReqs    []*browsernode.CloseSessionRequest

	// 可控响应：domSummary=nil 模拟 DOM 通道缺席（降级场景）。
	axNodes     []*browsernode.AxNode
	domSummary  *string
	extractJSON string
	assertOK    bool
	blockerKind browsernode.BlockerKind
}

func newFakeNode() *fakeNode {
	dom := "<main><form>搜索表单</form></main>"
	return &fakeNode{
		axNodes: []*browsernode.AxNode{
			{
				Ref:  &browsernode.ElementRef{Id: 1},
				Role: "button",
				Name: "搜索",
				Box:  &browsernode.BoundingBox{X: 10, Y: 20, Width: 100, Height: 40},
			},
			{
				Ref:  &browsernode.ElementRef{Id: 2},
				Role: "textbox",
				Name: "搜索关键词",
				Box:  &browsernode.BoundingBox{X: 10, Y: 80, Width: 300, Height: 32},
			},
		},
		domSummary:  &dom,
		extractJSON: "{}",
		assertOK:    true,
	}
}

func (f *fakeNode) record(name string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, name)
}

func (f *fakeNode) callNames() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := make([]string, len(f.calls))
	copy(out, f.calls)
	return out
}

func (f *fakeNode) LaunchSession(ctx context.Context, req *browsernode.LaunchSessionRequest) (*browsernode.LaunchSessionResponse, error) {
	f.record("LaunchSession")
	f.mu.Lock()
	f.launchReqs = append(f.launchReqs, req)
	f.mu.Unlock()
	return &browsernode.LaunchSessionResponse{Session: &browsernode.SessionHandle{Id: "sess-1"}}, nil
}

func (f *fakeNode) Navigate(ctx context.Context, req *browsernode.NavigateRequest) (*browsernode.NavigateResponse, error) {
	f.record("Navigate")
	f.mu.Lock()
	f.navigateReqs = append(f.navigateReqs, req)
	f.mu.Unlock()
	return &browsernode.NavigateResponse{Page: &browsernode.PageRef{Id: "page-1"}}, nil
}

func (f *fakeNode) Snapshot(ctx context.Context, req *browsernode.SnapshotRequest) (*browsernode.SnapshotResponse, error) {
	f.record("Snapshot")
	f.mu.Lock()
	defer f.mu.Unlock()
	f.snapshotReqs = append(f.snapshotReqs, req)
	resp := alignedTestSnapshot(req, f.axNodes, f.domSummary)
	if f.blockerKind != browsernode.BlockerKind_BLOCKER_KIND_UNKNOWN {
		resp.Snapshot.PageState.Blockers = []*browsernode.PageBlocker{{Kind: f.blockerKind, Blocking: true, Reason: "TEST_BLOCKER"}}
	}
	return resp, nil
}

func alignedTestSnapshot(req *browsernode.SnapshotRequest, source []*browsernode.AxNode, dom *string) *browsernode.SnapshotResponse {
	const snapshotID = "snapshot-test-1"
	const epoch = uint64(1)
	requested := map[browsernode.SnapshotChannel]bool{browsernode.SnapshotChannel_SNAPSHOT_CHANNEL_AX_TREE: true}
	if len(req.GetChannels()) == 0 {
		requested[browsernode.SnapshotChannel_SNAPSHOT_CHANNEL_SCREENSHOT] = true
	} else {
		for _, channel := range req.GetChannels() {
			requested[channel] = true
		}
	}

	nodes := make([]*browsernode.AxNode, 0, len(source))
	for _, raw := range source {
		n := *raw
		ref := *raw.GetRef()
		ref.SnapshotId, ref.Epoch = snapshotID, epoch
		n.Ref = &ref
		n.SnapshotId, n.Epoch = snapshotID, epoch
		n.Visible, n.Occluded, n.InViewport = testBool(true), testBool(false), testBool(true)
		n.Disabled, n.Actionable = testBool(false), testBool(true)
		n.SourceChannels = []browsernode.SnapshotChannel{browsernode.SnapshotChannel_SNAPSHOT_CHANNEL_AX_TREE}
		nodes = append(nodes, &n)
	}

	state := &browsernode.PageState{
		Status: browsernode.PageStateStatus_PAGE_STATE_STATUS_READY, SnapshotId: snapshotID, Epoch: epoch,
		Url: "https://example.test/", Title: "Contract Page", DocumentIdentity: "doc-test-1", CapturedAtMs: 1,
	}
	for _, channel := range []browsernode.SnapshotChannel{
		browsernode.SnapshotChannel_SNAPSHOT_CHANNEL_AX_TREE,
		browsernode.SnapshotChannel_SNAPSHOT_CHANNEL_SCREENSHOT,
		browsernode.SnapshotChannel_SNAPSHOT_CHANNEL_DOM_SUMMARY,
		browsernode.SnapshotChannel_SNAPSHOT_CHANNEL_OCR,
		browsernode.SnapshotChannel_SNAPSHOT_CHANNEL_NETWORK,
	} {
		availability := browsernode.SnapshotChannelAvailability_SNAPSHOT_CHANNEL_AVAILABILITY_NOT_REQUESTED
		errorCode := ""
		if requested[channel] {
			availability = browsernode.SnapshotChannelAvailability_SNAPSHOT_CHANNEL_AVAILABILITY_AVAILABLE
			if channel == browsernode.SnapshotChannel_SNAPSHOT_CHANNEL_DOM_SUMMARY && dom == nil {
				availability = browsernode.SnapshotChannelAvailability_SNAPSHOT_CHANNEL_AVAILABILITY_ERROR
				errorCode = "DOM_MISSING"
			}
		}
		state.Channels = append(state.Channels, &browsernode.SnapshotChannelStatus{
			Channel: channel, Availability: availability, ErrorCode: errorCode, SnapshotId: snapshotID, Epoch: epoch,
		})
	}

	snapshot := &browsernode.MultimodalSnapshot{AxTree: nodes, PageState: state}
	if requested[browsernode.SnapshotChannel_SNAPSHOT_CHANNEL_SCREENSHOT] {
		snapshot.Screenshot = &browsernode.Screenshot{
			Data: []byte{0x89, 0x50, 0x4E, 0x47}, MimeType: "image/png", DevicePixelRatio: 2,
			SnapshotId: snapshotID, Epoch: epoch,
		}
	}
	if requested[browsernode.SnapshotChannel_SNAPSHOT_CHANNEL_DOM_SUMMARY] && dom != nil {
		value := *dom
		snapshot.DomSummary = &value
	}
	if requested[browsernode.SnapshotChannel_SNAPSHOT_CHANNEL_OCR] {
		snapshot.Ocr = []*browsernode.OcrText{{
			Text: "可见文本", Box: &browsernode.BoundingBox{X: 4, Y: 5, Width: 80, Height: 16},
			SnapshotId: snapshotID, Epoch: epoch,
		}}
	}
	if requested[browsernode.SnapshotChannel_SNAPSHOT_CHANNEL_NETWORK] {
		snapshot.Network = []*browsernode.NetworkSignal{{
			Url: "https://example.test/api/items", Kind: "fetch", Phase: browsernode.NetworkSignal_PHASE_LOADING_FINISHED,
			Method: "GET", Status: 200, RequestId: "request-1", TimestampMs: 2,
			SnapshotId: snapshotID, Epoch: epoch,
		}}
	}
	return &browsernode.SnapshotResponse{Snapshot: snapshot}
}

func testBool(v bool) *bool { return &v }

func (f *fakeNode) HumanClick(ctx context.Context, req *browsernode.HumanClickRequest) (*browsernode.HumanClickResponse, error) {
	f.record("HumanClick")
	f.mu.Lock()
	f.clickReqs = append(f.clickReqs, req)
	f.mu.Unlock()
	outcome := stableFakeActionOutcome(req.GetIntent(), 1)
	if req.GetIntent().GetKind() == browsernode.SemanticActionKind_SEMANTIC_ACTION_KIND_SELECT {
		outcome.SelectedValue = req.GetIntent().GetSelect().GetValue()
		outcome.SelectInputEvents = 1
		outcome.SelectChangeEvents = 1
	}
	return &browsernode.HumanClickResponse{Outcome: outcome}, nil
}

func (f *fakeNode) HumanType(ctx context.Context, req *browsernode.HumanTypeRequest) (*browsernode.HumanTypeResponse, error) {
	f.record("HumanType")
	f.mu.Lock()
	f.typeReqs = append(f.typeReqs, req)
	f.mu.Unlock()
	outcome := stableFakeActionOutcome(req.GetIntent(), uint32(len([]rune(req.GetText()))))
	outcome.CharactersInput = uint32(len([]rune(req.GetText())))
	return &browsernode.HumanTypeResponse{Outcome: outcome}, nil
}

func (f *fakeNode) HumanScroll(ctx context.Context, req *browsernode.HumanScrollRequest) (*browsernode.HumanScrollResponse, error) {
	f.record("HumanScroll")
	f.mu.Lock()
	f.scrollReqs = append(f.scrollReqs, req)
	f.mu.Unlock()
	outcome := stableFakeActionOutcome(req.GetIntent(), 1)
	if scroll := req.GetIntent().GetScroll(); scroll != nil {
		switch scroll.GetDirection() {
		case browsernode.ScrollDirection_SCROLL_DIRECTION_UP:
			outcome.ActualScrollDeltaY = -scroll.GetDistance()
		case browsernode.ScrollDirection_SCROLL_DIRECTION_DOWN:
			outcome.ActualScrollDeltaY = scroll.GetDistance()
		case browsernode.ScrollDirection_SCROLL_DIRECTION_LEFT:
			outcome.ActualScrollDeltaX = -scroll.GetDistance()
		case browsernode.ScrollDirection_SCROLL_DIRECTION_RIGHT:
			outcome.ActualScrollDeltaX = scroll.GetDistance()
		}
		outcome.ActualScrollContainer = req.GetTarget()
	}
	return &browsernode.HumanScrollResponse{Outcome: outcome}, nil
}

func stableFakeActionOutcome(intent *browsernode.ActionIntent, events uint32) *browsernode.ActionOutcome {
	return &browsernode.ActionOutcome{
		ActionId:      intent.GetActionId(),
		TerminalState: browsernode.ActionTerminalState_ACTION_TERMINAL_STATE_STABLE,
		Stages: []*browsernode.ActionStage{
			{Phase: browsernode.ActionPhase_ACTION_PHASE_INPUT_STARTED, TimestampMs: 1},
			{Phase: browsernode.ActionPhase_ACTION_PHASE_INPUT_COMPLETED, TimestampMs: 2},
			{Phase: browsernode.ActionPhase_ACTION_PHASE_STABLE, TimestampMs: 3},
		},
		ExpectedEpoch:      intent.GetExpectedEpoch(),
		ObservedEpoch:      intent.GetExpectedEpoch(),
		SideEffectState:    browsernode.SideEffectState_SIDE_EFFECT_STATE_COMPLETE,
		NavigationState:    browsernode.ActionNavigationState_ACTION_NAVIGATION_STATE_NOT_STARTED,
		StabilityState:     browsernode.ActionStabilityState_ACTION_STABILITY_STATE_STABLE,
		PostconditionState: browsernode.ActionPostconditionState_ACTION_POSTCONDITION_STATE_NOT_REQUESTED,
		InputEventCount:    events,
		InputPath:          browsernode.ActionInputPath_ACTION_INPUT_PATH_CDP_FALLBACK,
	}
}

func (f *fakeNode) Extract(ctx context.Context, req *browsernode.ExtractRequest) (*browsernode.ExtractResponse, error) {
	f.record("Extract")
	f.mu.Lock()
	f.extractReqs = append(f.extractReqs, req)
	json := f.extractJSON
	f.mu.Unlock()
	var wire struct {
		Fields map[string]struct {
			Scope string `json:"scope"`
		} `json:"fields"`
		Items *struct {
			Fields map[string]struct {
				Scope string `json:"scope"`
			} `json:"fields"`
		} `json:"items"`
	}
	_ = stdjson.Unmarshal([]byte(req.GetSchema()), &wire)
	fields := wire.Fields
	if wire.Items != nil {
		fields = wire.Items.Fields
	}
	names := make([]string, 0, len(fields))
	for name := range fields {
		names = append(names, name)
	}
	sort.Strings(names)
	provenance := make([]*browsernode.FieldProvenance, 0, len(fields))
	for _, name := range names {
		field := fields[name]
		provenance = append(provenance, &browsernode.FieldProvenance{
			FieldPath: "$" + "." + name, SourceLocator: field.Scope,
			Ref:           &browsernode.ElementRef{Id: int64(len(provenance) + 1), SnapshotId: req.GetSnapshotId(), Epoch: req.GetEpoch()},
			SourceChannel: browsernode.SnapshotChannel_SNAPSHOT_CHANNEL_DOM_SUMMARY,
			SourceKind:    browsernode.ExtractionSourceKind_EXTRACTION_SOURCE_KIND_TEXT,
			SnapshotId:    req.GetSnapshotId(), Epoch: req.GetEpoch(),
		})
	}
	return &browsernode.ExtractResponse{
		Data: &browsernode.StructuredData{Json: json}, Status: browsernode.ExtractionStatus_EXTRACTION_STATUS_SUCCEEDED,
		Provenance: provenance,
		PageState: &browsernode.PageState{Status: browsernode.PageStateStatus_PAGE_STATE_STATUS_READY,
			SnapshotId: req.GetSnapshotId(), Epoch: req.GetEpoch(), DocumentIdentity: "doc-test-1"},
	}, nil
}

func (f *fakeNode) Assert(ctx context.Context, req *browsernode.AssertRequest) (*browsernode.AssertResponse, error) {
	f.record("Assert")
	f.mu.Lock()
	f.assertReqs = append(f.assertReqs, req)
	ok := f.assertOK
	f.mu.Unlock()
	return &browsernode.AssertResponse{Ok: ok}, nil
}

func (f *fakeNode) CloseSession(ctx context.Context, req *browsernode.CloseSessionRequest) (*browsernode.CloseSessionResponse, error) {
	f.record("CloseSession")
	f.mu.Lock()
	f.closeReqs = append(f.closeReqs, req)
	f.mu.Unlock()
	return &browsernode.CloseSessionResponse{}, nil
}

// dialFake 以 bufconn 起真实 gRPC server 并返回符合接缝的 NodeDialer。
func dialFake(t *testing.T, node *fakeNode) NodeDialer {
	t.Helper()

	lis := bufconn.Listen(1 << 20)
	srv := grpc.NewServer()
	browsernode.RegisterBrowserNodeServer(srv, node)
	go func() {
		_ = srv.Serve(lis)
	}()
	t.Cleanup(func() {
		srv.GracefulStop()
		_ = lis.Close()
	})

	return func(ctx context.Context) (browsernode.BrowserNodeClient, func() error, error) {
		conn, err := grpc.NewClient(
			"passthrough:///bufconn",
			grpc.WithContextDialer(func(ctx context.Context, _ string) (net.Conn, error) {
				return lis.DialContext(ctx)
			}),
			grpc.WithTransportCredentials(insecure.NewCredentials()),
		)
		if err != nil {
			return nil, nil, err
		}
		return browsernode.NewBrowserNodeClient(conn), conn.Close, nil
	}
}

// stubCrystallizer 记录移交的 meta/entries，返回预置 outcome 或错误。
type stubCrystallizer struct {
	mu      sync.Mutex
	called  int
	meta    recorder.TraceMeta
	entries []recorder.Entry
	outcome *CrystallizeOutcome
	err     error
}

func (c *stubCrystallizer) Crystallize(ctx context.Context, meta recorder.TraceMeta, entries []recorder.Entry) (*CrystallizeOutcome, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.called++
	c.meta = meta
	c.entries = entries
	if c.err != nil {
		return nil, c.err
	}
	return c.outcome, nil
}

var fixedNow = time.Date(2026, 7, 11, 4, 0, 0, 0, time.UTC)

// newTestService 组装带 fake 传输与可注入依赖的探索服务。
func newTestService(t *testing.T, node *fakeNode, cryst Crystallizer) (*ExploreService, *recorder.Store) {
	t.Helper()
	store := recorder.NewStore()
	svc := NewExploreService(dialFake(t, node), store, cryst,
		WithNow(func() time.Time { return fixedNow }),
	)
	return svc, store
}

// mustCreateRun 用统一入参创建 Run（意图参数 keyword 供输入来源标注测试用）。
func mustCreateRun(t *testing.T, svc *ExploreService) string {
	t.Helper()
	res, err := svc.CreateRun(context.Background(), CreateRunRequest{
		Intent:          "在示例站搜索商品并抽取结果",
		Site:            "example.com",
		Profile:         "mac-m4-chrome-stable",
		Seed:            "identity-A",
		Tier:            browsernode.Tier_TIER_T2,
		IntentParams:    map[string]string{"keyword": "机械键盘"},
		ExploredByModel: "fable-5",
	})
	if err != nil {
		t.Fatalf("CreateRun: %v", err)
	}
	// fake BrowserNode 代表已带一个默认 tab 的测试会话；真实调用方应先经
	// NavigateResponse 获得不透明 PageRef。安全 executor 不接受空 page。
	run, err := svc.get(res.RunID)
	if err != nil {
		t.Fatalf("get run: %v", err)
	}
	run.mu.Lock()
	run.page = &browsernode.PageRef{Id: "page-1"}
	run.mu.Unlock()
	return res.RunID
}
