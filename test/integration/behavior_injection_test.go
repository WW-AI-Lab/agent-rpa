//go:build integration

// behavior_injection_test.go 覆盖 behavior-synthesis 任务 5.2 的装配层注入验收：
//   - 经 behavior.NewInterpreter(identity, ...) 构造解释器回放时，交互节点经
//     internal/behavior 合成器执行——发往契约的 BehaviorParams 携带该合成器的
//     签名字段（hand + scroll_style，由身份派生），且时序随机不改控制流/断言；
//   - 未注入（interpreter.NewInterpreter(nil)）时回落 M1 placeholderSynthesizer
//     语义——占位只设 tremor/wpm，不设 hand/scroll_style，回放不因本能力缺席而失败。
//
// 驱动为 bufconn 上的真实 gRPC fake（同 e2e 手法，I-1：解释器与合成器不感知驱动库），
// recordingSite 记录每次拟人原语收到的 BehaviorParams 以判定"经哪套合成器"。
package integration

import (
	"context"
	"encoding/json"
	"net"
	"sync"
	"testing"

	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/test/bufconn"

	browsernode "github.com/WW-AI-Lab/Agent-RPA/api/proto"
	"github.com/WW-AI-Lab/Agent-RPA/drivers/fake"
	"github.com/WW-AI-Lab/Agent-RPA/internal/behavior"
	"github.com/WW-AI-Lab/Agent-RPA/internal/interpreter"
	"github.com/WW-AI-Lab/Agent-RPA/pkg/skillpkg"
)

// recordingSite 记录拟人原语收到的 BehaviorParams。
type recordingSite struct {
	*fake.Server
	mu     sync.Mutex
	params []*browsernode.BehaviorParams
}

func (s *recordingSite) HumanClick(ctx context.Context, req *browsernode.HumanClickRequest) (*browsernode.HumanClickResponse, error) {
	s.mu.Lock()
	s.params = append(s.params, req.GetBehavior())
	s.mu.Unlock()
	return &browsernode.HumanClickResponse{}, nil
}

func (s *recordingSite) snapshotParams() []*browsernode.BehaviorParams {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]*browsernode.BehaviorParams, len(s.params))
	copy(out, s.params)
	return out
}

func dialRecording(t *testing.T) (browsernode.BrowserNodeClient, *recordingSite) {
	t.Helper()
	site := &recordingSite{Server: fake.NewServer()}
	lis := bufconn.Listen(1 << 20)
	srv := grpc.NewServer()
	browsernode.RegisterBrowserNodeServer(srv, site)
	go func() { _ = srv.Serve(lis) }()
	conn, err := grpc.NewClient(
		"passthrough:///bufconn",
		grpc.WithContextDialer(func(ctx context.Context, _ string) (net.Conn, error) {
			return lis.DialContext(ctx)
		}),
		grpc.WithTransportCredentials(insecure.NewCredentials()),
	)
	if err != nil {
		t.Fatalf("dial bufconn: %v", err)
	}
	t.Cleanup(func() {
		_ = conn.Close()
		srv.GracefulStop()
		_ = lis.Close()
	})
	return browsernode.NewBrowserNodeClient(conn), site
}

// clickSkillDoc 是最小可回放技能包：单 click 节点，断言 element_appears（fake
// 恒 Ok），无需自愈。
func clickSkillDoc(t *testing.T) []byte {
	t.Helper()
	pkg := skillpkg.SkillPackage{
		Manifest: skillpkg.Manifest{
			SkillRef: "click-demo@demo", Version: "1.0.0", Site: "demo.example",
			Name: "点击", Description: "点击按钮", WhenToUse: "按钮出现时",
			Status: skillpkg.StatusDraft,
		},
		IO: skillpkg.IO{Inputs: map[string]skillpkg.InputSpec{}, Secrets: []string{}, OutputSchema: map[string]any{}},
		ActionGraph: skillpkg.ActionGraph{
			Entry: "n1",
			Nodes: map[string]skillpkg.Node{
				"n1": {
					Type: skillpkg.NodeClick, Intent: "点击", Next: skillpkg.NextDone,
					TargetLocators: []skillpkg.Locator{
						{Kind: skillpkg.LocatorCSS, Value: "#go", Rank: 1},
						{Kind: skillpkg.LocatorXPath, Value: "//button[@id='go']", Rank: 0.7},
					},
					Assertions: []skillpkg.Assertion{
						{Kind: skillpkg.AssertElementAppears, Expr: "#go", OnFail: skillpkg.OnFailSkip},
					},
				},
			},
		},
		Provenance: skillpkg.Provenance{ExploredBy: skillpkg.ExploredBy{Model: "fable-5", At: "2026-07-11T00:00:00Z"}},
	}
	doc, err := json.Marshal(pkg)
	if err != nil {
		t.Fatalf("marshal skill doc: %v", err)
	}
	return doc
}

