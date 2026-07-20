// mcptools_i6_test.go 守护 I-6（mcp-agent-interface tasks 7.4，spec「本地
// 程序化调用面（I-6）」）：cognition.adapters 为空、无 LLM 密钥、无任何 MCP
// 会话的环境下——
//   - 经 REST 程序化面完成 open_session → observe → act → extract →
//     close_session 与 run_skill / search_skills / generate_template
//     （fake batch）全流程，零阻塞零 LLM；
//   - explore_task 同环境返回结构化拒绝（指引低层姿势）且零 LLM；
//   - adapters.mcp.enabled: false 时组件照常 Start/Stop 且确定性回放能力
//     零影响（运行级关闭，对应 design Migration Plan 的回滚半边）。
package invariants

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	browsernode "github.com/WW-AI-Lab/Agent-RPA/api/proto"
	"github.com/WW-AI-Lab/Agent-RPA/drivers/fake"
	"github.com/WW-AI-Lab/Agent-RPA/internal/agenttools"
	"github.com/WW-AI-Lab/Agent-RPA/internal/cognition"
	"github.com/WW-AI-Lab/Agent-RPA/internal/mcpserver"
	"github.com/WW-AI-Lab/Agent-RPA/internal/orchestrator"
	"github.com/WW-AI-Lab/Agent-RPA/internal/recorder"
	"github.com/WW-AI-Lab/Agent-RPA/internal/registry"
	"github.com/WW-AI-Lab/Agent-RPA/internal/runmodel"
	"github.com/WW-AI-Lab/Agent-RPA/pkg/skillpkg"
)

// i6EmptyAdapterRegistry 模拟 cognition.adapters 为空且无 human 兜底的
// 环境：任何解析都失败——Router 对一切请求返回 ErrNoAdapter 包装错误。
type i6EmptyAdapterRegistry struct{ resolves atomic.Int64 }

func (r *i6EmptyAdapterRegistry) Register(name string, a cognition.Adapter) error { return nil }
func (r *i6EmptyAdapterRegistry) Resolve(name string) (cognition.Adapter, bool) {
	r.resolves.Add(1)
	return nil, false
}
func (r *i6EmptyAdapterRegistry) Names() []string { return nil }

// i6Batch 是 generate_template 的确定性 fake（gate 5.1b 前的接缝形态）。
type i6Batch struct{}

func (b *i6Batch) GenerateTemplate(ctx context.Context, skillRef, format string) (*agenttools.TemplateRef, error) {
	return &agenttools.TemplateRef{Path: "/tmp/template.csv", Format: format, Columns: []string{"query"}}, nil
}

func (b *i6Batch) RunBatch(ctx context.Context, req agenttools.BatchRequest) (*agenttools.BatchOutcome, error) {
	return &agenttools.BatchOutcome{BatchID: "b1", ExportRef: "/tmp/out.csv"}, nil
}

// i6ZeroTokenRunner 是 0 Token 确定性回放器（回放语义 fake，I-4 半边由
// runmodel/工具层断言）。
type i6ZeroTokenRunner struct{}

func (i6ZeroTokenRunner) Replay(ctx context.Context, req orchestrator.ReplayRequest) (*orchestrator.ReplayResult, error) {
	return &orchestrator.ReplayResult{
		Succeeded: true,
		Outputs:   map[string]any{"items": []any{"a"}},
		TokenCost: 0,
	}, nil
}

type i6AdmitAll struct{}

func (i6AdmitAll) Admit(ctx context.Context, req orchestrator.AdmissionRequest) (orchestrator.AdmissionDecision, error) {
	return orchestrator.AdmissionDecision{Admitted: true}, nil
}

type i6Broker struct{}

type i6Lease struct{}

func (i6Lease) ID() string                        { return "lease" }
func (i6Lease) Release(ctx context.Context) error { return nil }
func (i6Lease) BrowserSession() (browsernode.BrowserNodeClient, *browsernode.SessionHandle, *browsernode.PageRef) {
	return nil, nil, nil
}

func (i6Broker) Acquire(ctx context.Context, req orchestrator.AcquireRequest) (orchestrator.SessionLease, error) {
	return i6Lease{}, nil
}

