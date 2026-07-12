//go:build integration

// selfheal_sensing_test.go 覆盖 self-heal-tiered 任务 5.3 的真实 sensing
// 接线与不变量集成断言（7.2/7.3/7.5 的集成侧）：
//   - L1 真实融合恢复：构造漂移页（css/attr 失效、AX name 形变但规范化
//     等价），DeterministicFuser 交叉印证找回元素，0 Token 修复回写，
//     随后对新版本再次回放 0 Token 直接命中；
//   - L2 信封的 multimodal_ctx 经真实打包器构造：含 artifact:// 引用、
//     文本通道脱敏（打包器 + Router Sanitizer 双防线各自独立断言，I-5）；
//   - I-4：L2 修复的 Run 中 TokenUsage 只出现在 cognition AuditEntry 与
//     heal 计量，解释器 token_cost 恒为 0；
//   - I-6：无驱动配置时 L1 照常可用、L2 需求经 human fallback 直升人工
//     （零 LLM 调用、EscalationEvent 产生、版本标记 deprecated）。
package integration

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"strings"
	"sync"
	"testing"

	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/test/bufconn"
	"google.golang.org/protobuf/proto"

	browsernode "github.com/WW-AI-Lab/Agent-RPA/api/proto"
	"github.com/WW-AI-Lab/Agent-RPA/drivers/fake"
	"github.com/WW-AI-Lab/Agent-RPA/internal/cognition"
	"github.com/WW-AI-Lab/Agent-RPA/internal/cognition/contracttest"
	"github.com/WW-AI-Lab/Agent-RPA/internal/interpreter"
	"github.com/WW-AI-Lab/Agent-RPA/internal/registry"
	"github.com/WW-AI-Lab/Agent-RPA/internal/selfheal"
	"github.com/WW-AI-Lab/Agent-RPA/internal/sensing"
	"github.com/WW-AI-Lab/Agent-RPA/pkg/skillpkg"
)

// sensingSite 是可配置页面状态的 fake 驱动：Snapshot 返回给定 AX 树与
// DOM 摘要（按请求通道裁剪），Resolve 只命中给定语义/CSS 表达。
type sensingSite struct {
	*fake.Server
	axNodes    []*browsernode.AxNode
	domSummary string
	// hitSemantic / hitCSS：Resolve 命中的表达全集（精确匹配）。
	hitSemantic map[string]int64
	hitCSS      map[string]int64
}

func (s *sensingSite) Snapshot(ctx context.Context, req *browsernode.SnapshotRequest) (*browsernode.SnapshotResponse, error) {
	snap := &browsernode.MultimodalSnapshot{AxTree: s.axNodes}
	for _, ch := range req.GetChannels() {
		switch ch {
		case browsernode.SnapshotChannel_SNAPSHOT_CHANNEL_SCREENSHOT:
			snap.Screenshot = &browsernode.Screenshot{
				Data: []byte{0x89, 0x50, 0x4E, 0x47}, MimeType: "image/png", DevicePixelRatio: 2.0,
			}
		case browsernode.SnapshotChannel_SNAPSHOT_CHANNEL_DOM_SUMMARY:
			snap.DomSummary = proto.String(s.domSummary)
		}
	}
	return &browsernode.SnapshotResponse{Snapshot: snap}, nil
}

func (s *sensingSite) Resolve(ctx context.Context, req *browsernode.ResolveRequest) (*browsernode.ResolveResponse, error) {
	for _, cand := range req.GetLocator().GetCandidates() {
		switch cand.GetModality() {
		case browsernode.LocatorModality_LOCATOR_MODALITY_SEMANTIC:
			if id, ok := s.hitSemantic[cand.GetValue()]; ok {
				return &browsernode.ResolveResponse{Element: &browsernode.ElementRef{Id: id}}, nil
			}
		case browsernode.LocatorModality_LOCATOR_MODALITY_CSS:
			if id, ok := s.hitCSS[cand.GetValue()]; ok {
				return &browsernode.ResolveResponse{Element: &browsernode.ElementRef{Id: id}}, nil
			}
		}
	}
	return &browsernode.ResolveResponse{}, nil
}

