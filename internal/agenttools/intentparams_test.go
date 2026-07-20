package agenttools

// 意图参数通道回归测试（SC6 e2e 发现的缺陷修复）：open_session 与
// explore_task 的 intent_params 必须透传 CreateRunRequest.IntentParams，
// 使 act 键入命中参数值时被标注 intent_param 来源、结晶期可参数化
// ——run_skill 换参复用（旅程 A→B）的链路前提。

import (
	"context"
	"testing"

	"github.com/WW-AI-Lab/Agent-RPA/internal/cognition"
	"github.com/WW-AI-Lab/Agent-RPA/internal/orchestrator"
	"github.com/WW-AI-Lab/Agent-RPA/internal/recorder"
)

// Scenario: open_session 的 intent/intent_params 进入录制上下文，act 键入
// 命中参数值 → 录制条目标注 intent_param 来源（真实 ExploreService +
// 真实 recorder 断言，非 mock 透传）。
func TestOpenSessionIntentParamsFlowToRecording(t *testing.T) {
	node := newLowLevelFakeNode()
	store := recorder.New().Traces()
	svc := orchestrator.NewExploreService(dialLowLevelFake(t, node), store, nil)
	reg, err := NewToolset(Deps{Explore: svc})
	if err != nil {
		t.Fatalf("NewToolset: %v", err)
	}
	ctx := context.Background()

	payload, err := reg.Dispatch(ctx, &Call{Tool: "open_session", Args: map[string]any{
		"domain":        "ecom-x.example",
		"intent":        "搜索商品并比价",
		"intent_params": map[string]any{"keyword": "机械键盘"},
	}})
	if err != nil {
		t.Fatalf("open_session: %v", err)
	}
	session := payload.(openSessionResult).Session
	if _, err := reg.Dispatch(ctx, &Call{Tool: "act", Args: map[string]any{
		"session": session, "action": "navigate", "url": "https://ecom-x.example/",
	}}); err != nil {
		t.Fatalf("act(navigate): %v", err)
	}

	// observe 后键入命中意图参数值。
	if _, err := reg.Dispatch(ctx, &Call{Tool: "observe", Args: map[string]any{
		"session": session,
	}}); err != nil {
		t.Fatalf("observe: %v", err)
	}
	if _, err := reg.Dispatch(ctx, &Call{Tool: "act", Args: map[string]any{
		"session": session, "action": "type", "ref": float64(2), "text": "机械键盘",
	}}); err != nil {
		t.Fatalf("act: %v", err)
	}

	trace, ok := store.Get(session)
	if !ok {
		t.Fatal("录制上下文不存在")
	}
	meta := trace.Meta()
	if meta.Intent != "搜索商品并比价" {
		t.Errorf("录制 meta.Intent = %q（intent 未透传，结晶产物命名失真）", meta.Intent)
	}
	entries := trace.Entries()
	if len(entries) == 0 {
		t.Fatal("无录制条目")
	}
	last := entries[len(entries)-1]
	if last.Input == nil || last.Input.Source != recorder.SourceIntentParam || last.Input.ParamHint != "keyword" {
		t.Errorf("键入未标注 intent_param 来源: %+v（结晶期无法参数化，run_skill 换参链路断裂）", last.Input)
	}
}

// Scenario: explore_task 的 intent_params 透传 CreateRun（泵路径同一通道）。
func TestExploreTaskIntentParamsFlowToCreateRun(t *testing.T) {
	captured := &captureExplore{pumpFakeExplore: &pumpFakeExplore{}}
	router := &pumpRouter{script: []pumpReply{
		planReply("子任务"),
		decideAct("done", "", ""),
		verdictReply(true),
	}}
	_, err := callExploreTask(t, Deps{Explore: captured, Router: router}, map[string]any{
		"intent":        "搜索并比价",
		"intent_params": map[string]any{"keyword": "机械键盘"},
	})
	if err != nil {
		t.Fatalf("exploreTask: %v", err)
	}
	if captured.req.IntentParams["keyword"] != "机械键盘" {
		t.Errorf("CreateRun.IntentParams = %v，intent_params 未透传", captured.req.IntentParams)
	}
}

// captureExplore 捕获 CreateRun 请求。
type captureExplore struct {
	*pumpFakeExplore
	req orchestrator.CreateRunRequest
}

func (c *captureExplore) CreateRun(ctx context.Context, req orchestrator.CreateRunRequest) (*orchestrator.CreateRunResult, error) {
	c.req = req
	return c.pumpFakeExplore.CreateRun(ctx, req)
}

// 编译期防回归：Deps.Router 类型仍是 M0 冻结 Router 接口。
var _ cognition.Router = (Deps{}).Router
