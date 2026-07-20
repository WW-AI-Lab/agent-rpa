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
	if res.PageState.GetStatus() != browsernode.PageStateStatus_PAGE_STATE_STATUS_READY || res.PageState.GetSnapshotId() == "" || res.PageState.GetEpoch() == 0 {
		t.Fatalf("PageState 未归一化为可追踪 ready 状态: %+v", res.PageState)
	}
	if res.NeedsHuman || res.TokenCost != 0 || len(res.SafeCandidates) != 2 {
		t.Fatalf("ready observe 安全投影异常: needs_human=%v token=%d safe=%d", res.NeedsHuman, res.TokenCost, len(res.SafeCandidates))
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

// 调用方 channels 必须真实进入 SnapshotRequest；AX 作为协议恒必含通道自动
// 加入，未请求 screenshot 不得仅做返回后裁剪。
func TestObserveWithRequestPassesChannelsToBrowserNode(t *testing.T) {
	node := newFakeNode()
	svc, _ := newTestService(t, node, &stubCrystallizer{})
	runID := mustCreateRun(t, svc)

	res, err := svc.ObserveWithRequest(context.Background(), runID, ObserveRequest{
		Channels: []browsernode.SnapshotChannel{browsernode.SnapshotChannel_SNAPSHOT_CHANNEL_DOM_SUMMARY},
	})
	if err != nil {
		t.Fatalf("ObserveWithRequest: %v", err)
	}
	if len(node.snapshotReqs) != 1 {
		t.Fatalf("Snapshot 请求数 = %d, want 1", len(node.snapshotReqs))
	}
	got := node.snapshotReqs[0].GetChannels()
	want := []browsernode.SnapshotChannel{
		browsernode.SnapshotChannel_SNAPSHOT_CHANNEL_AX_TREE,
		browsernode.SnapshotChannel_SNAPSHOT_CHANNEL_DOM_SUMMARY,
	}
	if len(got) != len(want) || got[0] != want[0] || got[1] != want[1] {
		t.Fatalf("SnapshotRequest.channels = %v, want %v", got, want)
	}
	if len(res.Screenshot) != 0 || res.DomSummary == "" || res.NeedsHuman {
		t.Fatalf("按需采集结果异常: %+v", res)
	}
}

// blocker/unknown 在 orchestrator 层稳定标为 NeedsHuman，并清空安全候选。
func TestObserveBlockerFailsClosed(t *testing.T) {
	node := newFakeNode()
	node.blockerKind = browsernode.BlockerKind_BLOCKER_KIND_LOGIN_REQUIRED
	svc, _ := newTestService(t, node, &stubCrystallizer{})
	runID := mustCreateRun(t, svc)

	res, err := svc.Observe(context.Background(), runID)
	if err != nil {
		t.Fatalf("Observe: %v", err)
	}
	if !res.NeedsHuman || res.Reason != "login_required" || !res.PageState.GetBlocked() {
		t.Fatalf("登录 blocker 未稳定升级: %+v", res)
	}
	if len(res.Candidates) != 0 || len(res.SafeCandidates) != 0 {
		t.Fatalf("阻断态仍暴露可执行候选: %+v", res.Candidates)
	}
	if res.TokenCost != 0 {
		t.Fatalf("blocker 分类 token_cost=%d, want 0", res.TokenCost)
	}
}

// AX name 为空的可输入节点退化为通用 %text% 占位；link 推导 click 候选。
func TestObserveCandidatePlaceholderFallsBackToText(t *testing.T) {
	node := newFakeNode()
	node.axNodes = []*browsernode.AxNode{
		{Ref: &browsernode.ElementRef{Id: 7}, Role: "searchbox", Name: "", Box: &browsernode.BoundingBox{X: 1, Y: 1, Width: 10, Height: 10}},
		{Ref: &browsernode.ElementRef{Id: 8}, Role: "link", Name: "帮助", Box: &browsernode.BoundingBox{X: 1, Y: 20, Width: 10, Height: 10}},
		{Ref: &browsernode.ElementRef{Id: 9}, Role: "heading", Name: "标题", Box: &browsernode.BoundingBox{X: 1, Y: 40, Width: 10, Height: 10}}, // 非交互角色不产候选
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

// delta scenario《通道缺失不伪装成功》：显式请求 DOM 而 driver 返回 error
// 时，observe 标记缺失并失败关闭，不再从 legacy AX 乐观生成候选。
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
	if !res.NeedsHuman || res.Reason != "unknown" {
		t.Fatalf("DOM 缺失应稳定升级 unknown: %+v", res)
	}
	if len(res.Candidates) != 0 || len(res.SafeCandidates) != 0 {
		t.Fatalf("degraded 状态不得暴露可执行候选: %+v", res.Candidates)
	}
	if len(res.MissingChannels) != 1 || res.MissingChannels[0].Channel != browsernode.SnapshotChannel_SNAPSHOT_CHANNEL_DOM_SUMMARY {
		t.Fatalf("missing_channels 未指出 DOM: %+v", res.MissingChannels)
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
