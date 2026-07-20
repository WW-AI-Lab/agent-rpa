// fakeclient_test.go 是 behavior 包单测共享的 in-memory BrowserNodeClient fake
// （只依赖契约类型、不依赖任何驱动库，守 I-1）：记录收到的拟人原语请求与其
// BehaviorParams，供断言"只走契约原语 + 参数只含采样约束 + secret 走 oneof"。
package behavior

import (
	"context"
	"sync"

	"google.golang.org/grpc"

	browsernode "github.com/WW-AI-Lab/Agent-RPA/api/proto"
)

type fakeClient struct {
	mu    sync.Mutex
	calls []string

	clickReqs  []*browsernode.HumanClickRequest
	typeReqs   []*browsernode.HumanTypeRequest
	scrollReqs []*browsernode.HumanScrollRequest
}

var _ browsernode.BrowserNodeClient = (*fakeClient)(nil)

func newFakeClient() *fakeClient { return &fakeClient{} }

func (f *fakeClient) callNames() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := make([]string, len(f.calls))
	copy(out, f.calls)
	return out
}

func (f *fakeClient) record(name string) {
	f.mu.Lock()
	f.calls = append(f.calls, name)
	f.mu.Unlock()
}

func (f *fakeClient) HumanClick(ctx context.Context, in *browsernode.HumanClickRequest, opts ...grpc.CallOption) (*browsernode.HumanClickResponse, error) {
	f.record("HumanClick")
	f.mu.Lock()
	f.clickReqs = append(f.clickReqs, in)
	f.mu.Unlock()
	return &browsernode.HumanClickResponse{Outcome: behaviorStableOutcome(in.GetIntent())}, nil
}

func (f *fakeClient) HumanType(ctx context.Context, in *browsernode.HumanTypeRequest, opts ...grpc.CallOption) (*browsernode.HumanTypeResponse, error) {
	f.record("HumanType")
	f.mu.Lock()
	f.typeReqs = append(f.typeReqs, in)
	f.mu.Unlock()
	return &browsernode.HumanTypeResponse{Outcome: behaviorStableOutcome(in.GetIntent())}, nil
}

func (f *fakeClient) HumanScroll(ctx context.Context, in *browsernode.HumanScrollRequest, opts ...grpc.CallOption) (*browsernode.HumanScrollResponse, error) {
	f.record("HumanScroll")
	f.mu.Lock()
	f.scrollReqs = append(f.scrollReqs, in)
	f.mu.Unlock()
	return &browsernode.HumanScrollResponse{Outcome: behaviorStableOutcome(in.GetIntent())}, nil
}

// 以下方法在行为合成路径不应被调用；实现以满足接口。
func (f *fakeClient) Capabilities(ctx context.Context, in *browsernode.CapabilitiesRequest, opts ...grpc.CallOption) (*browsernode.CapabilitiesResponse, error) {
	f.record("Capabilities")
	return &browsernode.CapabilitiesResponse{Caps: &browsernode.Caps{}}, nil
}

func (f *fakeClient) LaunchSession(ctx context.Context, in *browsernode.LaunchSessionRequest, opts ...grpc.CallOption) (*browsernode.LaunchSessionResponse, error) {
	f.record("LaunchSession")
	return &browsernode.LaunchSessionResponse{Session: &browsernode.SessionHandle{Id: "sess-1"}}, nil
}

func (f *fakeClient) Navigate(ctx context.Context, in *browsernode.NavigateRequest, opts ...grpc.CallOption) (*browsernode.NavigateResponse, error) {
	f.record("Navigate")
	return &browsernode.NavigateResponse{}, nil
}

func (f *fakeClient) Snapshot(ctx context.Context, in *browsernode.SnapshotRequest, opts ...grpc.CallOption) (*browsernode.SnapshotResponse, error) {
	f.record("Snapshot")
	return &browsernode.SnapshotResponse{}, nil
}

func (f *fakeClient) Resolve(ctx context.Context, in *browsernode.ResolveRequest, opts ...grpc.CallOption) (*browsernode.ResolveResponse, error) {
	f.record("Resolve")
	return &browsernode.ResolveResponse{Element: &browsernode.ElementRef{Id: 1}}, nil
}

func (f *fakeClient) Extract(ctx context.Context, in *browsernode.ExtractRequest, opts ...grpc.CallOption) (*browsernode.ExtractResponse, error) {
	f.record("Extract")
	return &browsernode.ExtractResponse{}, nil
}

func (f *fakeClient) Fetch(ctx context.Context, in *browsernode.FetchRequest, opts ...grpc.CallOption) (*browsernode.FetchResponse, error) {
	f.record("Fetch")
	return &browsernode.FetchResponse{}, nil
}

func (f *fakeClient) Assert(ctx context.Context, in *browsernode.AssertRequest, opts ...grpc.CallOption) (*browsernode.AssertResponse, error) {
	f.record("Assert")
	return &browsernode.AssertResponse{Ok: true}, nil
}

func (f *fakeClient) SaveState(ctx context.Context, in *browsernode.SaveStateRequest, opts ...grpc.CallOption) (*browsernode.SaveStateResponse, error) {
	f.record("SaveState")
	return &browsernode.SaveStateResponse{}, nil
}

func (f *fakeClient) CloseSession(ctx context.Context, in *browsernode.CloseSessionRequest, opts ...grpc.CallOption) (*browsernode.CloseSessionResponse, error) {
	f.record("CloseSession")
	return &browsernode.CloseSessionResponse{}, nil
}

func (f *fakeClient) SelfCheck(ctx context.Context, in *browsernode.SelfCheckRequest, opts ...grpc.CallOption) (*browsernode.SelfCheckResponse, error) {
	f.record("SelfCheck")
	return &browsernode.SelfCheckResponse{}, nil
}

func testSession() *browsernode.SessionHandle { return &browsernode.SessionHandle{Id: "sess-1"} }
func testPage() *browsernode.PageRef          { return &browsernode.PageRef{Id: "page-1"} }
func testElement() *browsernode.ElementRef    { return &browsernode.ElementRef{Id: 7} }

func behaviorStableOutcome(intent *browsernode.ActionIntent) *browsernode.ActionOutcome {
	return &browsernode.ActionOutcome{
		ActionId:           intent.GetActionId(),
		TerminalState:      browsernode.ActionTerminalState_ACTION_TERMINAL_STATE_STABLE,
		SideEffectState:    browsernode.SideEffectState_SIDE_EFFECT_STATE_COMPLETE,
		StabilityState:     browsernode.ActionStabilityState_ACTION_STABILITY_STATE_STABLE,
		PostconditionState: browsernode.ActionPostconditionState_ACTION_POSTCONDITION_STATE_NOT_REQUESTED,
	}
}
