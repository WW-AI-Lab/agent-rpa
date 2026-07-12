// l1_axdiff_test.go 覆盖 DOM/AX 子树 diff 等价元素查找 scenario
// （tasks 3.2）：挪位找回、改名经邻域重叠找回、与融合候选合并去重
// （融合置信优先）、确定性排序，以及经 runL1 的两路并联端到端。
package selfheal

import (
	"context"
	"strings"
	"testing"

	browsernode "github.com/WW-AI-Lab/Agent-RPA/api/proto"
	"github.com/WW-AI-Lab/Agent-RPA/internal/sensing"
)

func axNode(id int64, role, name string, x, y, w, h float64) *browsernode.AxNode {
	return &browsernode.AxNode{
		Ref:  &browsernode.ElementRef{Id: id},
		Role: role,
		Name: name,
		Box:  &browsernode.BoundingBox{X: x, Y: y, Width: w, Height: h},
	}
}

// l1OldSnap 是失败步缓存的 AX 子树：目标按钮 + 三个近邻（邻域签名锚）。
func l1OldSnap() *browsernode.MultimodalSnapshot {
	return &browsernode.MultimodalSnapshot{AxTree: []*browsernode.AxNode{
		axNode(1, "button", "确认", 100, 100, 80, 30), // 目标
		axNode(2, "textbox", "收件人", 100, 40, 200, 30),
		axNode(3, "link", "帮助", 300, 100, 40, 20),
		axNode(4, "checkbox", "同意条款", 100, 160, 20, 20),
	}}
}

func l1Target() *sensing.TargetFeatures {
	return &sensing.TargetFeatures{Role: "button", Name: "确认"}
}

func TestAxDiffMovedElementFound(t *testing.T) {
	// 挪位：class/id 怎么变 diff 都不看——同 role/name 在新快照存在且
	// 位置移动即等价候选（spec「改 class/id 后 L1 恢复」的 diff 侧）。
	newSnap := &browsernode.MultimodalSnapshot{AxTree: []*browsernode.AxNode{
		axNode(11, "button", "确认", 100, 400, 80, 30), // 目标移到页面下方
		axNode(12, "textbox", "收件人", 100, 40, 200, 30),
	}}

	got := axDiffCandidates(l1Target(), l1OldSnap(), newSnap)
	if len(got) != 1 {
		t.Fatalf("候选数 = %d，want 1：%+v", len(got), got)
	}
	if got[0].Ref.Id != 11 || got[0].Confidence != axDiffMovedConfidence {
		t.Fatalf("候选 = %+v，want Id 11、置信 %v", got[0], axDiffMovedConfidence)
	}
}

func TestAxDiffSamePositionNotCandidate(t *testing.T) {
	// 位置未变的同名节点交给融合原语认领（AX 特征原样命中），diff 只
	// 认领"确实移动了"的节点，不重复产出。
	newSnap := &browsernode.MultimodalSnapshot{AxTree: []*browsernode.AxNode{
		axNode(11, "button", "确认", 100, 100, 80, 30), // 原位
	}}
	if got := axDiffCandidates(l1Target(), l1OldSnap(), newSnap); len(got) != 0 {
		t.Fatalf("原位节点不应成为 diff 候选：%+v", got)
	}
}

