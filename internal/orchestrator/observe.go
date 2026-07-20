// observe.go 实现 observe 原语（explore-record-crystallize 任务 2.2）：
// 经 BrowserNode.Snapshot 返回多模态页面上下文与确定性推导的候选动作。
//
// 多模态融合（multimodal-sensing，M2）的替换点即本文件：当前以 Snapshot 原始
// 通道为最小实现，DOM 摘要等可选通道缺席时降级为空值而非报错；M2 落地后此处
// 换成融合引擎产物，observe 对外契约（截图+AX+DOM 最小集）不变。
package orchestrator

import (
	"context"
	"fmt"
	"sort"

	browsernode "github.com/WW-AI-Lab/Agent-RPA/api/proto"
	"github.com/WW-AI-Lab/Agent-RPA/internal/recorder"
	"github.com/WW-AI-Lab/Agent-RPA/internal/sensing"
)

// BoundingBox 是 AX 节点在截图坐标系中的包围盒（与截图同一 DPR）。
type BoundingBox struct {
	X      float64
	Y      float64
	Width  float64
	Height float64
}

// AxNodeView 是 observe 返回的 AX-tree 节点视图：ref 是后续 act 的目标句柄。
type AxNodeView struct {
	Ref            int64
	Role           string
	Name           string
	Box            BoundingBox
	SnapshotID     string
	Epoch          uint64
	SourceChannels []browsernode.SnapshotChannel
	Safety         browsernode.CandidateSafety
}

// CandidateAction 是从 AX 节点确定性推导的候选动作（零 LLM，纯规则）。
// 可变输入以 %变量% 占位呈现（spec：候选动作中的可变输入 SHALL 以 %变量% 占位）。
type CandidateAction struct {
	Action         recorder.ActionType
	Ref            int64
	SnapshotID     string
	Epoch          uint64
	SourceChannels []browsernode.SnapshotChannel
	Safety         browsernode.CandidateSafety
	// Input 仅 type 候选携带：%<AX name>% 占位，name 为空时退化为 %text%。
	Input string
}

// ObserveRequest 是 observe 的确定性采集声明。Channels 为空时使用工具面
// 默认通道 AX-tree + screenshot + DOM summary；OCR 只有显式请求并给出
// OcrRegions 时才会进入请求，避免隐式整页 OCR。
type ObserveRequest struct {
	Channels   []browsernode.SnapshotChannel
	OcrRegions []*browsernode.BoundingBox
}

// ObserveResult 是多模态页面上下文：截图 + AX-tree + DOM 摘要三通道，
// 外加候选动作列表。
type ObserveResult struct {
	Screenshot     []byte
	ScreenshotMime string
	AxTree         []AxNodeView
	// DomSummary 为可选通道：驱动/融合引擎缺席时为空串，不报错（降级语义）。
	DomSummary string
	// PageState 与 SafeCandidates 来自同一次 sensing.EvaluateSnapshot；上层
	// 不得从原始 AxTree 再推导安全性。
	PageState       *browsernode.PageState
	SafeCandidates  []AxNodeView
	MissingChannels []sensing.MissingChannel
	Diagnostics     []sensing.PerceptionDiagnostic
	OCR             []*browsernode.OcrText
	Network         []*browsernode.NetworkSignal
	Candidates      []CandidateAction
	NeedsHuman      bool
	Reason          string
	// TokenCost 冻结为 0：Observe 没有 cognition/LLM 接缝。
	TokenCost uint64
}

// Observe 采集当前页面的多模态上下文。采集本身 0 Token：唯一外部调用是
// BrowserNode.Snapshot，候选动作由 sensing 判定为 safe 的 AX 节点推导。
func (s *ExploreService) Observe(ctx context.Context, runID string) (*ObserveResult, error) {
	return s.ObserveWithRequest(ctx, runID, ObserveRequest{})
}

// ObserveWithRequest 把调用方声明的 channels 原样落实到 SnapshotRequest，
// 再以同一 request/response 调用确定性感知层。blocked/unknown/degraded/
// unstable 都失败关闭为 NeedsHuman，且不会产生可执行背景候选。
func (s *ExploreService) ObserveWithRequest(ctx context.Context, runID string, observeReq ObserveRequest) (*ObserveResult, error) {
	run, err := s.get(runID)
	if err != nil {
		return nil, err
	}
	run.mu.Lock()
	defer run.mu.Unlock()
	if run.state != RunActive {
		return nil, fmt.Errorf("orchestrator: run %s 处于 %s 状态，不能 observe", runID, run.state)
	}

	channels, err := normalizeObserveChannels(observeReq.Channels)
	if err != nil {
		return nil, err
	}
	req, resp, err := run.snapshotResponse(ctx, channels, observeReq.OcrRegions)
	if err != nil {
		return nil, fmt.Errorf("orchestrator: 快照采集失败: %w", err)
	}
	snap := resp.GetSnapshot()
	evaluation := sensing.EvaluateSnapshot(req, resp, sensing.EvaluationOptions{})
	run.rememberPageState(evaluation.PageState)
	run.rememberActionCandidates(evaluation.SafeCandidates)

	views := axViews(snap.GetAxTree())
	safeViews := axViews(evaluation.SafeCandidates)
	// ref 缓存只记可安全暴露的候选，避免后续录制给被遮罩背景 ref 补充
	// role/name 定位原料；动作本身的 stale/safety 强制属于后续 change。
	run.rememberAx(safeViews)

	shot := snap.GetScreenshot()
	result := &ObserveResult{
		Screenshot:     shot.GetData(),
		ScreenshotMime: shot.GetMimeType(),
		AxTree:         views,
		// proto 里 dom_summary 是 optional：缺席时 getter 返回空串，天然承载
		// "融合能力未部署则原始通道降级"的语义。
		DomSummary:      snap.GetDomSummary(),
		PageState:       evaluation.PageState,
		SafeCandidates:  safeViews,
		MissingChannels: append([]sensing.MissingChannel(nil), evaluation.MissingChannels...),
		Diagnostics:     append([]sensing.PerceptionDiagnostic(nil), evaluation.Diagnostics...),
		OCR:             append([]*browsernode.OcrText(nil), snap.GetOcr()...),
		Network:         append([]*browsernode.NetworkSignal(nil), snap.GetNetwork()...),
		Candidates:      deriveCandidates(safeViews),
		TokenCost:       evaluation.TokenCost,
	}
	result.NeedsHuman, result.Reason = pageStateNeedsHuman(evaluation.PageState)
	if result.NeedsHuman {
		// 即使未来 sensing 允许某类 modal 内候选，blocked/unknown 的通用
		// observe 工具仍稳定升级人工，不返回可执行候选。
		result.SafeCandidates = []AxNodeView{}
		result.Candidates = []CandidateAction{}
	}
	return result, nil
}