func TestBehaviorInjectedIsProductionSynthesizer(t *testing.T) {
	ctx := context.Background()
	client, site := dialRecording(t)
	doc := clickSkillDoc(t)

	id := behavior.Identity{Profile: "mac-m4-chrome-stable", Seed: "identity-A"}
	ip := behavior.NewInterpreter(id, nil)
	res, err := ip.Run(ctx, interpreter.RunRequest{
		Doc:     doc,
		Client:  client,
		Session: &browsernode.SessionHandle{Id: "sess-1"},
	})
	if err != nil {
		t.Fatalf("注入 behavior 合成器回放失败: %v", err)
	}
	if err := res.AssertZeroTokens(); err != nil {
		t.Fatal(err)
	}

	ps := site.snapshotParams()
	if len(ps) != 1 {
		t.Fatalf("HumanClick 收到 %d 组 BehaviorParams, want 1", len(ps))
	}
	b := ps[0]
	// behavior 合成器签名：设置了 hand 与 scroll_style（由身份派生），占位不设。
	if b.Hand == nil || b.ScrollStyle == nil {
		t.Fatalf("注入路径的 BehaviorParams 缺 hand/scroll_style: %+v（未经 internal/behavior 合成）", b)
	}
	if b.Tremor == nil || b.Wpm == nil {
		t.Fatalf("BehaviorParams 缺 tremor/wpm: %+v", b)
	}
	// hand/scroll_style 与身份派生一致（同身份稳定）。
	want := behavior.Identity{Profile: id.Profile, Seed: id.Seed}
	prof := behavior.New(want).Profile()
	if b.GetHand() != prof.Hand || b.GetScrollStyle() != prof.ScrollStyle {
		t.Fatalf("采样约束 hand/scroll_style=(%q,%q) 与身份派生 (%q,%q) 不一致",
			b.GetHand(), b.GetScrollStyle(), prof.Hand, prof.ScrollStyle)
	}
}

func TestNilSynthKeepsM1PlaceholderSemantics(t *testing.T) {
	ctx := context.Background()
	client, site := dialRecording(t)
	doc := clickSkillDoc(t)

	// 未注入本能力：回落 M1 占位（NewInterpreter(nil)）。
	ip := interpreter.NewInterpreter(nil)
	res, err := ip.Run(ctx, interpreter.RunRequest{
		Doc:     doc,
		Client:  client,
		Session: &browsernode.SessionHandle{Id: "sess-1"},
	})
	if err != nil {
		t.Fatalf("未注入时回放不应失败（M1 占位语义）: %v", err)
	}
	if err := res.AssertZeroTokens(); err != nil {
		t.Fatal(err)
	}

	ps := site.snapshotParams()
	if len(ps) != 1 {
		t.Fatalf("HumanClick 收到 %d 组 BehaviorParams, want 1", len(ps))
	}
	b := ps[0]
	// M1 placeholderSynthesizer 只设 tremor/wpm，不设 hand/scroll_style。
	if b.Hand != nil || b.ScrollStyle != nil {
		t.Fatalf("占位路径不应设置 hand/scroll_style: %+v", b)
	}
	if b.Tremor == nil || b.Wpm == nil {
		t.Fatalf("占位路径应设 tremor/wpm: %+v", b)
	}
}