func TestAxDiffRenamedElementFoundByNeighborhood(t *testing.T) {
	newSnap := &browsernode.MultimodalSnapshot{AxTree: []*browsernode.AxNode{
		// 改名：原位、周围环境不变，仅 name 变了。
		axNode(21, "button", "提交订单", 100, 100, 80, 30),
		axNode(22, "textbox", "收件人", 100, 40, 200, 30),
		axNode(23, "link", "帮助", 300, 100, 40, 20),
		axNode(24, "checkbox", "同意条款", 100, 160, 20, 20),
		// 远处的同 role 异名节点：其邻域是另一簇签名，不得被误认。
		axNode(25, "button", "删除账户", 800, 800, 80, 30),
		axNode(26, "heading", "危险操作", 800, 740, 200, 30),
		axNode(27, "text", "此操作不可撤销", 800, 860, 200, 20),
		axNode(28, "link", "了解更多", 900, 800, 60, 20),
		axNode(29, "checkbox", "我已知晓", 700, 800, 20, 20),
	}}

	got := axDiffCandidates(l1Target(), l1OldSnap(), newSnap)
	if len(got) != 1 {
		t.Fatalf("候选数 = %d，want 仅邻域重叠的改名节点：%+v", len(got), got)
	}
	if got[0].Ref.Id != 21 || got[0].Confidence != axDiffRenamedConfidence {
		t.Fatalf("候选 = %+v，want Id 21、置信 %v", got[0], axDiffRenamedConfidence)
	}
	if axDiffRenamedConfidence >= axDiffMovedConfidence {
		t.Fatal("改名证据弱于挪位，置信常量必须严格更低")
	}
}

func TestAxDiffNoAnchorReturnsEmpty(t *testing.T) {
	newSnap := &browsernode.MultimodalSnapshot{AxTree: []*browsernode.AxNode{
		axNode(11, "button", "确认", 100, 400, 80, 30),
	}}

	// old 快照缺失：diff 以旧快照存在性为锚，无锚不猜测（不报错）。
	if got := axDiffCandidates(l1Target(), nil, newSnap); got != nil {
		t.Fatalf("old 缺失应返回空：%+v", got)
	}
	// target 无 Role 特征：old 目标无从定位。
	if got := axDiffCandidates(&sensing.TargetFeatures{}, l1OldSnap(), newSnap); got != nil {
		t.Fatalf("无 Role 特征应返回空：%+v", got)
	}
	// old 中找不到目标节点。
	if got := axDiffCandidates(&sensing.TargetFeatures{Role: "button", Name: "不存在"}, l1OldSnap(), newSnap); got != nil {
		t.Fatalf("old 无目标应返回空：%+v", got)
	}
}

func TestAxDiffDeterministicOrder(t *testing.T) {
	// 两个同置信挪位候选：并列按 Id 升序（全序，I-4 确定性）。
	newSnap := &browsernode.MultimodalSnapshot{AxTree: []*browsernode.AxNode{
		axNode(42, "button", "确认", 100, 400, 80, 30),
		axNode(17, "button", "确认", 500, 100, 80, 30),
	}}
	got := axDiffCandidates(l1Target(), l1OldSnap(), newSnap)
	if len(got) != 2 || got[0].Ref.Id != 17 || got[1].Ref.Id != 42 {
		t.Fatalf("排序 = %+v，want Id 17 在前、42 在后", got)
	}
}

func TestMergeCandidatesDedupFusionWins(t *testing.T) {
	fused := []sensing.ScoredCandidate{l1Cand(11, "button", "确认", 0.9)}
	diff := []sensing.ScoredCandidate{
		l1Cand(11, "button", "确认", axDiffMovedConfidence),     // 与融合同 Id
		l1Cand(12, "button", "提交订单", axDiffRenamedConfidence), // diff 独有
	}

	got := mergeCandidates(fused, diff)
	if len(got) != 2 {
		t.Fatalf("合并后候选数 = %d，want 2（同 Id 去重）：%+v", len(got), got)
	}
	// 同 Id 保留融合置信（多模态交叉印证的信息量高于 diff 保守常量）。
	if got[0].Ref.Id != 11 || got[0].Confidence != 0.9 {
		t.Fatalf("got[0] = %+v，want Id 11 置信 0.9（融合值）", got[0])
	}
	if got[1].Ref.Id != 12 || got[1].Confidence != axDiffRenamedConfidence {
		t.Fatalf("got[1] = %+v", got[1])
	}

	// diff 为空直接透传（不重排融合原语已保证的全序）。
	if again := mergeCandidates(fused, nil); len(again) != 1 || again[0].Ref.Id != 11 {
		t.Fatalf("空 diff 合并 = %+v", again)
	}
}

