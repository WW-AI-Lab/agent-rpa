// exploretest_test.go 为低层工具测试（session_tools_test.go / primitives_test.go）
// 提供共享 fake：bufconn 起真实 gRPC BrowserNode（参考 internal/orchestrator/
// fakenode_test.go 与 drivers/fake/harness.go 的接线模式——测试文件不可跨包
// import，此处自建等价 fake），组装真实 *orchestrator.ExploreService 注入 Deps。
// 走真实 protobuf 序列化路径：I-5 断言（HumanType 收到 secret_ref oneof 而非
// 明文）要在线路层捕获。
package agenttools

import (
	"context"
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

	mu        sync.Mutex
	calls     []string
	typeReqs  []*browsernode.HumanTypeRequest
	clickReqs []*browsernode.HumanClickRequest
	closeReqs []*browsernode.CloseSessionRequest

	extractJSON string
}

func newLowLevelFakeNode() *lowLevelFakeNode {
	return &lowLevelFakeNode{extractJSON: `{"title":"机械键盘","price":"299"}`}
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
	dom := "<main><form>搜索表单</form></main>"
	return &browsernode.SnapshotResponse{
		Snapshot: &browsernode.MultimodalSnapshot{
			AxTree: []*browsernode.AxNode{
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
			Screenshot: &browsernode.Screenshot{
				Data:             []byte{0x89, 0x50, 0x4E, 0x47},
				MimeType:         "image/png",
				DevicePixelRatio: 2.0,
			},
			DomSummary: &dom,
		},
	}, nil
}

func (f *lowLevelFakeNode) HumanClick(ctx context.Context, req *browsernode.HumanClickRequest) (*browsernode.HumanClickResponse, error) {
	f.record("HumanClick")
	f.mu.Lock()
	f.clickReqs = append(f.clickReqs, req)
	f.mu.Unlock()
	return &browsernode.HumanClickResponse{}, nil
}

func (f *lowLevelFakeNode) HumanType(ctx context.Context, req *browsernode.HumanTypeRequest) (*browsernode.HumanTypeResponse, error) {
	f.record("HumanType")
	f.mu.Lock()
	f.typeReqs = append(f.typeReqs, req)
	f.mu.Unlock()
	return &browsernode.HumanTypeResponse{}, nil
}

func (f *lowLevelFakeNode) HumanScroll(ctx context.Context, req *browsernode.HumanScrollRequest) (*browsernode.HumanScrollResponse, error) {
	f.record("HumanScroll")
	return &browsernode.HumanScrollResponse{}, nil
}

func (f *lowLevelFakeNode) Extract(ctx context.Context, req *browsernode.ExtractRequest) (*browsernode.ExtractResponse, error) {
	f.record("Extract")
	f.mu.Lock()
	json := f.extractJSON
	f.mu.Unlock()
	return &browsernode.ExtractResponse{Data: &browsernode.StructuredData{Json: json}}, nil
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
