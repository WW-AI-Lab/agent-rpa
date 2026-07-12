// observe_test.go 覆盖 explore spec《observe 原语》三个 scenario。
package orchestrator

import (
	"context"
	"testing"

	browsernode "github.com/WW-AI-Lab/Agent-RPA/api/proto"
	"github.com/WW-AI-Lab/Agent-RPA/internal/recorder"
)

// Scenario《observe 返回多模态上下文与候选动作》：截图 + AX-tree(含 ref) +
// DOM 摘要三通道齐全，候选动作可变输入以 %变量% 占位。
func TestObserveReturnsMultimodalContextAndCandidates(t *testing.T) {
	node := newFakeNode()
	svc, _ := newTestService(t, node, &stubCrystallizer{})
	runID := mustCreateRun(t, svc)

	res, err := svc.Observe(context.Background(), runID)
	if err != nil {
		t.Fatalf("Observe: %v", err)
	}

	if len(res.Screenshot) == 0 || res.ScreenshotMime != "image/png" {
		t.Errorf("截图通道缺失: %d bytes, mime %q", len(res.Screenshot), res.ScreenshotMime)
	}
	if len(res.AxTree) != 2 {
		t.Fatalf("AX-tree 节点数 = %d, want 2", len(res.AxTree))
	}
	btn, box := res.AxTree[0], res.AxTree[1]
	if btn.Ref != 1 || btn.Role != "button" || btn.Name != "搜索" {
		t.Errorf("AX 节点缺 ref/role/name: %+v", btn)
	}
	if btn.Box.Width != 100 || btn.Box.Height != 40 {
		t.Errorf("AX 节点包围盒未透传: %+v", btn.Box)
	}
	if box.Ref != 2 || box.Role != "textbox" {
		t.Errorf("textbox 节点异常: %+v", box)
	}
	if res.DomSummary == "" {
		t.Error("DOM 摘要通道缺失")
	}

	// 候选动作确定性推导：button→click，textbox→type 且输入以 %变量% 占位。
	if len(res.Candidates) != 2 {
		t.Fatalf("候选动作数 = %d, want 2: %+v", len(res.Candidates), res.Candidates)
	}
	if c := res.Candidates[0]; c.Action != recorder.ActionClick || c.Ref != 1 || c.Input != "" {
		t.Errorf("click 候选异常: %+v", c)
	}
	if c := res.Candidates[1]; c.Action != recorder.ActionTypeText || c.Ref != 2 || c.Input != "%搜索关键词%" {
		t.Errorf("type 候选未按 AX name 生成 %%变量%% 占位: %+v", c)
	}
}

// AX name 为空的可输入节点退化为通用 %text% 占位；link 推导 click 候选。
func TestObserveCandidatePlaceholderFallsBackToText(t *testing.T) {
	node := newFakeNode()
	node.axNodes = []*browsernode.AxNode{
		{Ref: &browsernode.ElementRef{Id: 7}, Role: "searchbox", Name: ""},
		{Ref: &browsernode.ElementRef{Id: 8}, Role: "link", Name: "帮助"},
		{Ref: &browsernode.ElementRef{Id: 9}, Role: "heading", Name: "标题"}, // 非交互角色不产候选
	}
	svc, _ := newTestService(t, node, &stubCrystallizer{})
	runID := mustCreateRun(t, svc)

	res, err := svc.Observe(context.Background(), runID)
	if err != nil {
		t.Fatalf("Observe: %v", err)
	}
	if len(res.Candidates) != 2 {
		t.Fatalf("候选动作数 = %d, want 2: %+v", len(res.Candidates), res.Candidates)
	}
	if c := res.Candidates[0]; c.Action != recorder.ActionTypeText || c.Input != "%text%" {
		t.Errorf("匿名输入框应占位 %%text%%: %+v", c)
	}
	if c := res.Candidates[1]; c.Action != recorder.ActionClick || c.Ref != 8 {
		t.Errorf("link 应推导 click 候选: %+v", c)
	}
}

// Scenario《多模态融合能力缺席时降级》：DOM 通道缺席（multimodal-sensing
// 未部署）时 observe 以原始通道成功返回，DOM 摘要为空串而非报错。
func TestObserveDegradesWhenDomSummaryAbsent(t *testing.T) {
	node := newFakeNode()
	node.domSummary = nil
	svc, _ := newTestService(t, node, &stubCrystallizer{})
	runID := mustCreateRun(t, svc)

	res, err := svc.Observe(context.Background(), runID)
	if err != nil {
		t.Fatalf("融合能力缺席时 observe 不应失败: %v", err)
	}
	if res.DomSummary != "" {
		t.Errorf("DOM 缺席时应降级为空串, got %q", res.DomSummary)
	}
	if len(res.Screenshot) == 0 || len(res.AxTree) == 0 {
		t.Error("原始通道（截图/AX）应照常返回")
	}
	if len(res.Candidates) == 0 {
		t.Error("候选动作应照常推导")
	}
}

// Scenario《observe 不产生 LLM 调用》运行时侧：一次 observe 对外只发生
// Snapshot 一次浏览器采集，无任何其它外呼（静态守护见 boundary_test.go）。
func TestObserveOnlyTouchesSnapshot(t *testing.T) {
	node := newFakeNode()
	svc, _ := newTestService(t, node, &stubCrystallizer{})
	runID := mustCreateRun(t, svc)

	if _, err := svc.Observe(context.Background(), runID); err != nil {
		t.Fatalf("Observe: %v", err)
	}
	calls := node.callNames()
	want := []string{"LaunchSession", "Snapshot"}
	if len(calls) != len(want) {
		t.Fatalf("调用序列 = %v, want %v", calls, want)
	}
	for i := range want {
		if calls[i] != want[i] {
			t.Fatalf("调用序列 = %v, want %v", calls, want)
		}
	}
}