// ---------------------------------------------------------------------------
// 经 runL1 的两路并联端到端（融合空集时 diff 是唯一候选来源）
// ---------------------------------------------------------------------------

// l1DiffFailure 的缓存快照 = 旧 AX 子树（diff 的 old 锚）。
func l1DiffFailure() *StepFailure {
	f := l1Failure()
	f.Snapshot = l1OldSnap()
	return f
}

func TestRunL1DiffMovedRecovery(t *testing.T) {
	// 挪位后 diff 找回：生成表达 role=button name=确认 与束内 ax 成员同
	// (kind,value) → 束内命中 → BuildPromotion。
	newSnap := &browsernode.MultimodalSnapshot{AxTree: []*browsernode.AxNode{
		axNode(11, "button", "确认", 100, 400, 80, 30),
	}}
	fuser := &l1FakeFuser{res: l1Fusion()} // 融合空集，候选全靠 diff
	verifier := &l1FakeVerifier{hitValues: map[string]bool{"role=button name=确认": true}}
	plans := &l1FakePlans{}
	c := l1Coordinator(Deps{
		Fuser:     fuser,
		Verifier:  verifier,
		Plans:     plans,
		Snapshots: &l1FakeSnapshots{snap: newSnap},
	})

	out, err := c.runL1(context.Background(), l1DiffFailure())
	if err != nil {
		t.Fatalf("runL1 err = %v", err)
	}
	if len(plans.promotions) != 1 || len(plans.replacements) != 0 {
		t.Fatalf("计划调用 = (promo %d, repl %d)，want 束内命中走 Promotion", len(plans.promotions), len(plans.replacements))
	}
	if out.HitLocator.Value != "role=button name=确认" {
		t.Fatalf("HitLocator = %+v", out.HitLocator)
	}
	if c.HealTokens() != 0 {
		t.Fatalf("HealTokens = %d，want 0（I-4）", c.HealTokens())
	}
}

func TestRunL1DiffRenamedRecovery(t *testing.T) {
	// 改名后 diff 找回：新表达不在束内 → BuildReplacement 新增。
	newSnap := &browsernode.MultimodalSnapshot{AxTree: []*browsernode.AxNode{
		axNode(21, "button", "提交订单", 100, 100, 80, 30),
		axNode(22, "textbox", "收件人", 100, 40, 200, 30),
		axNode(23, "link", "帮助", 300, 100, 40, 20),
		axNode(24, "checkbox", "同意条款", 100, 160, 20, 20),
	}}
	fuser := &l1FakeFuser{res: l1Fusion()}
	verifier := &l1FakeVerifier{hitValues: map[string]bool{"role=button name=提交订单": true}}
	plans := &l1FakePlans{}
	c := l1Coordinator(Deps{
		Fuser:     fuser,
		Verifier:  verifier,
		Plans:     plans,
		Snapshots: &l1FakeSnapshots{snap: newSnap},
	})

	out, err := c.runL1(context.Background(), l1DiffFailure())
	if err != nil {
		t.Fatalf("runL1 err = %v", err)
	}
	if len(plans.replacements) != 1 || len(plans.promotions) != 0 {
		t.Fatalf("计划调用 = (repl %d, promo %d)，want 束外新表达走 Replacement", len(plans.replacements), len(plans.promotions))
	}
	if got := plans.replacements[0]; len(got) != 1 || got[0].Value != "role=button name=提交订单" || got[0].Rank != 0 {
		t.Fatalf("BuildReplacement 入参 = %+v（rank 应置 0 由 locator 侧赋梯度先验）", got)
	}
	if !strings.Contains(out.Change, "L1 束外恢复") {
		t.Fatalf("Change = %q", out.Change)
	}
}
