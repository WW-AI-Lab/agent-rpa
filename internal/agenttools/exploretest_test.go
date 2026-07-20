// exploretest_test.go 为低层工具测试（session_tools_test.go / primitives_test.go）
// 提供共享 fake：bufconn 起真实 gRPC BrowserNode（参考 internal/orchestrator/
// fakenode_test.go 与 drivers/fake/harness.go 的接线模式——测试文件不可跨包
// import，此处自建等价 fake），组装真实 *orchestrator.ExploreService 注入 Deps。
// 走真实 protobuf 序列化路径：I-5 断言（HumanType 收到 secret_ref oneof 而非
// 明文）要在线路层捕获。
package agenttools

import (
	"context"
	"fmt"
	"net"
	"sync"
	"testing"

	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/test/bufconn"

	browsernode "github.com/WW-AI-Lab/Agent-RPA/api/proto"
	"github.com/WW-AI-Lab/Agent-RPA/internal/orchestrator"
	"github.com/WW-AI-Lab/Agent-RPA/internal/recorder"
)

// lowLevelFakeNode 记录收到的请求，返回确定性多模态假数据（button+textbox
// 两个 AX 节点，textbox 供 %变量% 占位候选断言）。
type lowLevelFakeNode struct {
	browsernode.UnimplementedBrowserNodeServer

	mu                         sync.Mutex
	calls                      []string
	typeReqs                   []*browsernode.HumanTypeRequest
	clickReqs                  []*browsernode.HumanClickRequest
	scrollReqs                 []*browsernode.HumanScrollRequest
	closeReqs                  []*browsernode.CloseSessionRequest
	snapshotReqs               []*browsernode.SnapshotRequest
	legacyEmptyActionResponses bool

	extractJSON        string
	extractStatus      browsernode.ExtractionStatus
	extractDiagnostics []*browsernode.ExtractionDiagnostic
	blockerKind        browsernode.BlockerKind
}

func newLowLevelFakeNode() *lowLevelFakeNode {
	return &lowLevelFakeNode{
		extractJSON:   `{"title":"机械键盘","price":"299"}`,
		extractStatus: browsernode.ExtractionStatus_EXTRACTION_STATUS_SUCCEEDED,
	}
}

func (f *lowLevelFakeNode) record(name string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, name)
}

func (f *lowLevelFakeNode) callCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.calls)
}

func (f *lowLevelFakeNode) LaunchSession(ctx context.Context, req *browsernode.LaunchSessionRequest) (*browsernode.LaunchSessionResponse, error) {
	f.record("LaunchSession")
	return &browsernode.LaunchSessionResponse{Session: &browsernode.SessionHandle{Id: "sess-1"}}, nil
}

func (f *lowLevelFakeNode) Navigate(ctx context.Context, req *browsernode.NavigateRequest) (*browsernode.NavigateResponse, error) {
	f.record("Navigate")
	return &browsernode.NavigateResponse{Page: &browsernode.PageRef{Id: "page-1"}}, nil
}

func (f *lowLevelFakeNode) Snapshot(ctx context.Context, req *browsernode.SnapshotRequest) (*browsernode.SnapshotResponse, error) {
	f.record("Snapshot")
	f.mu.Lock()
	f.snapshotReqs = append(f.snapshotReqs, req)
	f.mu.Unlock()
	dom := "<main><form>搜索表单</form></main>"
	resp := alignedLowLevelSnapshot(req, &dom)
	if f.blockerKind != browsernode.BlockerKind_BLOCKER_KIND_UNKNOWN {
		resp.Snapshot.PageState.Blockers = []*browsernode.PageBlocker{{Kind: f.blockerKind, Blocking: true, Reason: "TEST_BLOCKER"}}
	}
	return resp, nil
}