// newI6Toolset 装配"无 Agent"环境的完整工具面：真实 explore 链（fake
// BrowserNode）+ 真实 registry（预入库一个 published 技能）+ 真实
// RunManager 桥接 + 空适配器 Router。
func newI6Toolset(t *testing.T) (*agenttools.Registry, *i6EmptyAdapterRegistry) {
	t.Helper()
	client := fake.NewHarness(t)
	dial := func(ctx context.Context) (browsernode.BrowserNodeClient, func() error, error) {
		return client, func() error { return nil }, nil
	}
	exploreSvc := orchestrator.NewExploreService(dial, recorder.NewStore(), nil)

	db, err := registry.OpenSQLiteDB(":memory:")
	if err != nil {
		t.Fatalf("OpenSQLiteDB: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	regStore, err := registry.NewSQLiteOn(db)
	if err != nil {
		t.Fatalf("NewSQLiteOn: %v", err)
	}
	seedPublishedSkill(t, regStore)
	runStore, err := runmodel.NewStoreOn(db)
	if err != nil {
		t.Fatalf("runmodel.NewStoreOn: %v", err)
	}
	bridge := agenttools.NewRunManagerBridge(
		orchestrator.NewRunManager(runStore, i6AdmitAll{}, i6Broker{}, i6ZeroTokenRunner{}),
		runStore)

	// 空 adapters + 无 human 兜底的真实 Router：一切认知请求 ErrNoAdapter。
	emptyReg := &i6EmptyAdapterRegistry{}
	router := cognition.NewRouter(emptyReg, nil, nil, cognition.NewReturnValidator(), nil,
		false, cognition.DriverRef{}, cognition.DriverRef{})

	toolset, err := agenttools.NewToolset(agenttools.Deps{
		Explore:   exploreSvc,
		Skills:    regStore,
		Runs:      bridge,
		Approvals: bridge,
		Batch:     &i6Batch{},
		Router:    router,
	})
	if err != nil {
		t.Fatalf("NewToolset: %v", err)
	}
	return toolset, emptyReg
}

// seedPublishedSkill 把 blueprint-example 技能包入库并推进到 published
// （run_skill 前置校验与 search_skills 的数据基础）。
func seedPublishedSkill(t *testing.T, reg registry.Registry) {
	t.Helper()
	ctx := context.Background()
	doc, err := os.ReadFile(filepath.Join(moduleRoot(t), "pkg", "skillpkg", "testdata", "blueprint-example.json"))
	if err != nil {
		t.Fatalf("读取技能包 testdata: %v", err)
	}
	ver, err := reg.RegisterVersion(ctx, doc)
	if err != nil {
		t.Fatalf("RegisterVersion: %v", err)
	}
	for _, to := range []skillpkg.Status{skillpkg.StatusTrialing, skillpkg.StatusPublished} {
		var ev *registry.ShadowReplayEvidence
		if to == skillpkg.StatusPublished {
			ev = &registry.ShadowReplayEvidence{RunRef: "run-shadow", AllAssertions: true, Summary: "ok"}
		}
		if err := reg.TransitionStatus(ctx, ver.SkillRef, ver.Version, to, ev); err != nil {
			t.Fatalf("TransitionStatus(%s): %v", to, err)
		}
	}
}

// i6Call 经 REST 面调用工具并解码统一线格式。
func i6Call(t *testing.T, endpoint, tool string, args map[string]any) map[string]any {
	t.Helper()
	body, _ := json.Marshal(args)
	httpClient := &http.Client{Timeout: 10 * time.Second}
	resp, err := httpClient.Post(
		fmt.Sprintf("http://%s/api/tools/%s", endpoint, tool),
		"application/json", bytes.NewReader(body))
	if err != nil {
		t.Fatalf("POST %s: %v", tool, err)
	}
	defer resp.Body.Close()
	var out map[string]any
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		t.Fatalf("decode %s: %v", tool, err)
	}
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("%s → HTTP %d: %v", tool, resp.StatusCode, out)
	}
	return out
}

func i6Result(t *testing.T, out map[string]any, tool string) map[string]any {
	t.Helper()
	if ok, _ := out["ok"].(bool); !ok {
		t.Fatalf("%s 返回非 ok: %v", tool, out)
	}
	res, _ := out["result"].(map[string]any)
	return res
}

