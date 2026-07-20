// fakeclient_test.go 是全部解释器单测共享的 in-memory BrowserNodeClient
// fake（主 agent 定稿，切片测试只消费不修改结构；可注入行为按需扩展）。
// 直接实现生成的 client 接口而非起 bufconn：解释器单测关注"契约上收到了
// 什么请求"，接口层记录即可；线路层 I-5 断言由 orchestrator 侧已覆盖。
// 只依赖契约类型，不依赖任何驱动库（I-1）。
package interpreter

import (
	"context"
	"fmt"
	"sync"

	"google.golang.org/grpc"

	browsernode "github.com/WW-AI-Lab/Agent-RPA/api/proto"
)

// fakeClient 记录收到的请求并返回可注入的响应。
type fakeClient struct {
	mu    sync.Mutex
	calls []string

	navigateReqs []*browsernode.NavigateRequest
	resolveReqs  []*browsernode.ResolveRequest
	clickReqs    []*browsernode.HumanClickRequest
	typeReqs     []*browsernode.HumanTypeRequest
	scrollReqs   []*browsernode.HumanScrollRequest
	extractReqs  []*browsernode.ExtractRequest
	assertReqs   []*browsernode.AssertRequest
	fetchReqs    []*browsernode.FetchRequest

	// 可注入行为（nil 时用确定性缺省）。
	resolveFunc  func(req *browsernode.ResolveRequest) (*browsernode.ResolveResponse, error)
	assertFunc   func(req *browsernode.AssertRequest) (*browsernode.AssertResponse, error)
	extractFunc  func(req *browsernode.ExtractRequest) (*browsernode.ExtractResponse, error)
	snapshotFunc func(req *browsernode.SnapshotRequest) (*browsernode.SnapshotResponse, error)
	fetchFunc    func(req *browsernode.FetchRequest) (*browsernode.FetchResponse, error)
	navFunc      func(req *browsernode.NavigateRequest) (*browsernode.NavigateResponse, error)
	clickFunc    func(req *browsernode.HumanClickRequest) (*browsernode.HumanClickResponse, error)
	typeFunc     func(req *browsernode.HumanTypeRequest) (*browsernode.HumanTypeResponse, error)
	scrollFunc   func(req *browsernode.HumanScrollRequest) (*browsernode.HumanScrollResponse, error)
}

var _ browsernode.BrowserNodeClient = (*fakeClient)(nil)

func newFakeClient() *fakeClient { return &fakeClient{} }

func (f *fakeClient) record(name string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, name)
}

func (f *fakeClient) callNames() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := make([]string, len(f.calls))
	copy(out, f.calls)
	return out
}

func (f *fakeClient) Capabilities(ctx context.Context, in *browsernode.CapabilitiesRequest, opts ...grpc.CallOption) (*browsernode.CapabilitiesResponse, error) {
	f.record("Capabilities")
	return &browsernode.CapabilitiesResponse{Caps: &browsernode.Caps{JsExecution: true}}, nil
}

func (f *fakeClient) LaunchSession(ctx context.Context, in *browsernode.LaunchSessionRequest, opts ...grpc.CallOption) (*browsernode.LaunchSessionResponse, error) {
	f.record("LaunchSession")
	return &browsernode.LaunchSessionResponse{Session: &browsernode.SessionHandle{Id: "sess-1"}}, nil
}

func (f *fakeClient) Navigate(ctx context.Context, in *browsernode.NavigateRequest, opts ...grpc.CallOption) (*browsernode.NavigateResponse, error) {
	f.record("Navigate")
	f.mu.Lock()
	f.navigateReqs = append(f.navigateReqs, in)
	fn := f.navFunc
	f.mu.Unlock()
	if fn != nil {
		return fn(in)
	}
	return &browsernode.NavigateResponse{Page: &browsernode.PageRef{Id: "page-1"}}, nil
}

func (f *fakeClient) Snapshot(ctx context.Context, in *browsernode.SnapshotRequest, opts ...grpc.CallOption) (*browsernode.SnapshotResponse, error) {
	f.record("Snapshot")
	f.mu.Lock()
	fn := f.snapshotFunc
	f.mu.Unlock()
	if fn != nil {
		return fn(in)
	}
	return trustedSnapshot(1, 7, 42), nil
}