func alignedLowLevelSnapshot(req *browsernode.SnapshotRequest, dom *string) *browsernode.SnapshotResponse {
	const snapshotID = "snapshot-tools-1"
	const epoch = uint64(1)
	requested := map[browsernode.SnapshotChannel]bool{browsernode.SnapshotChannel_SNAPSHOT_CHANNEL_AX_TREE: true}
	if len(req.GetChannels()) == 0 {
		requested[browsernode.SnapshotChannel_SNAPSHOT_CHANNEL_SCREENSHOT] = true
	} else {
		for _, channel := range req.GetChannels() {
			requested[channel] = true
		}
	}
	makeNode := func(id int64, role, name string, y, width float64) *browsernode.AxNode {
		return &browsernode.AxNode{
			Ref:  &browsernode.ElementRef{Id: id, SnapshotId: snapshotID, Epoch: epoch},
			Role: role, Name: name, Box: &browsernode.BoundingBox{X: 10, Y: y, Width: width, Height: 32},
			SnapshotId: snapshotID, Epoch: epoch,
			CandidateSafety: browsernode.CandidateSafety_CANDIDATE_SAFETY_SAFE,
			Visible:         toolBool(true), Occluded: toolBool(false), InViewport: toolBool(true),
			Disabled: toolBool(false), Actionable: toolBool(true),
			SourceChannels: []browsernode.SnapshotChannel{browsernode.SnapshotChannel_SNAPSHOT_CHANNEL_AX_TREE},
		}
	}
	state := &browsernode.PageState{
		Status: browsernode.PageStateStatus_PAGE_STATE_STATUS_READY, SnapshotId: snapshotID, Epoch: epoch,
		Url: "https://ecom-x.example/", Title: "Contract Page", DocumentIdentity: "doc-tools-1", CapturedAtMs: 1,
	}
	for _, channel := range []browsernode.SnapshotChannel{
		browsernode.SnapshotChannel_SNAPSHOT_CHANNEL_AX_TREE,
		browsernode.SnapshotChannel_SNAPSHOT_CHANNEL_SCREENSHOT,
		browsernode.SnapshotChannel_SNAPSHOT_CHANNEL_DOM_SUMMARY,
		browsernode.SnapshotChannel_SNAPSHOT_CHANNEL_OCR,
		browsernode.SnapshotChannel_SNAPSHOT_CHANNEL_NETWORK,
	} {
		availability := browsernode.SnapshotChannelAvailability_SNAPSHOT_CHANNEL_AVAILABILITY_NOT_REQUESTED
		if requested[channel] {
			availability = browsernode.SnapshotChannelAvailability_SNAPSHOT_CHANNEL_AVAILABILITY_AVAILABLE
		}
		state.Channels = append(state.Channels, &browsernode.SnapshotChannelStatus{
			Channel: channel, Availability: availability, SnapshotId: snapshotID, Epoch: epoch,
		})
	}
	snapshot := &browsernode.MultimodalSnapshot{
		AxTree:    []*browsernode.AxNode{makeNode(1, "button", "搜索", 20, 100), makeNode(2, "textbox", "搜索关键词", 80, 300)},
		PageState: state,
	}
	if requested[browsernode.SnapshotChannel_SNAPSHOT_CHANNEL_SCREENSHOT] {
		snapshot.Screenshot = &browsernode.Screenshot{
			Data: []byte{0x89, 0x50, 0x4E, 0x47}, MimeType: "image/png", DevicePixelRatio: 2,
			SnapshotId: snapshotID, Epoch: epoch,
		}
	}
	if requested[browsernode.SnapshotChannel_SNAPSHOT_CHANNEL_DOM_SUMMARY] {
		snapshot.DomSummary = dom
	}
	if requested[browsernode.SnapshotChannel_SNAPSHOT_CHANNEL_OCR] {
		snapshot.Ocr = []*browsernode.OcrText{{
			Text: "可见文本", Box: &browsernode.BoundingBox{X: 4, Y: 5, Width: 80, Height: 16},
			SnapshotId: snapshotID, Epoch: epoch,
		}}
	}
	if requested[browsernode.SnapshotChannel_SNAPSHOT_CHANNEL_NETWORK] {
		snapshot.Network = []*browsernode.NetworkSignal{{
			Url: "https://ecom-x.example/api/items", Kind: "fetch", Phase: browsernode.NetworkSignal_PHASE_LOADING_FINISHED,
			Method: "GET", Status: 200, RequestId: "request-1", TimestampMs: 2,
			SnapshotId: snapshotID, Epoch: epoch,
		}}
	}
	return &browsernode.SnapshotResponse{Snapshot: snapshot}
}

func toolBool(v bool) *bool { return &v }

