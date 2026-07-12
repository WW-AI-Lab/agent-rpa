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

	browsernode "github.com/WW-AI-Lab/Agent-RPA/api/proto"
	"github.com/WW-AI-Lab/Agent-RPA/internal/recorder"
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
	Ref  int64
	Role string
	Name string
	Box  BoundingBox
}

// CandidateAction 是从 AX 节点确定性推导的候选动作（零 LLM，纯规则）。
// 可变输入以 %变量% 占位呈现（spec：候选动作中的可变输入 SHALL 以 %变量% 占位）。
type CandidateAction struct {
	Action recorder.ActionType
	Ref    int64
	// Input 仅 type 候选携带：%<AX name>% 占位，name 为空时退化为 %text%。
	Input string
}

// ObserveResult 是多模态页面上下文：截图 + AX-tree + DOM 摘要三通道，
// 外加候选动作列表。
type ObserveResult struct {
	Screenshot     []byte
	ScreenshotMime string
	AxTree         []AxNodeView
	// DomSummary 为可选通道：驱动/融合引擎缺席时为空串，不报错（降级语义）。
	DomSummary string
	Candidates []CandidateAction
}

// Observe 采集当前页面的多模态上下文。采集本身 0 Token：唯一外部调用是
// BrowserNode.Snapshot，候选动作由 AX 角色规则推导。
func (s *ExploreService) Observe(ctx context.Context, runID string) (*ObserveResult, error) {
	run, err := s.get(runID)
	if err != nil {
		return nil, err
	}
	run.mu.Lock()
	defer run.mu.Unlock()
	if run.state != RunActive {
		return nil, fmt.Errorf("orchestrator: run %s 处于 %s 状态，不能 observe", runID, run.state)
	}

	snap, err := run.snapshot(ctx)
	if err != nil {
		return nil, fmt.Errorf("orchestrator: 快照采集失败: %w", err)
	}

	views := axViews(snap.GetAxTree())
	run.rememberAx(views)

	shot := snap.GetScreenshot()
	return &ObserveResult{
		Screenshot:     shot.GetData(),
		ScreenshotMime: shot.GetMimeType(),
		AxTree:         views,
		// proto 里 dom_summary 是 optional：缺席时 getter 返回空串，天然承载
		// "融合能力未部署则原始通道降级"的语义。
		DomSummary: snap.GetDomSummary(),
		Candidates: deriveCandidates(views),
	}, nil
}

// axViews 把契约层 AX 节点换算为 observe 视图。
func axViews(nodes []*browsernode.AxNode) []AxNodeView {
	views := make([]AxNodeView, 0, len(nodes))
	for _, n := range nodes {
		v := AxNodeView{
			Ref:  n.GetRef().GetId(),
			Role: n.GetRole(),
			Name: n.GetName(),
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
			out = append(out, CandidateAction{Action: recorder.ActionClick, Ref: v.Ref})
		case "textbox", "searchbox", "combobox":
			placeholder := "%text%"
			if v.Name != "" {
				placeholder = "%" + v.Name + "%"
			}
			out = append(out, CandidateAction{Action: recorder.ActionTypeText, Ref: v.Ref, Input: placeholder})
		}
	}
	return out
}
