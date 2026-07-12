// Package e2e 是里程碑验收测试（AGENTS.md 测试策略）。本文件覆盖
// replay-interpreter-zero-token 任务 6.6（对齐蓝图 SC1/SC2）：
//
//	探索（花 Token 的部分在外部 Agent 侧，这里由测试脚本扮演）→ 结晶产出
//	draft → 影子回放门禁（0 Token 确定性回放）→ draft→trialing→published。
//
// 全链只依赖 BrowserNode gRPC 契约（bufconn 起真实序列化路径，I-1）与
// skill-package validator；断言全过且 token_cost==0（I-4）。
// 同时覆盖任务 6.7 的回滚前提：门禁除经 skill-registry 状态机迁移状态外，
// 不改写已存技能文档、无自有持久化副作用。
package e2e

import (
	"bytes"
	"context"
	"net"
	"testing"

	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/test/bufconn"

	browsernode "github.com/WW-AI-Lab/Agent-RPA/api/proto"
	"github.com/WW-AI-Lab/Agent-RPA/drivers/fake"
	"github.com/WW-AI-Lab/Agent-RPA/internal/crystallizer"
	"github.com/WW-AI-Lab/Agent-RPA/internal/interpreter"
	"github.com/WW-AI-Lab/Agent-RPA/internal/interpreter/shadow"
	"github.com/WW-AI-Lab/Agent-RPA/internal/orchestrator"
	"github.com/WW-AI-Lab/Agent-RPA/internal/recorder"
	"github.com/WW-AI-Lab/Agent-RPA/internal/registry"
	"github.com/WW-AI-Lab/Agent-RPA/pkg/skillpkg"
)

// siteNode 在 fake 驱动基线上叠加"站点行为"：Extract 返回确定性商品数据
// （基线返回 "{}"，会让 extract 的 nonempty 断言在回放期诚实失败——e2e 需要
// 一个"探索成功且确定性可复现"的站点）。其余 13 个方法沿用契约基线。
type siteNode struct {
	*fake.Server
}

func (s *siteNode) Extract(ctx context.Context, req *browsernode.ExtractRequest) (*browsernode.ExtractResponse, error) {
	return &browsernode.ExtractResponse{
		Data: &browsernode.StructuredData{Json: `{"title":"机械键盘 K870"}`},
	}, nil
}

