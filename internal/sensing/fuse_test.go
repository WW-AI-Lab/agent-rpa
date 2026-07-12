package sensing

import (
	"bytes"
	"encoding/json"
	"testing"

	browsernode "github.com/WW-AI-Lab/Agent-RPA/api/proto"
)

func fuseTestNode(id int64, role, name string, b *browsernode.BoundingBox) *browsernode.AxNode {
	return &browsernode.AxNode{Ref: &browsernode.ElementRef{Id: id}, Role: role, Name: name, Box: b}
}

// 高置信 scenario：候选 X（ref=1）AX+OCR+锚点三模态一致，候选 Y（ref=2）
// 仅 AX 单模态命中 → X 置信高于 Y 且排首位（spec「多模态一致产生高置信候选」）。
func TestFuseMultiModalAgreementRanksFirst(t *testing.T) {
	target := &TargetFeatures{
		Role:         "button",
		Name:         "提交",
		NearbyText:   "订单",
		AnchorBox:    fuseTestBox(100, 100, 200, 50),
		ContainerBox: fuseTestBox(0, 0, 1000, 1000),
	}
	snap := &browsernode.MultimodalSnapshot{
		AxTree: []*browsernode.AxNode{
			fuseTestNode(1, "button", "提交", fuseTestBox(100, 100, 200, 50)), // X：锚点位姿匹配、邻近 OCR span
			fuseTestNode(2, "button", "提交", fuseTestBox(700, 800, 200, 50)), // Y：仅 AX 命中，空间上远离
		},
		Ocr: []*browsernode.OcrText{{Text: "订单", Box: fuseTestBox(320, 100, 60, 50)}},
	}

	res, err := NewDeterministicFuser().Fuse(target, snap)
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Candidates) != 2 {
		t.Fatalf("应有 2 个候选，got %d", len(res.Candidates))
	}
	x, y := res.Candidates[0], res.Candidates[1]
	if x.Ref.Id != 1 {
		t.Fatalf("三模态一致的候选应排首位，got ref=%d", x.Ref.Id)
	}
	if x.Confidence <= y.Confidence {
		t.Errorf("X 置信 %v 应高于单模态候选 Y %v", x.Confidence, y.Confidence)
	}
	// Y 仅 AX 命中：conf = 0.40×1.0，无一致性加成。
	if !fuseApproxEq(y.Confidence, fuseWeightAX) {
		t.Errorf("Y 置信应为 AX 单模态权重 %v，got %v", fuseWeightAX, y.Confidence)
	}
	for _, m := range []Modality{ModalityAX, ModalityOCR, ModalityAnchor} {
		if x.ModalityScores[m] <= 0 {
			t.Errorf("X 的 %s 模态得分应非零，got %v", m, x.ModalityScores[m])
		}
	}
	if _, ok := x.ModalityScores[ModalityDOM]; ok {
		t.Errorf("DOM 特征缺省时 ModalityScores 不应含 dom 键")
	}
	if len(res.Conflicts) != 0 {
		t.Errorf("模态一致时不应有冲突标注，got %v", res.Conflicts)
	}
}

// 冲突 scenario：AX 最高分指向 A（ref=1），OCR 与锚点指向 B（ref=2）→
// 两候选置信被降、Conflicts 标注正确（spec「模态冲突降置信并标注」）。
func TestFuseConflictLowersConfidenceAndAnnotates(t *testing.T) {
	target := &TargetFeatures{
		Role:         "button",
		Name:         "提交",
		NearbyText:   "订单",
		AnchorBox:    fuseTestBox(100, 100, 200, 50),
		ContainerBox: fuseTestBox(0, 0, 1000, 1000),
	}
	snap := &browsernode.MultimodalSnapshot{
		AxTree: []*browsernode.AxNode{
			fuseTestNode(1, "button", "提交", fuseTestBox(700, 800, 200, 50)), // A：仅 AX 命中
			fuseTestNode(2, "button", "结算", fuseTestBox(100, 100, 200, 50)), // B：OCR+锚点命中，AX name 不匹配
		},
		Ocr: []*browsernode.OcrText{{Text: "订单", Box: fuseTestBox(320, 100, 60, 50)}},
	}

	res, err := NewDeterministicFuser().Fuse(target, snap)
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Conflicts) != 2 {
		t.Fatalf("应有 2 条冲突（AX↔OCR、AX↔Anchor），got %d: %v", len(res.Conflicts), res.Conflicts)
	}
	wantConflicts := []Conflict{
		{ModalityA: ModalityAX, CandidateA: &browsernode.ElementRef{Id: 1}, ModalityB: ModalityOCR, CandidateB: &browsernode.ElementRef{Id: 2}},
		{ModalityA: ModalityAX, CandidateA: &browsernode.ElementRef{Id: 1}, ModalityB: ModalityAnchor, CandidateB: &browsernode.ElementRef{Id: 2}},
	}
	for i, want := range wantConflicts {
		got := res.Conflicts[i]
		if got.ModalityA != want.ModalityA || got.ModalityB != want.ModalityB ||
			got.CandidateA.Id != want.CandidateA.Id || got.CandidateB.Id != want.CandidateB.Id {
			t.Errorf("冲突 %d 标注错误: got %+v, want %+v", i, got, want)
		}
	}

	byID := map[int64]ScoredCandidate{}
	for _, c := range res.Candidates {
		byID[c.Ref.Id] = c
	}
	// A 仅 AX 命中：conf = 0.40×1.0 ×惩罚 0.7 = 0.28（每候选只惩罚一次）。
	if !fuseApproxEq(byID[1].Confidence, fuseWeightAX*fuseConflictPenalty) {
		t.Errorf("A 置信应为 %v，got %v", fuseWeightAX*fuseConflictPenalty, byID[1].Confidence)
	}
	// B：OCR+锚点两模态 → 加成 ×1.1 后再 ×惩罚 0.7（用结果携带的原始
	// 模态得分复算，同时验证 ModalityScores 的可观测性）。
	b := byID[2]
	wantB := (fuseWeightOCR*b.ModalityScores[ModalityOCR] + fuseWeightAnchor*b.ModalityScores[ModalityAnchor]) *
		(1 + fuseAgreementBonusStep) * fuseConflictPenalty
	if !fuseApproxEq(b.Confidence, wantB) {
		t.Errorf("B 置信应为 %v（含加成与惩罚），got %v", wantB, b.Confidence)
	}
}