func (f *lowLevelFakeNode) HumanClick(ctx context.Context, req *browsernode.HumanClickRequest) (*browsernode.HumanClickResponse, error) {
	f.record("HumanClick")
	f.mu.Lock()
	f.clickReqs = append(f.clickReqs, req)
	legacy := f.legacyEmptyActionResponses
	f.mu.Unlock()
	if legacy {
		return &browsernode.HumanClickResponse{}, nil
	}
	outcome := stableToolActionOutcome(req.GetIntent(), 1)
	if req.GetIntent().GetKind() == browsernode.SemanticActionKind_SEMANTIC_ACTION_KIND_SELECT {
		switch selector := req.GetIntent().GetSelect().GetSelector().(type) {
		case *browsernode.SelectOption_Value:
			outcome.SelectedValue = selector.Value
		case *browsernode.SelectOption_Label:
			outcome.SelectedValue = selector.Label
		case *browsernode.SelectOption_Index:
			outcome.SelectedValue = fmt.Sprintf("index:%d", selector.Index)
		}
		outcome.SelectInputEvents = 1
		outcome.SelectChangeEvents = 1
	}
	return &browsernode.HumanClickResponse{Outcome: outcome}, nil
}

func (f *lowLevelFakeNode) HumanType(ctx context.Context, req *browsernode.HumanTypeRequest) (*browsernode.HumanTypeResponse, error) {
	f.record("HumanType")
	f.mu.Lock()
	f.typeReqs = append(f.typeReqs, req)
	legacy := f.legacyEmptyActionResponses
	f.mu.Unlock()
	if legacy {
		return &browsernode.HumanTypeResponse{}, nil
	}
	events := uint32(len([]rune(req.GetText())))
	if req.GetSecretRef() != "" {
		// fake 绝不解析 Vault；只模拟 driver 已完成输入并保持 secretRef 为占位。
		events = 1
	}
	outcome := stableToolActionOutcome(req.GetIntent(), events)
	outcome.CharactersInput = events
	return &browsernode.HumanTypeResponse{Outcome: outcome}, nil
}