// dialSiteNode 以 bufconn 起真实 gRPC server：请求经真实 protobuf 序列化
// 路径，I-5 的 secret_ref 边界在线路层生效。
func dialSiteNode(t *testing.T) browsernode.BrowserNodeClient {
	t.Helper()
	lis := bufconn.Listen(1 << 20)
	srv := grpc.NewServer()
	browsernode.RegisterBrowserNodeServer(srv, &siteNode{Server: fake.NewServer()})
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

// registryCrystallizer 是结晶产物 → 注册表唯一写入口的装配胶水
// （与 cmd/praxisd 装配同形，测试内重定义避免为胶水开公共 API）。
type registryCrystallizer struct {
	pipeline *crystallizer.Pipeline
	store    registry.Registry
}

func (d *registryCrystallizer) Crystallize(ctx context.Context, meta recorder.TraceMeta, entries []recorder.Entry) (*orchestrator.CrystallizeOutcome, error) {
	res, err := d.pipeline.Crystallize(ctx, meta, entries)
	if err != nil {
		return nil, err
	}
	if _, err := d.store.RegisterVersion(ctx, res.Doc); err != nil {
		return nil, err
	}
	return &orchestrator.CrystallizeOutcome{SkillRef: res.SkillRef, Version: res.Version, Doc: res.Doc}, nil
}

// TestExploreCrystallizeShadowReplayPublishes 是 M1 垂直切片验收：
// draft 经影子回放门禁迁移 published，断言全过且 token_cost==0。
func TestExploreCrystallizeShadowReplayPublishes(t *testing.T) {
	ctx := context.Background()
	client := dialSiteNode(t)

	regStore, err := registry.OpenSQLite(":memory:")
	if err != nil {
		t.Fatalf("打开内存注册表失败: %v", err)
	}
	t.Cleanup(func() { _ = regStore.Close() })

	svc := orchestrator.NewExploreService(
		func(ctx context.Context) (browsernode.BrowserNodeClient, func() error, error) {
			return client, func() error { return nil }, nil
		},
		recorder.NewStore(),
		&registryCrystallizer{pipeline: crystallizer.New(crystallizer.Options{}), store: regStore},
	)

	// ---- 探索期（SC1 前半）：外部 Agent 的决策由测试脚本扮演（I-6）----
	exploredKeyword := "机械键盘"
	created, err := svc.CreateRun(ctx, orchestrator.CreateRunRequest{
		Intent:          "在示例站搜索商品并抽取标题",
		Site:            "example.com",
		IntentParams:    map[string]string{"keyword": exploredKeyword},
		ExploredByModel: "fable-5",
	})
	if err != nil {
		t.Fatalf("CreateRun: %v", err)
	}
	obs, err := svc.Observe(ctx, created.RunID)
	if err != nil {
		t.Fatalf("Observe: %v", err)
	}
	targetRef := obs.AxTree[0].Ref

	acts := []orchestrator.ActRequest{
		{StepID: "open", Action: recorder.ActionNavigate, Intent: "打开搜索页", URL: "https://example.com/search"},
		{StepID: "query", Action: recorder.ActionTypeText, Intent: "输入搜索关键词", TargetRef: targetRef, Text: exploredKeyword},
		{StepID: "submit", Action: recorder.ActionClick, Intent: "提交搜索", TargetRef: targetRef,
			LocatorHints: []recorder.LocatorCandidate{{Kind: skillpkg.LocatorCSS, Value: "#submit"}}},
	}
	for _, req := range acts {
		if _, err := svc.Act(ctx, created.RunID, req); err != nil {
			t.Fatalf("Act %s: %v", req.StepID, err)
		}
	}
	if _, err := svc.Extract(ctx, created.RunID, orchestrator.ExtractCallRequest{
		StepID: "harvest",
		Intent: "抽取结果标题",
		Schema: map[string]skillpkg.ExtractField{
			"title": {Locator: skillpkg.LocatorRef{Kind: skillpkg.LocatorCSS, Value: ".title"}, Type: "string"},
		},
	}); err != nil {
		t.Fatalf("Extract: %v", err)
	}

	// ---- 结晶（SC1 后半）：draft 入库 ----
	outcome, err := svc.Complete(ctx, created.RunID)
	if err != nil {
		t.Fatalf("Complete: %v", err)
	}
	draftBefore, err := regStore.GetVersion(ctx, outcome.SkillRef, outcome.Version)
	if err != nil {
		t.Fatalf("draft 查询失败: %v", err)
	}
	if draftBefore.Status != skillpkg.StatusDraft {
		t.Fatalf("入库状态 = %s, want draft", draftBefore.Status)
	}

	// ---- 影子回放门禁（SC2）：0 Token 确定性回放 → published ----
	launched, err := client.LaunchSession(ctx, &browsernode.LaunchSessionRequest{
		Identity: &browsernode.IdentitySpec{Profile: "mac-m4-chrome-stable", Seed: "identity-A"},
		Tier:     browsernode.Tier_TIER_T2,
	})
	if err != nil {
		t.Fatalf("LaunchSession: %v", err)
	}
	t.Cleanup(func() {
		_, _ = client.CloseSession(ctx, &browsernode.CloseSessionRequest{Session: launched.GetSession()})
	})

	gate := shadow.NewGate(interpreter.NewInterpreter(nil), regStore)
	report, err := gate.Run(ctx, shadow.Request{
		SkillRef: outcome.SkillRef,
		Version:  outcome.Version,
		// 探索期输入：意图参数在结晶期被提升为 ${inputs.keyword}，
		// 门禁用探索期记录的原始值回放（spec：而非要求新输入）。
		ExploredInputs: map[string]any{"keyword": exploredKeyword},
		Client:         client,
		Session:        launched.GetSession(),
	})
	if err != nil {
		t.Fatalf("影子回放门禁流程失败: %v", err)
	}
	if !report.Published {
		t.Fatalf("门禁应发布，失败报告: %+v", report)
	}
	if report.TokenCost != 0 || report.TokenViolation {
		t.Fatalf("影子回放 token_cost = %d, want 0（I-4）", report.TokenCost)
	}
	for _, rec := range report.Journal {
		if rec.Status != interpreter.NodeStatusOK {
			t.Errorf("节点 %s 状态 = %s, want ok（全断言通过）", rec.NodeID, rec.Status)
		}
	}

	// 状态机结果：published。
	after, err := regStore.GetVersion(ctx, outcome.SkillRef, outcome.Version)
	if err != nil {
		t.Fatalf("published 查询失败: %v", err)
	}
	if after.Status != skillpkg.StatusPublished {
		t.Fatalf("门禁后状态 = %s, want published", after.Status)
	}

	// 任务 6.7 回滚前提：门禁只迁移状态，不改写技能文档——移除解释器不
	// 影响 registry 已存数据（interpreter/shadow 自身无任何持久化）。
	if !bytes.Equal(after.Document, draftBefore.Document) {
		t.Error("门禁不得改写已存技能文档")
	}
}

// TestShadowReplayBlocksNonReproducibleSkill 是 SC2 的否定面：探索能成功
// 但站点漂移导致回放断言失败时，门禁阻止发布并回退 draft、报告指向回退结晶
// ——"能探索成功 ≠ 能确定性复现"由门禁机器判定。
func TestShadowReplayBlocksNonReproducibleSkill(t *testing.T) {
	ctx := context.Background()
	client := dialSiteNode(t)

	regStore, err := registry.OpenSQLite(":memory:")
	if err != nil {
		t.Fatalf("打开内存注册表失败: %v", err)
	}
	t.Cleanup(func() { _ = regStore.Close() })

	svc := orchestrator.NewExploreService(
		func(ctx context.Context) (browsernode.BrowserNodeClient, func() error, error) {
			return client, func() error { return nil }, nil
		},
		recorder.NewStore(),
		&registryCrystallizer{pipeline: crystallizer.New(crystallizer.Options{}), store: regStore},
	)

	created, err := svc.CreateRun(ctx, orchestrator.CreateRunRequest{
		Intent: "打开活动页", Site: "example.com", ExploredByModel: "fable-5",
	})
	if err != nil {
		t.Fatalf("CreateRun: %v", err)
	}
	// 探索期只有一步 navigate；结晶产出 url_matches 断言。
	if _, err := svc.Act(ctx, created.RunID, orchestrator.ActRequest{
		StepID: "open", Action: recorder.ActionNavigate, Intent: "打开活动页",
		URL: "https://example.com/campaign",
	}); err != nil {
		t.Fatalf("Act: %v", err)
	}
	outcome, err := svc.Complete(ctx, created.RunID)
	if err != nil {
		t.Fatalf("Complete: %v", err)
	}

	launched, err := client.LaunchSession(ctx, &browsernode.LaunchSessionRequest{})
	if err != nil {
		t.Fatalf("LaunchSession: %v", err)
	}

	// 回放期站点漂移：断言判定改为恒 false 的驱动（同契约、不同行为——
	// 换 harness 即换站点行为，解释器无需感知，守 I-1）。
	drifted := dialDriftedNode(t)
	gate := shadow.NewGate(interpreter.NewInterpreter(nil), regStore)
	report, err := gate.Run(ctx, shadow.Request{
		SkillRef: outcome.SkillRef,
		Version:  outcome.Version,
		Client:   drifted,
		Session:  launched.GetSession(),
	})
	if err != nil {
		t.Fatalf("门禁流程失败: %v", err)
	}
	if report.Published {
		t.Fatal("断言失败的技能不得发布")
	}
	if !report.RollbackToCrystallize || report.FailedNodeID == "" {
		t.Fatalf("失败报告应指向回退结晶并含失败节点: %+v", report)
	}

	after, err := regStore.GetVersion(ctx, outcome.SkillRef, outcome.Version)
	if err != nil {
		t.Fatalf("GetVersion: %v", err)
	}
	if after.Status != skillpkg.StatusDraft {
		t.Fatalf("失败后状态 = %s, want draft（回退结晶）", after.Status)
	}
}

// driftedNode 模拟站点漂移：断言恒不成立。
type driftedNode struct {
	*fake.Server
}

func (d *driftedNode) Assert(ctx context.Context, req *browsernode.AssertRequest) (*browsernode.AssertResponse, error) {
	return &browsernode.AssertResponse{Ok: false}, nil
}

func dialDriftedNode(t *testing.T) browsernode.BrowserNodeClient {
	t.Helper()
	lis := bufconn.Listen(1 << 20)
	srv := grpc.NewServer()
	browsernode.RegisterBrowserNodeServer(srv, &driftedNode{Server: fake.NewServer()})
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