// 同输入同输出 scenario：连续调用两次，确定性序列化（json.Marshal 对
// map 键排序）后逐字节相等，且候选顺序与置信逐项一致（I-4）。
func TestFuseDeterministicSameInputSameOutput(t *testing.T) {
	domSummary := "[ref=1] data-testid=\"submit\" type=\"button\"\n" +
		"[ref=2] data-testid=\"pay\" type=\"button\"\n"
	target := &TargetFeatures{
		Role:          "button",
		Name:          "提交",
		NearbyText:    "订单",
		AnchorBox:     fuseTestBox(100, 100, 200, 50),
		ContainerBox:  fuseTestBox(0, 0, 1000, 1000),
		DOMAttributes: map[string]string{"data-testid": "submit", "type": "button"},
	}
	snap := &browsernode.MultimodalSnapshot{
		AxTree: []*browsernode.AxNode{
			fuseTestNode(1, "button", "提交", fuseTestBox(700, 800, 200, 50)),
			fuseTestNode(2, "button", "结算", fuseTestBox(100, 100, 200, 50)),
			fuseTestNode(3, "link", "帮助", fuseTestBox(400, 400, 80, 30)),
		},
		DomSummary: &domSummary,
		Ocr:        []*browsernode.OcrText{{Text: "订单", Box: fuseTestBox(320, 100, 60, 50)}},
	}

	fuser := NewDeterministicFuser()
	r1, err := fuser.Fuse(target, snap)
	if err != nil {
		t.Fatal(err)
	}
	r2, err := fuser.Fuse(target, snap)
	if err != nil {
		t.Fatal(err)
	}

	j1, err := json.Marshal(r1)
	if err != nil {
		t.Fatal(err)
	}
	j2, err := json.Marshal(r2)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(j1, j2) {
		t.Fatalf("双跑序列化不一致：\n%s\n%s", j1, j2)
	}

	if len(r1.Candidates) != len(r2.Candidates) {
		t.Fatalf("双跑候选数不一致：%d vs %d", len(r1.Candidates), len(r2.Candidates))
	}
	for i := range r1.Candidates {
		if r1.Candidates[i].Ref.Id != r2.Candidates[i].Ref.Id {
			t.Errorf("第 %d 位候选不一致：%d vs %d", i, r1.Candidates[i].Ref.Id, r2.Candidates[i].Ref.Id)
		}
		if r1.Candidates[i].Confidence != r2.Candidates[i].Confidence {
			t.Errorf("第 %d 位置信不一致：%v vs %v", i, r1.Candidates[i].Confidence, r2.Candidates[i].Confidence)
		}
	}
}

// 并列稳定排序：两个各模态得分完全相同的候选按 ElementRef.Id 升序
// （输入顺序刻意倒置以证明与 AxTree 顺序无关）。
func TestFuseTieBreaksByElementRefAscending(t *testing.T) {
	target := &TargetFeatures{Role: "button", Name: "提交"}
	snap := &browsernode.MultimodalSnapshot{
		AxTree: []*browsernode.AxNode{
			fuseTestNode(42, "button", "提交", nil),
			fuseTestNode(7, "button", "提交", nil),
		},
	}

	res, err := NewDeterministicFuser().Fuse(target, snap)
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Candidates) != 2 {
		t.Fatalf("应有 2 个候选，got %d", len(res.Candidates))
	}
	if res.Candidates[0].Ref.Id != 7 || res.Candidates[1].Ref.Id != 42 {
		t.Errorf("并列应按 Id 升序 [7,42]，got [%d,%d]",
			res.Candidates[0].Ref.Id, res.Candidates[1].Ref.Id)
	}
	if res.Candidates[0].Confidence != res.Candidates[1].Confidence {
		t.Errorf("构造用例两候选置信应相等：%v vs %v",
			res.Candidates[0].Confidence, res.Candidates[1].Confidence)
	}
}