var defaultObserveChannels = []browsernode.SnapshotChannel{
	browsernode.SnapshotChannel_SNAPSHOT_CHANNEL_AX_TREE,
	browsernode.SnapshotChannel_SNAPSHOT_CHANNEL_SCREENSHOT,
	browsernode.SnapshotChannel_SNAPSHOT_CHANNEL_DOM_SUMMARY,
}

func normalizeObserveChannels(in []browsernode.SnapshotChannel) ([]browsernode.SnapshotChannel, error) {
	if len(in) == 0 {
		return append([]browsernode.SnapshotChannel(nil), defaultObserveChannels...), nil
	}
	set := map[browsernode.SnapshotChannel]bool{
		browsernode.SnapshotChannel_SNAPSHOT_CHANNEL_AX_TREE: true,
	}
	for _, channel := range in {
		switch channel {
		case browsernode.SnapshotChannel_SNAPSHOT_CHANNEL_AX_TREE,
			browsernode.SnapshotChannel_SNAPSHOT_CHANNEL_SCREENSHOT,
			browsernode.SnapshotChannel_SNAPSHOT_CHANNEL_DOM_SUMMARY,
			browsernode.SnapshotChannel_SNAPSHOT_CHANNEL_OCR,
			browsernode.SnapshotChannel_SNAPSHOT_CHANNEL_NETWORK:
			set[channel] = true
		default:
			return nil, fmt.Errorf("orchestrator: observe 含未知 Snapshot channel %d", channel)
		}
	}
	out := make([]browsernode.SnapshotChannel, 0, len(set))
	for channel := range set {
		out = append(out, channel)
	}
	sort.Slice(out, func(i, j int) bool { return out[i] < out[j] })
	return out, nil
}

func pageStateNeedsHuman(state *browsernode.PageState) (bool, string) {
	if state == nil {
		return true, "unknown"
	}
	if !state.GetBlocked() && state.GetStatus() == browsernode.PageStateStatus_PAGE_STATE_STATUS_READY {
		return false, ""
	}
	reason := state.GetPrimaryReason()
	if reason == "" {
		reason = "unknown"
	}
	return true, reason
}

// axViews 把契约层 AX 节点换算为 observe 视图。
func axViews(nodes []*browsernode.AxNode) []AxNodeView {
	views := make([]AxNodeView, 0, len(nodes))
	for _, n := range nodes {
		v := AxNodeView{
			Ref:            n.GetRef().GetId(),
			Role:           n.GetRole(),
			Name:           n.GetName(),
			SnapshotID:     n.GetSnapshotId(),
			Epoch:          n.GetEpoch(),
			SourceChannels: append([]browsernode.SnapshotChannel(nil), n.GetSourceChannels()...),
			Safety:         n.GetCandidateSafety(),
		}
		if box := n.GetBox(); box != nil {
			v.Box = BoundingBox{X: box.GetX(), Y: box.GetY(), Width: box.GetWidth(), Height: box.GetHeight()}
		}
		views = append(views, v)
	}
	return views
}

// deriveCandidates 按 AX 角色白名单推导候选动作：button/link→click，
// textbox/searchbox/combobox→type（输入占位）。规则表即全部逻辑，无任何
// 推理/打分——挑哪个候选是外部 Agent 的思考（I-6）。
func deriveCandidates(views []AxNodeView) []CandidateAction {
	var out []CandidateAction
	for _, v := range views {
		switch v.Role {
		case "button", "link":
			out = append(out, CandidateAction{Action: recorder.ActionClick, Ref: v.Ref,
				SnapshotID: v.SnapshotID, Epoch: v.Epoch, SourceChannels: append([]browsernode.SnapshotChannel(nil), v.SourceChannels...), Safety: v.Safety})
		case "textbox", "searchbox", "combobox":
			placeholder := "%text%"
			if v.Name != "" {
				placeholder = "%" + v.Name + "%"
			}
			out = append(out, CandidateAction{Action: recorder.ActionTypeText, Ref: v.Ref, Input: placeholder,
				SnapshotID: v.SnapshotID, Epoch: v.Epoch, SourceChannels: append([]browsernode.SnapshotChannel(nil), v.SourceChannels...), Safety: v.Safety})
		}
	}
	return out
}