// TestI6ProgrammaticFullFlowWithoutAgent：无 Agent 环境经 REST 面完成低层
// 全流程与确定性高层工具，零阻塞零 LLM。
func TestI6ProgrammaticFullFlowWithoutAgent(t *testing.T) {
	toolset, emptyReg := newI6Toolset(t)
	comp := mcpserver.New(mcpserver.Config{
		Enabled: true, Listen: "127.0.0.1:0",
		MaxSessions: 4, MaxRuns: 16, AdapterName: mcpserver.DefaultAdapterName,
	}, toolset)
	ctx := context.Background()
	if err := comp.Start(ctx); err != nil {
		t.Fatalf("Start: %v", err)
	}
	t.Cleanup(func() { _ = comp.Stop(ctx) })
	endpoint := comp.Endpoint()

	// 低层姿势全流程：open → observe → act → extract → close。
	open := i6Result(t, i6Call(t, endpoint, "open_session",
		map[string]any{"domain": "example.com"}), "open_session")
	session, _ := open["session"].(string)
	if session == "" {
		t.Fatal("open_session 未返回 session")
	}

	obs := i6Result(t, i6Call(t, endpoint, "observe",
		map[string]any{"session": session}), "observe")
	if obs["ax_tree"] == nil {
		t.Fatal("observe 未返回 AX 通道")
	}

	i6Result(t, i6Call(t, endpoint, "act", map[string]any{
		"session": session, "action": "navigate", "url": "https://example.com",
	}), "act")

	extract := i6Result(t, i6Call(t, endpoint, "extract", map[string]any{
		"session": session,
		"schema": map[string]any{
			"title": map[string]any{"locator": map[string]any{"kind": "css", "value": ".t"}, "type": "string"},
		},
	}), "extract")
	if extract["data"] == nil {
		t.Fatal("extract 未返回数据")
	}

	i6Result(t, i6Call(t, endpoint, "close_session",
		map[string]any{"session": session}), "close_session")

	// 确定性高层工具（缺省解析 published 版本）。
	runOut := i6Result(t, i6Call(t, endpoint, "run_skill", map[string]any{
		"skill_ref": "search-and-compare@ecom-x",
	}), "run_skill")
	cost, _ := runOut["cost"].(map[string]any)
	if cost == nil || cost["tokens"].(float64) != 0 {
		t.Errorf("run_skill cost = %v, want tokens 0（I-4/I-6）", runOut["cost"])
	}

	searchRes := i6Result(t, i6Call(t, endpoint, "search_skills",
		map[string]any{"query": "比价"}), "search_skills")
	if searchRes["skills"] == nil {
		t.Errorf("search_skills 应可确定性命中已入库技能: %v", searchRes)
	}

	i6Result(t, i6Call(t, endpoint, "generate_template", map[string]any{
		"skill_ref": "s@x", "format": "csv",
	}), "generate_template")

	// 全程零 LLM：空适配器注册表从未被命中（低层/确定性工具无认知边）。
	if got := emptyReg.resolves.Load(); got != 0 {
		t.Errorf("确定性全流程产生了 %d 次适配器解析（应为 0，认知只在 explore_task 泵）", got)
	}
}

// TestI6ExploreTaskStructuredRejectionWithoutDriver：同环境 explore_task
// 返回结构化拒绝（NO_DRIVER，指引低层姿势），零 LLM、不阻塞。
func TestI6ExploreTaskStructuredRejectionWithoutDriver(t *testing.T) {
	toolset, _ := newI6Toolset(t)
	comp := mcpserver.New(mcpserver.Config{
		Enabled: true, Listen: "127.0.0.1:0",
		MaxSessions: 4, MaxRuns: 16, AdapterName: mcpserver.DefaultAdapterName,
	}, toolset)
	ctx := context.Background()
	if err := comp.Start(ctx); err != nil {
		t.Fatalf("Start: %v", err)
	}
	t.Cleanup(func() { _ = comp.Stop(ctx) })

	out := i6Call(t, comp.Endpoint(), "explore_task", map[string]any{"intent": "探索任务"})
	if ok, _ := out["ok"].(bool); ok {
		t.Fatalf("无驱动 explore_task 应结构化拒绝: %v", out)
	}
	errBody, _ := out["error"].(map[string]any)
	if errBody == nil || errBody["code"] != "NO_DRIVER" {
		t.Fatalf("error = %v, want code NO_DRIVER", out["error"])
	}
	msg, _ := errBody["message"].(string)
	if !bytes.Contains([]byte(msg), []byte("open_session")) {
		t.Errorf("拒绝信息应指引低层姿势: %s", msg)
	}
}

// TestI6DisabledMCPKeepsDeterministicCapability：adapters.mcp.enabled=false
// 运行级关闭——组件照常 Start/Stop 不监听，确定性回放能力零影响。
func TestI6DisabledMCPKeepsDeterministicCapability(t *testing.T) {
	toolset, _ := newI6Toolset(t)
	cfg, err := mcpserver.ParseConfig(map[string]any{"mcp": map[string]any{"enabled": false}})
	if err != nil {
		t.Fatalf("ParseConfig: %v", err)
	}
	comp := mcpserver.New(cfg, toolset)
	ctx := context.Background()
	if err := comp.Start(ctx); err != nil {
		t.Fatalf("禁用配置 Start 必须成功: %v", err)
	}
	if comp.Endpoint() != "" {
		t.Errorf("禁用时不得监听, got %q", comp.Endpoint())
	}
	// 确定性能力（进程内语义面）照常：0 Token 回放不受 MCP 关闭影响。
	payload, err := toolset.Dispatch(ctx, &agenttools.Call{Tool: "run_skill", Args: map[string]any{
		"skill_ref": "search-and-compare@ecom-x",
	}})
	if err != nil {
		t.Fatalf("run_skill: %v", err)
	}
	raw, _ := json.Marshal(payload)
	if !bytes.Contains(raw, []byte(`"tokens":0`)) {
		t.Errorf("回放 cost 非 0: %s", raw)
	}
	if err := comp.Stop(ctx); err != nil {
		t.Fatalf("Stop: %v", err)
	}
}