func dialSensingSite(t *testing.T, site browsernode.BrowserNodeServer) browsernode.BrowserNodeClient {
	t.Helper()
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
	return browsernode.NewBrowserNodeClient(conn)
}

// submitSkillDoc 构造带 ax/css/attr 三定位器的单步技能。
func submitSkillDoc(t *testing.T) []byte {
	t.Helper()
	pkg := skillpkg.SkillPackage{
		Manifest: skillpkg.Manifest{
			SkillRef: "submit-order@demo", Version: "1.0.0", Site: "demo.example",
			Name: "提交订单", Description: "点击提交按钮", WhenToUse: "订单页",
			Status: skillpkg.StatusDraft,
		},
		IO: skillpkg.IO{Inputs: map[string]skillpkg.InputSpec{}, Secrets: []string{}, OutputSchema: map[string]any{}},
		ActionGraph: skillpkg.ActionGraph{
			Entry: "n1",
			Nodes: map[string]skillpkg.Node{
				"n1": {
					Type: skillpkg.NodeClick, Intent: "点击提交", Next: skillpkg.NextDone,
					TargetLocators: []skillpkg.Locator{
						{Kind: skillpkg.LocatorCSS, Value: "#confirm-old", Rank: 1},
						{Kind: skillpkg.LocatorAX, Value: "role=button name=Submit Order", Rank: 0.9},
						{Kind: skillpkg.LocatorAttr, Value: "data-testid=confirm", Rank: 0.8},
					},
					Assertions: []skillpkg.Assertion{
						{Kind: skillpkg.AssertElementAppears, Expr: "role=status", OnFail: skillpkg.OnFailHeal},
					},
				},
			},
		},
		Provenance: skillpkg.Provenance{ExploredBy: skillpkg.ExploredBy{Model: "fable-5", At: "2026-07-11T00:00:00Z"}},
	}
	doc, err := json.Marshal(pkg)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	return doc
}

// recordingAudit 收集 cognition 审计条目（7.2 断言面）。
type recordingAudit struct {
	mu      sync.Mutex
	entries []cognition.AuditEntry
}

func (r *recordingAudit) Record(e cognition.AuditEntry) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.entries = append(r.entries, e)
}

func (r *recordingAudit) all() []cognition.AuditEntry {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]cognition.AuditEntry(nil), r.entries...)
}

type memAdapterRegistry struct{ m map[string]cognition.Adapter }

func newMemAdapterRegistry() *memAdapterRegistry {
	return &memAdapterRegistry{m: map[string]cognition.Adapter{}}
}
func (r *memAdapterRegistry) Register(name string, a cognition.Adapter) error {
	r.m[name] = a
	return nil
}
func (r *memAdapterRegistry) Resolve(name string) (cognition.Adapter, bool) {
	a, ok := r.m[name]
	return a, ok
}
func (r *memAdapterRegistry) Names() []string { return nil }

