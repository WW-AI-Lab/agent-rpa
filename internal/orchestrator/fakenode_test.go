// fakenode_test.go 提供测试内可记录请求的 fake BrowserNode（参考
// drivers/fake/harness.go 的 bufconn 模式）。特意走真实 gRPC 序列化路径：
// I-5 断言（HumanType 收到的是 secret_ref oneof 而非明文）要在线路层捕获。
package orchestrator

import (
	"context"
	"net"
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
	extractReqs  []*browsernode.ExtractRequest
	assertReqs   []*browsernode.AssertRequest
	closeReqs    []*browsernode.CloseSessionRequest

	// 可控响应：domSummary=nil 模拟 DOM 通道缺席（降级场景）。
	axNodes     []*browsernode.AxNode
	domSummary  *string
	extractJSON string
	assertOK    bool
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
	return &browsernode.SnapshotResponse{
		Snapshot: &browsernode.MultimodalSnapshot{
			AxTree: f.axNodes,
			Screenshot: &browsernode.Screenshot{
				Data:             []byte{0x89, 0x50, 0x4E, 0x47},
				MimeType:         "image/png",
				DevicePixelRatio: 2.0,
			},
			DomSummary: f.domSummary,
		},
	}, nil
}

func (f *fakeNode) HumanClick(ctx context.Context, req *browsernode.HumanClickRequest) (*browsernode.HumanClickResponse, error) {
	f.record("HumanClick")
	f.mu.Lock()
	f.clickReqs = append(f.clickReqs, req)
	f.mu.Unlock()
	return &browsernode.HumanClickResponse{}, nil
}

func (f *fakeNode) HumanType(ctx context.Context, req *browsernode.HumanTypeRequest) (*browsernode.HumanTypeResponse, error) {
	f.record("HumanType")
	f.mu.Lock()
	f.typeReqs = append(f.typeReqs, req)
	f.mu.Unlock()
	return &browsernode.HumanTypeResponse{}, nil
}

func (f *fakeNode) HumanScroll(ctx context.Context, req *browsernode.HumanScrollRequest) (*browsernode.HumanScrollResponse, error) {
	f.record("HumanScroll")
	f.mu.Lock()
	f.scrollReqs = append(f.scrollReqs, req)
	f.mu.Unlock()
	return &browsernode.HumanScrollResponse{}, nil
}

func (f *fakeNode) Extract(ctx context.Context, req *browsernode.ExtractRequest) (*browsernode.ExtractResponse, error) {
	f.record("Extract")
	f.mu.Lock()
	f.extractReqs = append(f.extractReqs, req)
	json := f.extractJSON
	f.mu.Unlock()
	return &browsernode.ExtractResponse{Data: &browsernode.StructuredData{Json: json}}, nil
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
	return res.RunID
}