func (f *fakeClient) Resolve(ctx context.Context, in *browsernode.ResolveRequest, opts ...grpc.CallOption) (*browsernode.ResolveResponse, error) {
	f.record("Resolve")
	f.mu.Lock()
	f.resolveReqs = append(f.resolveReqs, in)
	fn := f.resolveFunc
	f.mu.Unlock()
	if fn != nil {
		return fn(in)
	}
	return &browsernode.ResolveResponse{Element: trustedElement(1)}, nil
}

func (f *fakeClient) HumanClick(ctx context.Context, in *browsernode.HumanClickRequest, opts ...grpc.CallOption) (*browsernode.HumanClickResponse, error) {
	f.record("HumanClick")
	f.mu.Lock()
	f.clickReqs = append(f.clickReqs, in)
	fn := f.clickFunc
	f.mu.Unlock()
	if fn != nil {
		return fn(in)
	}
	return &browsernode.HumanClickResponse{Outcome: successfulOutcome(in.GetIntent())}, nil
}

func (f *fakeClient) HumanType(ctx context.Context, in *browsernode.HumanTypeRequest, opts ...grpc.CallOption) (*browsernode.HumanTypeResponse, error) {
	f.record("HumanType")
	f.mu.Lock()
	f.typeReqs = append(f.typeReqs, in)
	fn := f.typeFunc
	f.mu.Unlock()
	if fn != nil {
		return fn(in)
	}
	return &browsernode.HumanTypeResponse{Outcome: successfulOutcome(in.GetIntent())}, nil
}

func (f *fakeClient) HumanScroll(ctx context.Context, in *browsernode.HumanScrollRequest, opts ...grpc.CallOption) (*browsernode.HumanScrollResponse, error) {
	f.record("HumanScroll")
	f.mu.Lock()
	f.scrollReqs = append(f.scrollReqs, in)
	fn := f.scrollFunc
	f.mu.Unlock()
	if fn != nil {
		return fn(in)
	}
	return &browsernode.HumanScrollResponse{Outcome: successfulOutcome(in.GetIntent())}, nil
}

func (f *fakeClient) Extract(ctx context.Context, in *browsernode.ExtractRequest, opts ...grpc.CallOption) (*browsernode.ExtractResponse, error) {
	f.record("Extract")
	f.mu.Lock()
	f.extractReqs = append(f.extractReqs, in)
	fn := f.extractFunc
	f.mu.Unlock()
	if fn != nil {
		return fn(in)
	}
	return &browsernode.ExtractResponse{Data: &browsernode.StructuredData{Json: "{}"}}, nil
}

func (f *fakeClient) Fetch(ctx context.Context, in *browsernode.FetchRequest, opts ...grpc.CallOption) (*browsernode.FetchResponse, error) {
	f.record("Fetch")
	f.mu.Lock()
	f.fetchReqs = append(f.fetchReqs, in)
	fn := f.fetchFunc
	f.mu.Unlock()
	if fn != nil {
		return fn(in)
	}
	return &browsernode.FetchResponse{Status: 200}, nil
}

func (f *fakeClient) Assert(ctx context.Context, in *browsernode.AssertRequest, opts ...grpc.CallOption) (*browsernode.AssertResponse, error) {
	f.record("Assert")
	f.mu.Lock()
	f.assertReqs = append(f.assertReqs, in)
	fn := f.assertFunc
	f.mu.Unlock()
	if fn != nil {
		return fn(in)
	}
	return &browsernode.AssertResponse{Ok: true}, nil
}

func (f *fakeClient) SaveState(ctx context.Context, in *browsernode.SaveStateRequest, opts ...grpc.CallOption) (*browsernode.SaveStateResponse, error) {
	f.record("SaveState")
	return &browsernode.SaveStateResponse{StatePath: "state://sess-1"}, nil
}

func (f *fakeClient) CloseSession(ctx context.Context, in *browsernode.CloseSessionRequest, opts ...grpc.CallOption) (*browsernode.CloseSessionResponse, error) {
	f.record("CloseSession")
	return &browsernode.CloseSessionResponse{}, nil
}

