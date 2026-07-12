//go:build integration

// selfheal_hook_test.go 覆盖 self-heal-tiered 任务 5.2 的集成验收：
//   - 注入 SelfHealHook 后，on_fail=heal（定位器全 miss）分流进自愈协调器，
//     L1 束外恢复 → 回写 patch 版并发布 → 解释器按修复束重试成功，
//     全程 token_cost == 0 且 heal token == 0（I-4 L1-only scenario）；
//   - 未注入时保持 M1 退化语义：回放以失败中止、注册表零新版本。
//
// 驱动为 bufconn 上的真实 gRPC fake（同 e2e 手法，I-1：换 harness 即换
// 站点行为，解释器与自愈不感知驱动库）。
package integration

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"strings"
	"testing"

	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/test/bufconn"

	browsernode "github.com/WW-AI-Lab/Agent-RPA/api/proto"
	"github.com/WW-AI-Lab/Agent-RPA/drivers/fake"
	"github.com/WW-AI-Lab/Agent-RPA/internal/interpreter"
	"github.com/WW-AI-Lab/Agent-RPA/internal/registry"
	"github.com/WW-AI-Lab/Agent-RPA/internal/selfheal"
	"github.com/WW-AI-Lab/Agent-RPA/internal/sensing"
	"github.com/WW-AI-Lab/Agent-RPA/pkg/skillpkg"
)

// driftedSite 模拟"改 class/id"漂移：旧 css/xpath 定位器全 miss，
// 元素只能按 AX 语义（role=button name=confirm-v2）找到。
type driftedSite struct {
	*fake.Server
}

func (s *driftedSite) Resolve(ctx context.Context, req *browsernode.ResolveRequest) (*browsernode.ResolveResponse, error) {
	for _, cand := range req.GetLocator().GetCandidates() {
		if cand.GetModality() == browsernode.LocatorModality_LOCATOR_MODALITY_SEMANTIC &&
			strings.Contains(cand.GetValue(), "confirm-v2") {
			return &browsernode.ResolveResponse{Element: &browsernode.ElementRef{Id: 42}}, nil
		}
	}
	return &browsernode.ResolveResponse{}, nil
}

func dialDrifted(t *testing.T) browsernode.BrowserNodeClient {
	t.Helper()
	lis := bufconn.Listen(1 << 20)
	srv := grpc.NewServer()
	browsernode.RegisterBrowserNodeServer(srv, &driftedSite{Server: fake.NewServer()})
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
	return browsernode.NewBrowserNodeClient(conn)
}