// TestL1RealFusionRecoversOnDriftedPage 覆盖 5.3 验收 1：构造漂移页上
// L1 真实融合恢复，且回写后第二次回放 0 Token 直接命中（SC7 L1 半边）。
func TestL1RealFusionRecoversOnDriftedPage(t *testing.T) {
	ctx := context.Background()
	// 漂移：css/attr 表达全部失效；按钮 AX name 形变（"SUBMIT  ORDER"），
	// 与技能内 "Submit Order" 规范化等价（大小写/空白折叠）但精确定位 miss。
	site := &sensingSite{
		Server: fake.NewServer(),
		axNodes: []*browsernode.AxNode{{
			Ref: &browsernode.ElementRef{Id: 7}, Role: "button", Name: "SUBMIT  ORDER",
			Box: &browsernode.BoundingBox{X: 100, Y: 200, Width: 120, Height: 44},
		}},
		domSummary:  `[ref=7] button "SUBMIT  ORDER" data-testid="confirm" @(100,200 120x44)`,
		hitSemantic: map[string]int64{"role=button name=SUBMIT  ORDER": 7},
	}
	client := dialSensingSite(t, site)

	store, err := registry.OpenSQLite(":memory:")
	if err != nil {
		t.Fatalf("OpenSQLite: %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })
	doc := submitSkillDoc(t)
	if _, err := store.RegisterVersion(ctx, doc); err != nil {
		t.Fatalf("注册基线: %v", err)
	}

	session := &browsernode.SessionHandle{Id: "sess-1"}
	c := selfheal.New("run-fusion", selfheal.Deps{
		Fuser:     sensing.NewDeterministicFuser(),
		Snapshots: selfheal.NewSensingSnapshots(sensing.NewOrchestrator(client), session, nil),
		Verifier:  selfheal.NewBrowserVerifier(client, session, nil),
		Plans:     selfheal.NewLocatorPlans(store),
		Registry:  store,
	})
	ip := interpreter.NewInterpreter(nil,
		interpreter.WithSelfHealHook(selfheal.NewHook(c, "submit-order@demo", "1.0.0")))

	res, err := ip.Run(ctx, interpreter.RunRequest{Doc: doc, Client: client, Session: session})
	if err != nil {
		t.Fatalf("真实融合 L1 修复应成功: %v", err)
	}
	if res.Journal[0].Status != interpreter.NodeStatusHealed {
		t.Fatalf("journal = %+v，want healed", res.Journal)
	}
	if err := res.AssertZeroTokens(); err != nil {
		t.Fatal(err)
	}
	if c.HealTokens() != 0 {
		t.Fatalf("HealTokens = %d，want 0（L1 全程零 Cognition）", c.HealTokens())
	}

	recs := c.Records()
	if len(recs) != 1 || recs[0].FixedBy != selfheal.LevelL1 || recs[0].NewVersion == "" {
		t.Fatalf("records = %+v", recs)
	}

	// 第二次回放：直接用回写后的 published 版本，0 Token 命中、不触发自愈。
	healedVer, err := store.GetVersion(ctx, "submit-order@demo", recs[0].NewVersion)
	if err != nil {
		t.Fatalf("查询回写版本: %v", err)
	}
	if healedVer.Status != skillpkg.StatusPublished {
		t.Fatalf("回写版本状态 = %s，want published", healedVer.Status)
	}
	c2 := selfheal.New("run-fusion-2", selfheal.Deps{})
	ip2 := interpreter.NewInterpreter(nil,
		interpreter.WithSelfHealHook(selfheal.NewHook(c2, "submit-order@demo", recs[0].NewVersion)))
	res2, err := ip2.Run(ctx, interpreter.RunRequest{Doc: healedVer.Document, Client: client, Session: session})
	if err != nil {
		t.Fatalf("第二次回放应直接命中: %v", err)
	}
	if res2.Journal[0].Status != interpreter.NodeStatusOK {
		t.Fatalf("第二次回放 journal = %+v，want ok（不触发自愈）", res2.Journal)
	}
	if err := res2.AssertZeroTokens(); err != nil {
		t.Fatal(err)
	}
	if len(c2.Records()) != 0 {
		t.Fatalf("第二次回放不应触发自愈: %+v", c2.Records())
	}
}

// identitySanitizer 是"关闭打包器脱敏"的测试装置：用于独立验证 Router
// Sanitizer 防线（I-5 双防线各自独立断言）。
type identitySanitizer struct{}

func (identitySanitizer) Sanitize(mc *cognition.MultimodalContext) *cognition.MultimodalContext {
	return mc
}

// newL2SensingFixture 装配 L2 真实接线：真实打包器（artifact 落盘）+
// 真实 locator 映射 + 真实 Router（stub 适配器返回可验证的 css 候选）。
// packerSan/routerSan 分别控制两道脱敏防线的开关。
func newL2SensingFixture(t *testing.T, packerSan, routerSan cognition.Sanitizer) (
	*selfheal.Coordinator, browsernode.BrowserNodeClient, *contracttest.FakeAdapter, *recordingAudit,
	registry.Registry, []byte, *browsernode.SessionHandle,
) {
	t.Helper()
	ctx := context.Background()
	// 页面彻底换形态：AX role 变 link、attr 变 pay-now——真实融合无非零
	// 模态得分（L1 无候选升 L2）；新元素只能按 stub Agent 返回的 css 命中。
	// AX name 携带明文 "hunter2" 模拟页面回显机密（I-5 断言面）。
	site := &sensingSite{
		Server: fake.NewServer(),
		axNodes: []*browsernode.AxNode{{
			Ref: &browsernode.ElementRef{Id: 9}, Role: "link", Name: "PAY NOW hunter2",
			Box: &browsernode.BoundingBox{X: 10, Y: 20, Width: 80, Height: 30},
		}},
		domSummary: `[ref=9] link "PAY NOW" data-testid="pay-now"`,
		hitCSS:     map[string]int64{"#submit-v2": 9},
	}
	client := dialSensingSite(t, site)

	store, err := registry.OpenSQLite(":memory:")
	if err != nil {
		t.Fatalf("OpenSQLite: %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })
	doc := submitSkillDoc(t)
	if _, err := store.RegisterVersion(ctx, doc); err != nil {
		t.Fatalf("注册基线: %v", err)
	}

	adapter := contracttest.NewFakeAdapter()
	adapter.ValueOverride = &cognition.LocatorBundle{Locators: []cognition.Locator{
		{Strategy: "aria", Value: "role=link name=PAY NOW", Confidence: 0.7}, // 别名归一路径
		{Strategy: "css", Value: "#submit-v2", Confidence: 0.9},
		{Strategy: "vision-llm", Value: "region", Confidence: 0.9}, // 未知 strategy 被剔除
	}}
	audit := &recordingAudit{}
	adapters := newMemAdapterRegistry()
	_ = adapters.Register(cognition.HumanAdapterName, cognition.NewHumanEscalationAdapter())
	_ = adapters.Register("stub-healer", adapter)
	router := cognition.NewRouter(adapters, nil, routerSan, cognition.NewReturnValidator(), audit, false,
		cognition.DriverRef{Adapter: "stub-healer"}, cognition.DriverRef{})

	session := &browsernode.SessionHandle{Id: "sess-1"}
	packer := sensing.NewPacker(sensing.NewArtifactStore(t.TempDir()), packerSan)
	c := selfheal.New("run-l2-sensing", selfheal.Deps{
		Fuser:     sensing.NewDeterministicFuser(),
		Snapshots: selfheal.NewSensingSnapshots(sensing.NewOrchestrator(client), session, nil),
		Packer:    selfheal.NewSensingPacker(packer, cognition.AgentCaps{Vision: true, StructuredOutput: true}),
		Mapper:    selfheal.NewLocatorMapper(),
		Verifier:  selfheal.NewBrowserVerifier(client, session, nil),
		Plans:     selfheal.NewLocatorPlans(store),
		Registry:  store,
		Router:    router,
	})
	return c, client, adapter, audit, store, doc, session
}

// TestL2RealSensingEnvelopeAndMetering 覆盖 5.3 验收 2 + 7.2 + 7.5（打包
// 器防线）：L2 信封 multimodal_ctx 含 artifact 引用且脱敏；TokenUsage 只
// 出现在 AuditEntry 与 heal 计量，解释器 token_cost 恒为 0。
func TestL2RealSensingEnvelopeAndMetering(t *testing.T) {
	ctx := context.Background()
	sanitizer := cognition.NewSanitizer([]string{"hunter2"})
	// Router 侧防线关闭（nil）：单独验证打包器防线的独立有效性。
	c, client, adapter, audit, store, doc, session := newL2SensingFixture(t, sanitizer, nil)

	ip := interpreter.NewInterpreter(nil,
		interpreter.WithSelfHealHook(selfheal.NewHook(c, "submit-order@demo", "1.0.0")))
	res, err := ip.Run(ctx, interpreter.RunRequest{Doc: doc, Client: client, Session: session})
	if err != nil {
		t.Fatalf("L2 修复应成功: %v", err)
	}
	if res.Journal[0].Status != interpreter.NodeStatusHealed {
		t.Fatalf("journal = %+v，want healed", res.Journal)
	}

	// I-4（7.2）：解释器回放计量不被自愈污染；用量在 heal 计量与审计。
	if err := res.AssertZeroTokens(); err != nil {
		t.Fatal(err)
	}
	wantUsage := adapter.Usage.Total()
	if c.HealTokens() != wantUsage {
		t.Fatalf("HealTokens = %d，want %d", c.HealTokens(), wantUsage)
	}
	entries := audit.all()
	if len(entries) == 0 {
		t.Fatal("cognition 审计应有 relocate 条目")
	}
	found := false
	for _, e := range entries {
		if e.RequestType == cognition.RequestRelocate && e.Usage.Total() == wantUsage {
			found = true
		}
	}
	if !found {
		t.Fatalf("审计条目缺 relocate 用量: %+v", entries)
	}

	// 5.3 验收 2：multimodal_ctx 含 artifact 引用且脱敏（打包器防线）。
	env := adapter.LastEnvelope()
	if env == nil || env.MultimodalCtx == nil {
		t.Fatal("L2 信封应携带 multimodal_ctx")
	}
	if !strings.HasPrefix(env.MultimodalCtx.ScreenshotArtifact, "artifact://") {
		t.Fatalf("ScreenshotArtifact = %q，want artifact:// 引用", env.MultimodalCtx.ScreenshotArtifact)
	}
	ctxJSON, _ := json.Marshal(env.MultimodalCtx)
	if strings.Contains(string(ctxJSON), "hunter2") {
		t.Fatal("信封文本通道含明文机密（打包器防线失效，I-5）")
	}

	// 回写闭环：L2 成功产出 patch 版并发布。
	recs := c.Records()
	if len(recs) != 1 || recs[0].FixedBy != selfheal.LevelL2 || recs[0].NewVersion == "" {
		t.Fatalf("records = %+v", recs)
	}
	ver, err := store.GetVersion(ctx, "submit-order@demo", recs[0].NewVersion)
	if err != nil || ver.Status != skillpkg.StatusPublished {
		t.Fatalf("回写版本 = %+v err=%v，want published", ver, err)
	}
}

// TestRouterSanitizerLineIndependent 覆盖 7.5 双防线的 Router 侧：打包器
// 防线故意关闭（identitySanitizer），仅靠 Router Sanitizer 仍保证信封
// 无明文机密。
func TestRouterSanitizerLineIndependent(t *testing.T) {
	ctx := context.Background()
	c, client, adapter, _, _, doc, session := newL2SensingFixture(
		t, identitySanitizer{}, cognition.NewSanitizer([]string{"hunter2"}))

	ip := interpreter.NewInterpreter(nil,
		interpreter.WithSelfHealHook(selfheal.NewHook(c, "submit-order@demo", "1.0.0")))
	if _, err := ip.Run(ctx, interpreter.RunRequest{Doc: doc, Client: client, Session: session}); err != nil {
		t.Fatalf("L2 修复应成功: %v", err)
	}
	env := adapter.LastEnvelope()
	ctxJSON, _ := json.Marshal(env.MultimodalCtx)
	if strings.Contains(string(ctxJSON), "hunter2") {
		t.Fatal("信封文本通道含明文机密（Router Sanitizer 防线失效，I-5）")
	}
}

// TestNoDriverL1WorksAndEscalatesHuman 覆盖 7.3（I-6）：无任何 Agent 驱动
// （只有内置 human 兜底）——L1 完整可用路径不受影响；L1 失败后 L2 需求
// 经 human fallback 直升人工：零 LLM 调用、EscalationEvent 产生、审计留痕、
// 进程不崩溃、published 版本被标记 deprecated 且保留可查。
func TestNoDriverL1WorksAndEscalatesHuman(t *testing.T) {
	ctx := context.Background()
	// 页面彻底换形态（真实融合无候选 → L1 失败），且无任何可命中表达
	// （L2 即使发起也无从验证——但无驱动时根本不该发起）。
	site := &sensingSite{
		Server: fake.NewServer(),
		axNodes: []*browsernode.AxNode{{
			Ref: &browsernode.ElementRef{Id: 9}, Role: "link", Name: "PAY NOW",
			Box: &browsernode.BoundingBox{X: 10, Y: 20, Width: 80, Height: 30},
		}},
		domSummary: `[ref=9] link "PAY NOW" data-testid="pay-now"`,
	}
	client := dialSensingSite(t, site)

	store, err := registry.OpenSQLite(":memory:")
	if err != nil {
		t.Fatalf("OpenSQLite: %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })
	doc := submitSkillDoc(t)
	if _, err := store.RegisterVersion(ctx, doc); err != nil {
		t.Fatalf("注册基线: %v", err)
	}
	// 基线发布：三级皆败后 deprecated 迁移才有意义（published → deprecated）。
	if err := store.TransitionStatus(ctx, "submit-order@demo", "1.0.0", skillpkg.StatusTrialing, nil); err != nil {
		t.Fatalf("draft→trialing: %v", err)
	}
	if err := store.TransitionStatus(ctx, "submit-order@demo", "1.0.0", skillpkg.StatusPublished,
		&registry.ShadowReplayEvidence{RunRef: "seed", AllAssertions: true}); err != nil {
		t.Fatalf("trialing→published: %v", err)
	}

	// 无驱动配置：注册表只有内置 human 兜底、default_healer 未指向任何适配器。
	audit := &recordingAudit{}
	var humanEvents []cognition.EscalationEvent
	adapters := newMemAdapterRegistry()
	_ = adapters.Register(cognition.HumanAdapterName,
		cognition.NewHumanEscalationAdapter(func(ev cognition.EscalationEvent) { humanEvents = append(humanEvents, ev) }))
	router := cognition.NewRouter(adapters, nil, nil, cognition.NewReturnValidator(), audit, false,
		cognition.DriverRef{}, cognition.DriverRef{})

	session := &browsernode.SessionHandle{Id: "sess-1"}
	var coordEvents []cognition.EscalationEvent
	c := selfheal.New("run-nodriver", selfheal.Deps{
		Fuser:     sensing.NewDeterministicFuser(),
		Snapshots: selfheal.NewSensingSnapshots(sensing.NewOrchestrator(client), session, nil),
		Mapper:    selfheal.NewLocatorMapper(),
		Verifier:  selfheal.NewBrowserVerifier(client, session, nil),
		Registry:  store,
		Router:    router,
		OnEscalation: func(ev cognition.EscalationEvent) {
			coordEvents = append(coordEvents, ev)
		},
	})
	ip := interpreter.NewInterpreter(nil,
		interpreter.WithSelfHealHook(selfheal.NewHook(c, "submit-order@demo", "1.0.0")))

	_, err = ip.Run(ctx, interpreter.RunRequest{Doc: doc, Client: client, Session: session})
	var ne *interpreter.NodeError
	if !errors.As(err, &ne) {
		t.Fatalf("三级皆不可用时回放应以失败中止: %v", err)
	}

	// L1 完整执行过（无外部依赖错误）——档案含 L1 尝试且失败原因非依赖缺失。
	recs := c.Records()
	if len(recs) != 1 || len(recs[0].Attempts) == 0 || recs[0].Attempts[0].Level != selfheal.LevelL1 {
		t.Fatalf("records = %+v，want 含 L1 尝试", recs)
	}
	if strings.Contains(recs[0].Attempts[0].Err, "依赖未注入") {
		t.Fatalf("L1 不得因无驱动产生依赖错误: %s", recs[0].Attempts[0].Err)
	}

	// 零 LLM 调用：heal token == 0；升级事件产生（human 适配器 + 协调器终局各一路）。
	if c.HealTokens() != 0 {
		t.Fatalf("HealTokens = %d，want 0", c.HealTokens())
	}
	if len(humanEvents) == 0 || len(coordEvents) == 0 {
		t.Fatalf("升级事件缺失: human=%d coord=%d", len(humanEvents), len(coordEvents))
	}
	// 审计留痕：needs-human 条目存在。
	foundNeedsHuman := false
	for _, e := range audit.all() {
		if e.NeedsHuman {
			foundNeedsHuman = true
		}
	}
	if !foundNeedsHuman {
		t.Fatal("审计应含 needs-human 条目")
	}

	// Deprecated 处置：published 版本被标记 deprecated 且仍可查回完整文档。
	ver, err := store.GetVersion(ctx, "submit-order@demo", "1.0.0")
	if err != nil {
		t.Fatalf("deprecated 版本应保留可查: %v", err)
	}
	if ver.Status != skillpkg.StatusDeprecated {
		t.Fatalf("状态 = %s，want deprecated", ver.Status)
	}
	if len(ver.Document) == 0 {
		t.Fatal("deprecated 版本文档应完整保留")
	}
}