func TestFuseNilInputsError(t *testing.T) {
	f := NewDeterministicFuser()
	if _, err := f.Fuse(nil, &browsernode.MultimodalSnapshot{}); err == nil {
		t.Error("nil target 应返回错误")
	}
	if _, err := f.Fuse(&TargetFeatures{}, nil); err == nil {
		t.Error("nil snapshot 应返回错误")
	}
}

// 全部特征为零值 → 全模态缺省 → 空结果不报错（是否升级由上层决定）。
func TestFuseEmptyFeaturesYieldsEmptyResult(t *testing.T) {
	snap := &browsernode.MultimodalSnapshot{
		AxTree: []*browsernode.AxNode{fuseTestNode(1, "button", "提交", fuseTestBox(0, 0, 10, 10))},
	}
	res, err := NewDeterministicFuser().Fuse(&TargetFeatures{}, snap)
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Candidates) != 0 || len(res.Conflicts) != 0 {
		t.Errorf("空特征应产出空结果，got %+v", res)
	}
}

// OCR 无匹配 span → OCR 模态缺省：不加分、不出现在 ModalityScores、不判冲突。
func TestFuseOCRModalityAbsentWhenNoSpanMatches(t *testing.T) {
	target := &TargetFeatures{Role: "button", Name: "提交", NearbyText: "不存在的文本"}
	snap := &browsernode.MultimodalSnapshot{
		AxTree: []*browsernode.AxNode{fuseTestNode(1, "button", "提交", fuseTestBox(100, 100, 200, 50))},
		Ocr:    []*browsernode.OcrText{{Text: "订单", Box: fuseTestBox(320, 100, 60, 50)}},
	}
	res, err := NewDeterministicFuser().Fuse(target, snap)
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Candidates) != 1 {
		t.Fatalf("应有 1 个 AX 命中候选，got %d", len(res.Candidates))
	}
	if _, ok := res.Candidates[0].ModalityScores[ModalityOCR]; ok {
		t.Error("无匹配 span 时 ModalityScores 不应含 ocr 键")
	}
	if !fuseApproxEq(res.Candidates[0].Confidence, fuseWeightAX) {
		t.Errorf("置信应仅为 AX 权重 %v，got %v", fuseWeightAX, res.Candidates[0].Confidence)
	}
}

// dom_summary 无 [ref=N] 展平格式 → DOM 模态缺省不参与。
func TestFuseDOMModalityAbsentWithoutRefFormat(t *testing.T) {
	prose := "a plain textual dom summary without flattened ref lines"
	target := &TargetFeatures{
		Role:          "button",
		Name:          "提交",
		DOMAttributes: map[string]string{"data-testid": "submit"},
	}
	snap := &browsernode.MultimodalSnapshot{
		AxTree:     []*browsernode.AxNode{fuseTestNode(1, "button", "提交", fuseTestBox(0, 0, 10, 10))},
		DomSummary: &prose,
	}
	res, err := NewDeterministicFuser().Fuse(target, snap)
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Candidates) != 1 {
		t.Fatalf("应有 1 个候选，got %d", len(res.Candidates))
	}
	if _, ok := res.Candidates[0].ModalityScores[ModalityDOM]; ok {
		t.Error("dom_summary 非展平格式时 ModalityScores 不应含 dom 键")
	}
}

// DOM 单模态：解析 [ref=N] 行属性并按命中比例给分；零证据候选不进结果。
func TestFuseDOMOnlyScoring(t *testing.T) {
	domSummary := "[ref=1] data-testid=\"submit-btn\" type=\"button\"\n" +
		"[ref=2] data-testid=\"cancel-btn\"\n"
	target := &TargetFeatures{DOMAttributes: map[string]string{"data-testid": "submit-btn"}}
	snap := &browsernode.MultimodalSnapshot{
		AxTree: []*browsernode.AxNode{
			fuseTestNode(1, "button", "提交", fuseTestBox(0, 0, 10, 10)),
			fuseTestNode(2, "button", "取消", fuseTestBox(20, 0, 10, 10)),
		},
		DomSummary: &domSummary,
	}
	res, err := NewDeterministicFuser().Fuse(target, snap)
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Candidates) != 1 || res.Candidates[0].Ref.Id != 1 {
		t.Fatalf("仅 ref=1 命中 DOM 属性应入结果，got %+v", res.Candidates)
	}
	if !fuseApproxEq(res.Candidates[0].Confidence, fuseWeightDOM) {
		t.Errorf("DOM 单模态全命中置信应为 %v，got %v", fuseWeightDOM, res.Candidates[0].Confidence)
	}
}