// confirmSkillDoc 构造最小可回放技能包：单 click 节点，css+xpath 双定位器
// （漂移后全 miss），断言 on_fail=heal。
func confirmSkillDoc(t *testing.T) []byte {
	t.Helper()
	pkg := skillpkg.SkillPackage{
		Manifest: skillpkg.Manifest{
			SkillRef: "confirm-order@demo", Version: "1.0.0", Site: "demo.example",
			Name: "确认订单", Description: "点击确认按钮", WhenToUse: "确认页出现时",
			Status: skillpkg.StatusDraft,
		},
		IO: skillpkg.IO{Inputs: map[string]skillpkg.InputSpec{}, Secrets: []string{}, OutputSchema: map[string]any{}},
		ActionGraph: skillpkg.ActionGraph{
			Entry: "n1",
			Nodes: map[string]skillpkg.Node{
				"n1": {
					Type: skillpkg.NodeClick, Intent: "点击确认", Next: skillpkg.NextDone,
					TargetLocators: []skillpkg.Locator{
						{Kind: skillpkg.LocatorCSS, Value: "#confirm-old", Rank: 1},
						{Kind: skillpkg.LocatorXPath, Value: "//button[@id='confirm-old']", Rank: 0.7},
					},
					Assertions: []skillpkg.Assertion{
						{Kind: skillpkg.AssertElementAppears, Expr: "#done", OnFail: skillpkg.OnFailHeal},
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

// fusedFuser 是确定性 fake 融合原语：恒返回漂移后按钮的高置信候选。
// 真实 DeterministicFuser 的行为由 internal/sensing 单测与 5.3 接线测试
// 覆盖；本测试聚焦 hook 分流与回写闭环。
type fusedFuser struct{}

func (fusedFuser) Fuse(_ *sensing.TargetFeatures, _ *browsernode.MultimodalSnapshot) (*sensing.FusionResult, error) {
	return &sensing.FusionResult{Candidates: []sensing.ScoredCandidate{{
		Ref:        &browsernode.ElementRef{Id: 42},
		Role:       "button",
		Name:       "confirm-v2",
		Confidence: 0.92,
	}}}, nil
}

func TestHookInjectedHealRoutesIntoCoordinator(t *testing.T) {
	ctx := context.Background()
	client := dialDrifted(t)

	store, err := registry.OpenSQLite(":memory:")
	if err != nil {
		t.Fatalf("OpenSQLite: %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })

	doc := confirmSkillDoc(t)
	if _, err := store.RegisterVersion(ctx, doc); err != nil {
		t.Fatalf("注册基线版本: %v", err)
	}

	session := &browsernode.SessionHandle{Id: "sess-1"}
	c := selfheal.New("run-heal-1", selfheal.Deps{
		Fuser:    fusedFuser{},
		Verifier: selfheal.NewBrowserVerifier(client, session, nil),
		Plans:    selfheal.NewLocatorPlans(store),
		Registry: store,
	})

	ip := interpreter.NewInterpreter(nil,
		interpreter.WithSelfHealHook(selfheal.NewHook(c, "confirm-order@demo", "1.0.0")))
	res, err := ip.Run(ctx, interpreter.RunRequest{
		Doc:     doc,
		Client:  client,
		Session: session,
	})
	if err != nil {
		t.Fatalf("注入 hook 后回放应经自愈成功: %v", err)
	}

	// on_fail=heal 分流进协调器并修复：节点档案为 healed。
	if len(res.Journal) != 1 || res.Journal[0].Status != interpreter.NodeStatusHealed {
		t.Fatalf("journal = %+v，want n1 healed", res.Journal)
	}
	// I-4：L1-only 修复 token_cost == 0 且 heal token == 0，均可断言。
	if err := res.AssertZeroTokens(); err != nil {
		t.Fatal(err)
	}
	if c.HealTokens() != 0 {
		t.Fatalf("HealTokens() = %d，want 0（L1 零 Cognition）", c.HealTokens())
	}

	// 修复必回写：patch 版 1.0.1 已注册并以修复 Run 为凭据发布（design D7）。
	recs := c.Records()
	if len(recs) != 1 || recs[0].FixedBy != selfheal.LevelL1 {
		t.Fatalf("records = %+v，want L1 修复", recs)
	}
	if recs[0].NewVersion == "" {
		t.Fatal("修复成功应回写新版本")
	}
	ver, err := store.GetVersion(ctx, "confirm-order@demo", recs[0].NewVersion)
	if err != nil {
		t.Fatalf("查询回写版本: %v", err)
	}
	if ver.Status != skillpkg.StatusPublished {
		t.Fatalf("patch 版状态 = %s，want published（修复 Run 凭据快速发布）", ver.Status)
	}
	healed, err := skillpkg.Parse(ver.Document)
	if err != nil {
		t.Fatalf("解析回写文档: %v", err)
	}
	hist := healed.Provenance.HealHistory
	if len(hist) != 1 || hist[0].Level != string(selfheal.LevelL1) || hist[0].Step != "n1" {
		t.Fatalf("heal_history = %+v，want 一条 level:L1 step:n1", hist)
	}
}

func TestHookAbsentKeepsM1FailSemantics(t *testing.T) {
	ctx := context.Background()
	client := dialDrifted(t)

	store, err := registry.OpenSQLite(":memory:")
	if err != nil {
		t.Fatalf("OpenSQLite: %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })

	doc := confirmSkillDoc(t)
	if _, err := store.RegisterVersion(ctx, doc); err != nil {
		t.Fatalf("注册基线版本: %v", err)
	}

	// 未注入 hook：heal 退化 fail（M1 语义），不发生任何自愈尝试。
	ip := interpreter.NewInterpreter(nil)
	_, err = ip.Run(ctx, interpreter.RunRequest{
		Doc:     doc,
		Client:  client,
		Session: &browsernode.SessionHandle{Id: "sess-1"},
	})
	var ne *interpreter.NodeError
	if !errors.As(err, &ne) {
		t.Fatalf("err = %v，want *NodeError（回放失败中止）", err)
	}

	// 无自愈即无回写：注册表仍只有基线一个版本。
	versions, err := store.ListVersions(ctx, "confirm-order@demo")
	if err != nil {
		t.Fatalf("ListVersions: %v", err)
	}
	if len(versions) != 1 {
		t.Fatalf("版本数 = %d，want 1（未注入不产生回写）", len(versions))
	}
}