func (f *fakeClient) SelfCheck(ctx context.Context, in *browsernode.SelfCheckRequest, opts ...grpc.CallOption) (*browsernode.SelfCheckResponse, error) {
	f.record("SelfCheck")
	return &browsernode.SelfCheckResponse{Report: &browsernode.CoherenceReport{Coherent: true, GeoConsistent: true}}, nil
}

// ---- 共享测试构造器 ----

// testSession/testPage 是测试统一的会话/页面句柄。
func testSession() *browsernode.SessionHandle { return &browsernode.SessionHandle{Id: "sess-1"} }
func testPage() *browsernode.PageRef          { return &browsernode.PageRef{Id: "page-1"} }

// resolveByValue 构造"按定位表达命中/miss"的 Resolve 注入：hits 把定位
// value 映射到元素 id；未命中的 value 返回错误（模拟 miss）。
func resolveByValue(hits map[string]int64) func(req *browsernode.ResolveRequest) (*browsernode.ResolveResponse, error) {
	return func(req *browsernode.ResolveRequest) (*browsernode.ResolveResponse, error) {
		for _, c := range req.GetLocator().GetCandidates() {
			if id, ok := hits[c.GetValue()]; ok {
				return &browsernode.ResolveResponse{Element: trustedElement(id)}, nil
			}
		}
		return nil, fmt.Errorf("fake: no element matches locator bundle")
	}
}

func trustedElement(id int64) *browsernode.ElementRef {
	return &browsernode.ElementRef{Id: id, SnapshotId: "snapshot-test", Epoch: 1,
		SourceChannels: []browsernode.SnapshotChannel{browsernode.SnapshotChannel_SNAPSHOT_CHANNEL_AX_TREE}}
}

func trustedSnapshot(ids ...int64) *browsernode.SnapshotResponse {
	truth, falsity := true, false
	nodes := make([]*browsernode.AxNode, 0, len(ids))
	for _, id := range ids {
		nodes = append(nodes, &browsernode.AxNode{
			Ref: trustedElement(id), SnapshotId: "snapshot-test", Epoch: 1,
			Box:     &browsernode.BoundingBox{X: 1, Y: 1, Width: 20, Height: 10},
			Visible: &truth, Occluded: &falsity, InViewport: &truth,
			Disabled: &falsity, Actionable: &truth,
			CandidateSafety: browsernode.CandidateSafety_CANDIDATE_SAFETY_SAFE,
		})
	}
	return &browsernode.SnapshotResponse{Snapshot: &browsernode.MultimodalSnapshot{
		AxTree: nodes,
		PageState: &browsernode.PageState{Status: browsernode.PageStateStatus_PAGE_STATE_STATUS_READY,
			SnapshotId: "snapshot-test", Epoch: 1},
	}}
}

func successfulOutcome(intent *browsernode.ActionIntent) *browsernode.ActionOutcome {
	out := &browsernode.ActionOutcome{
		ActionId: intent.GetActionId(), ExpectedEpoch: intent.GetExpectedEpoch(), ObservedEpoch: intent.GetExpectedEpoch(),
		TerminalState:      browsernode.ActionTerminalState_ACTION_TERMINAL_STATE_STABLE,
		SideEffectState:    browsernode.SideEffectState_SIDE_EFFECT_STATE_COMPLETE,
		NavigationState:    browsernode.ActionNavigationState_ACTION_NAVIGATION_STATE_NOT_STARTED,
		StabilityState:     browsernode.ActionStabilityState_ACTION_STABILITY_STATE_STABLE,
		PostconditionState: browsernode.ActionPostconditionState_ACTION_POSTCONDITION_STATE_NOT_REQUESTED,
		InputEventCount:    1,
	}
	if intent.GetPostcondition() != nil {
		out.TerminalState = browsernode.ActionTerminalState_ACTION_TERMINAL_STATE_STABLE
		out.PostconditionState = browsernode.ActionPostconditionState_ACTION_POSTCONDITION_STATE_PENDING
	}
	return out
}

// fakeVault 是测试用 VaultResolver：固定映射，未知引用报错。
type fakeVault map[string]string

func (v fakeVault) Resolve(_ context.Context, ref string) (string, error) {
	s, ok := v[ref]
	if !ok {
		return "", fmt.Errorf("fake vault: %s 不存在", ref)
	}
	return s, nil
}