func (f *lowLevelFakeNode) HumanScroll(ctx context.Context, req *browsernode.HumanScrollRequest) (*browsernode.HumanScrollResponse, error) {
	f.record("HumanScroll")
	f.mu.Lock()
	f.scrollReqs = append(f.scrollReqs, req)
	legacy := f.legacyEmptyActionResponses
	f.mu.Unlock()
	if legacy {
		return &browsernode.HumanScrollResponse{}, nil
	}
	outcome := stableToolActionOutcome(req.GetIntent(), 1)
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

func stableToolActionOutcome(intent *browsernode.ActionIntent, events uint32) *browsernode.ActionOutcome {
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

func (f *lowLevelFakeNode) Extract(ctx context.Context, req *browsernode.ExtractRequest) (*browsernode.ExtractResponse, error) {
	f.record("Extract")
	f.mu.Lock()
	json := f.extractJSON
	status := f.extractStatus
	diagnostics := append([]*browsernode.ExtractionDiagnostic(nil), f.extractDiagnostics...)
	f.mu.Unlock()
	state := &browsernode.PageState{
		Status:     browsernode.PageStateStatus_PAGE_STATE_STATUS_READY,
		SnapshotId: req.GetSnapshotId(), Epoch: req.GetEpoch(),
		Url: "https://ecom-x.example/", Title: "Contract Page", DocumentIdentity: "doc-tools-1", CapturedAtMs: 1,
	}
	return &browsernode.ExtractResponse{
		Data:        &browsernode.StructuredData{Json: json},
		Status:      status,
		Diagnostics: diagnostics,
		Provenance: []*browsernode.FieldProvenance{
			{FieldPath: "/title", SourceLocator: ".title", Ref: &browsernode.ElementRef{Id: 1, SnapshotId: req.GetSnapshotId(), Epoch: req.GetEpoch()}, SourceChannel: browsernode.SnapshotChannel_SNAPSHOT_CHANNEL_DOM_SUMMARY,
				SourceKind: browsernode.ExtractionSourceKind_EXTRACTION_SOURCE_KIND_TEXT, SnapshotId: req.GetSnapshotId(), Epoch: req.GetEpoch()},
			{FieldPath: "/price", SourceLocator: ".price", Ref: &browsernode.ElementRef{Id: 2, SnapshotId: req.GetSnapshotId(), Epoch: req.GetEpoch()}, SourceChannel: browsernode.SnapshotChannel_SNAPSHOT_CHANNEL_DOM_SUMMARY,
				SourceKind: browsernode.ExtractionSourceKind_EXTRACTION_SOURCE_KIND_TEXT, SnapshotId: req.GetSnapshotId(), Epoch: req.GetEpoch()},
		},
		PageState: state,
	}, nil
}

func (f *lowLevelFakeNode) Assert(ctx context.Context, req *browsernode.AssertRequest) (*browsernode.AssertResponse, error) {
	f.record("Assert")
	return &browsernode.AssertResponse{Ok: true}, nil
}

func (f *lowLevelFakeNode) CloseSession(ctx context.Context, req *browsernode.CloseSessionRequest) (*browsernode.CloseSessionResponse, error) {
	f.record("CloseSession")
	f.mu.Lock()
	f.closeReqs = append(f.closeReqs, req)
	f.mu.Unlock()
	return &browsernode.CloseSessionResponse{}, nil
}

// dialLowLevelFake 以 bufconn 起真实 gRPC server，返回满足 NodeDialer 接缝的
// (client, release, error) 三元组拨号器。
func dialLowLevelFake(t *testing.T, node *lowLevelFakeNode) orchestrator.NodeDialer {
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

// lowLevelCryst 是可预置结局的 fake Crystallizer。
type lowLevelCryst struct {
	mu      sync.Mutex
	called  int
	entries []recorder.Entry
	outcome *orchestrator.CrystallizeOutcome
	err     error
}

func (c *lowLevelCryst) Crystallize(ctx context.Context, meta recorder.TraceMeta, entries []recorder.Entry) (*orchestrator.CrystallizeOutcome, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.called++
	c.entries = entries
	if c.err != nil {
		return nil, c.err
	}
	return c.outcome, nil
}

// lowLevelFixture 聚合低层工具测试的全部可断言面：注册表（工具调用入口）、
// fake node（线路层断言）、录制 Store（轨迹断言）与底层服务（Run 状态断言）。
type lowLevelFixture struct {
	reg   *Registry
	node  *lowLevelFakeNode
	store *recorder.Store
	svc   *orchestrator.ExploreService
}

// newLowLevelToolset 组装真实 ExploreService（fake node 传输 + 真实 recorder）
// 与完整工具注册表。
func newLowLevelToolset(t *testing.T, cryst orchestrator.Crystallizer) *lowLevelFixture {
	t.Helper()
	node := newLowLevelFakeNode()
	store := recorder.New().Traces()
	svc := orchestrator.NewExploreService(dialLowLevelFake(t, node), store, cryst)
	reg, err := NewToolset(Deps{Explore: svc})
	if err != nil {
		t.Fatalf("NewToolset: %v", err)
	}
	return &lowLevelFixture{reg: reg, node: node, store: store, svc: svc}
}

// runTracker 模拟 mcpserver 会话表的归属登记回调。
type runTracker struct {
	mu         sync.Mutex
	registered []string
	released   []string
}

func (r *runTracker) call(tool string, args map[string]any) *Call {
	return &Call{
		Tool: tool,
		Args: args,
		RegisterRun: func(runID string) {
			r.mu.Lock()
			defer r.mu.Unlock()
			r.registered = append(r.registered, runID)
		},
		ReleaseRun: func(runID string) {
			r.mu.Lock()
			defer r.mu.Unlock()
			r.released = append(r.released, runID)
		},
	}
}

// mustOpenSession 经工具面打开会话并返回 session 引用。
func mustOpenSession(t *testing.T, reg *Registry, tracker *runTracker) string {
	t.Helper()
	payload, err := reg.Dispatch(context.Background(),
		tracker.call("open_session", map[string]any{"domain": "ecom-x.example"}))
	if err != nil {
		t.Fatalf("open_session: %v", err)
	}
	res, ok := payload.(openSessionResult)
	if !ok {
		t.Fatalf("open_session payload 类型 = %T, want openSessionResult", payload)
	}
	if res.Session == "" {
		t.Fatal("open_session 未返回 session 引用")
	}
	return res.Session
}

// mustNavigateSession establishes the PageRef required by the semantic action
// safety gate. Observe alone yields a lease but does not create a page handle.
func mustNavigateSession(t *testing.T, reg *Registry, tracker *runTracker, session string) {
	t.Helper()
	if _, err := reg.Dispatch(context.Background(), tracker.call("act", map[string]any{
		"session": session, "action": "navigate", "url": "https://ecom-x.example/",
	})); err != nil {
		t.Fatalf("act(navigate): %v", err)
	}
}
