package locator

import (
	"testing"

	"github.com/WW-AI-Lab/Agent-RPA/pkg/skillpkg"
)

// TestPriorGradientInequality 覆盖 spec「先验满足韧性梯度不等式」scenario：
// prior(ax) ≥ prior(attr) > prior(css) = prior(xpath) > prior(visual)，
// visual 与 text 同为兜底档，全部 ∈ [0,1]。
func TestPriorGradientInequality(t *testing.T) {
	prior := func(k skillpkg.LocatorKind) float64 {
		t.Helper()
		r, ok := PriorRank(k)
		if !ok {
			t.Fatalf("PriorRank(%s) 缺失定义", k)
		}
		return r
	}

	ax := prior(skillpkg.LocatorAX)
	attr := prior(skillpkg.LocatorAttr)
	css := prior(skillpkg.LocatorCSS)
	xpath := prior(skillpkg.LocatorXPath)
	visual := prior(skillpkg.LocatorVisual)
	text := prior(skillpkg.LocatorText)

	if !(ax >= attr) {
		t.Errorf("prior(ax)=%v 必须 ≥ prior(attr)=%v", ax, attr)
	}
	if !(attr > css) {
		t.Errorf("prior(attr)=%v 必须 > prior(css)=%v", attr, css)
	}
	if css != xpath {
		t.Errorf("prior(css)=%v 与 prior(xpath)=%v 必须同档", css, xpath)
	}
	if !(xpath > visual) {
		t.Errorf("prior(xpath)=%v 必须 > prior(visual)=%v", xpath, visual)
	}
	if visual != text {
		t.Errorf("prior(visual)=%v 与 prior(text)=%v 必须同为兜底档", visual, text)
	}
	for _, k := range AllKinds {
		if r := mustPrior(t, k); r < 0 || r > 1 {
			t.Errorf("prior(%s)=%v 越界 [0,1]", k, r)
		}
	}
}

func mustPrior(t *testing.T, k skillpkg.LocatorKind) float64 {
	t.Helper()
	r, ok := PriorRank(k)
	if !ok {
		t.Fatalf("PriorRank(%s) 缺失定义", k)
	}
	return r
}

// TestPriorUnknownKind 守护未知 kind 的显式失败语义（穷举 + 报错，design 可维护性）。
func TestPriorUnknownKind(t *testing.T) {
	if _, ok := PriorRank(skillpkg.LocatorKind("magic")); ok {
		t.Error("未知 kind 不得返回先验")
	}
	if _, ok := KindOrder(skillpkg.LocatorKind("magic")); ok {
		t.Error("未知 kind 不得返回梯度序")
	}
}

// TestKindOrderTotalOrder 守护并列决胜全序：六 kind 位置互异且按梯度降序排列。
func TestKindOrderTotalOrder(t *testing.T) {
	seen := map[int]skillpkg.LocatorKind{}
	prevOrder := -1
	prevRank := 2.0
	for _, k := range AllKinds {
		o, ok := KindOrder(k)
		if !ok {
			t.Fatalf("KindOrder(%s) 缺失定义", k)
		}
		if dup, exists := seen[o]; exists {
			t.Errorf("kind %s 与 %s 的全序位置冲突: %d", k, dup, o)
		}
		seen[o] = k
		if o <= prevOrder {
			t.Errorf("AllKinds 声明序与全序不一致: %s 位置 %d ≤ 前驱 %d", k, o, prevOrder)
		}
		prevOrder = o
		if r := mustPrior(t, k); r > prevRank {
			t.Errorf("全序必须按梯度降序: %s 先验 %v > 前驱 %v", k, r, prevRank)
		} else {
			prevRank = r
		}
	}
}
