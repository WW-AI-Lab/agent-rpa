package sensing

import (
	"math"
	"testing"

	browsernode "github.com/WW-AI-Lab/Agent-RPA/api/proto"
)

func fuseApproxEq(a, b float64) bool { return math.Abs(a-b) <= 1e-9 }

func fuseTestBox(x, y, w, h float64) *browsernode.BoundingBox {
	return &browsernode.BoundingBox{X: x, Y: y, Width: w, Height: h}
}

func TestMatchAXRoleName(t *testing.T) {
	cases := []struct {
		name                                       string
		targetRole, targetName, candRole, candName string
		want                                       float64
	}{
		{"精确相等", "button", "提交", "button", "提交", 1.0},
		{"规范化后相等（trim/小写/空白折叠）", "button", "  Submit  Order ", "button", "submit order", 0.9},
		{"role 不匹配得 0", "button", "提交", "link", "提交", 0},
		{"role 比对大小写不敏感", "Button", "提交", "button", "提交", 1.0},
		{"编辑距离恰在阈值上给线性分", "button", "abcdefghij", "button", "abcdefgxyz",
			fuseAXFuzzyFactor * 0.7}, // dist=3/len=10 → sim=0.7
		{"编辑距离低于阈值得 0", "button", "abcdefghij", "button", "abcdefwxyz", 0}, // sim=0.6
		{"编辑距离高于阈值给线性分", "button", "submit", "button", "submnt",
			fuseAXFuzzyFactor * (1 - 1.0/6)},
		{"完全不同的 name 得 0", "button", "submit", "button", "cancel", 0},
		{"target 仅约束 role", "button", "", "button", "任意名字", 1.0},
		{"target 仅约束 name（role 为空）", "", "提交", "button", "提交", 1.0},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got := matchAXRoleName(c.targetRole, c.targetName, c.candRole, c.candName)
			if !fuseApproxEq(got, c.want) {
				t.Fatalf("matchAXRoleName(%q,%q,%q,%q) = %v, want %v",
					c.targetRole, c.targetName, c.candRole, c.candName, got, c.want)
			}
		})
	}
}

func TestLevenshteinSimilarity(t *testing.T) {
	cases := []struct {
		a, b string
		want float64
	}{
		{"", "", 1},
		{"abc", "", 0},
		{"", "abc", 0},
		{"提交", "提交订单", 0.5}, // 按 rune 计：dist=2, maxLen=4
		{"kitten", "sitting", 1 - 3.0/7},
	}
	for _, c := range cases {
		if got := levenshteinSimilarity(c.a, c.b); !fuseApproxEq(got, c.want) {
			t.Errorf("levenshteinSimilarity(%q,%q) = %v, want %v", c.a, c.b, got, c.want)
		}
	}
}

func TestMatchingOcrSpans(t *testing.T) {
	spans := []*browsernode.OcrText{
		{Text: "订单", Box: fuseTestBox(0, 0, 10, 10)},
		{Text: "  Order  Total ", Box: fuseTestBox(20, 0, 10, 10)},
		{Text: "订单", Box: nil}, // 无空间信息，须被跳过
		{Text: "其他", Box: fuseTestBox(40, 0, 10, 10)},
	}

	if got := matchingOcrSpans("订单", spans); len(got) != 1 || got[0].Box.X != 0 {
		t.Fatalf("精确匹配应命中 1 个带 Box 的 span，got %d", len(got))
	}
	if got := matchingOcrSpans("order total", spans); len(got) != 1 || got[0].Box.X != 20 {
		t.Fatalf("规范化匹配应命中 1 个 span，got %d", len(got))
	}
	if got := matchingOcrSpans("不存在的文本", spans); got != nil {
		t.Fatalf("无匹配 span 应返回空，got %v", got)
	}
}

func TestOcrProximityScore(t *testing.T) {
	const sceneDiag = 1000.0                                                  // radius = 250
	span := &browsernode.OcrText{Text: "t", Box: fuseTestBox(-5, -5, 10, 10)} // 中心 (0,0)
	matched := []*browsernode.OcrText{span}

	if got := ocrProximityScore(matched, fuseTestBox(-5, -5, 10, 10), sceneDiag); !fuseApproxEq(got, 1.0) {
		t.Errorf("重合中心应得 1.0，got %v", got)
	}
	if got := ocrProximityScore(matched, fuseTestBox(120, -5, 10, 10), sceneDiag); !fuseApproxEq(got, 0.5) {
		t.Errorf("半径一半处应得 0.5，got %v", got)
	}
	if got := ocrProximityScore(matched, fuseTestBox(245, -5, 10, 10), sceneDiag); got != 0 {
		t.Errorf("恰在半径上应得 0，got %v", got)
	}
	if got := ocrProximityScore(matched, fuseTestBox(500, 500, 10, 10), sceneDiag); got != 0 {
		t.Errorf("超出半径应得 0，got %v", got)
	}
	// 多 span 取最高分（与遍历顺序无关）。
	far := &browsernode.OcrText{Text: "t", Box: fuseTestBox(495, -5, 10, 10)}
	if got := ocrProximityScore([]*browsernode.OcrText{far, span}, fuseTestBox(-5, -5, 10, 10), sceneDiag); !fuseApproxEq(got, 1.0) {
		t.Errorf("多 span 应取最高分 1.0，got %v", got)
	}
	if got := ocrProximityScore(matched, nil, sceneDiag); got != 0 {
		t.Errorf("候选无包围盒应得 0，got %v", got)
	}
	if got := ocrProximityScore(matched, fuseTestBox(0, 0, 10, 10), 0); got != 0 {
		t.Errorf("场景对角线为 0 应得 0，got %v", got)
	}
	if got := ocrProximityScore(nil, fuseTestBox(0, 0, 10, 10), sceneDiag); got != 0 {
		t.Errorf("无命中 span 应得 0，got %v", got)
	}
}

func TestMatchAnchorPose(t *testing.T) {
	anchor := fuseTestBox(100, 100, 200, 50)
	recorded := fuseTestBox(0, 0, 1000, 800)

	if got := matchAnchorPose(anchor, recorded, fuseTestBox(100, 100, 200, 50), fuseTestBox(0, 0, 1000, 800)); !fuseApproxEq(got, 1.0) {
		t.Errorf("相对位姿一致应得 1.0，got %v", got)
	}
	// 整体布局漂移（容器平移 + 均匀缩放 ×2）不改变相对位姿——抗漂移性质。
	if got := matchAnchorPose(anchor, recorded, fuseTestBox(700, 600, 400, 100), fuseTestBox(500, 400, 2000, 1600)); !fuseApproxEq(got, 1.0) {
		t.Errorf("整体平移缩放后相对位姿一致应得 1.0，got %v", got)
	}
	// 相对中心偏 0.1 → dev=0.1 → 1 - 0.1/0.5 = 0.8。
	if got := matchAnchorPose(anchor, recorded, fuseTestBox(900, 600, 400, 100), fuseTestBox(500, 400, 2000, 1600)); !fuseApproxEq(got, 0.8) {
		t.Errorf("偏差 0.1 应得 0.8，got %v", got)
	}
	// 相对中心偏 0.6 ≥ 上限 0.5 → 0。
	if got := matchAnchorPose(anchor, recorded, fuseTestBox(1900, 600, 400, 100), fuseTestBox(500, 400, 2000, 1600)); got != 0 {
		t.Errorf("偏差超上限应得 0，got %v", got)
	}
	if got := matchAnchorPose(anchor, recorded, fuseTestBox(100, 100, 200, 50), fuseTestBox(0, 0, 0, 800)); got != 0 {
		t.Errorf("退化容器应得 0，got %v", got)
	}
	if got := matchAnchorPose(nil, recorded, fuseTestBox(100, 100, 200, 50), fuseTestBox(0, 0, 1000, 800)); got != 0 {
		t.Errorf("锚点缺省应得 0，got %v", got)
	}
	if got := matchAnchorPose(anchor, recorded, nil, fuseTestBox(0, 0, 1000, 800)); got != 0 {
		t.Errorf("候选无包围盒应得 0，got %v", got)
	}
}

func TestMatchDOMAttributes(t *testing.T) {
	target := map[string]string{"data-testid": "submit", "type": "button"}

	if got := matchDOMAttributes(target, map[string]string{"data-testid": "submit", "type": "button", "class": "x"}); !fuseApproxEq(got, 1.0) {
		t.Errorf("全命中应得 1.0，got %v", got)
	}
	if got := matchDOMAttributes(target, map[string]string{"data-testid": "submit", "type": "reset"}); !fuseApproxEq(got, 0.5) {
		t.Errorf("半数命中应得 0.5，got %v", got)
	}
	if got := matchDOMAttributes(target, map[string]string{}); got != 0 {
		t.Errorf("零命中应得 0，got %v", got)
	}
	if got := matchDOMAttributes(target, nil); got != 0 {
		t.Errorf("候选属性缺失应得 0，got %v", got)
	}
	if got := matchDOMAttributes(nil, map[string]string{"a": "1"}); got != 0 {
		t.Errorf("目标属性为空应得 0，got %v", got)
	}
}

func TestParseDomSummaryRefAttrs(t *testing.T) {
	summary := "page header\n" +
		"  [ref=12] role=\"button\" data-testid=\"submit-btn\" aria-label=\"提交订单\"\n" +
		"[shadow-host] boundary marker\n" +
		"[ref=7] name=\"q\" type=\"search\"\n" +
		"[ref=x] bogus=\"1\"\n" +
		"[ref=12] extra=\"y\" role=\"link\"\n"

	got := parseDomSummaryRefAttrs(summary)
	if len(got) != 2 {
		t.Fatalf("应解析出 2 个 ref，got %d: %v", len(got), got)
	}
	a12 := got[12]
	if a12["data-testid"] != "submit-btn" || a12["aria-label"] != "提交订单" || a12["extra"] != "y" {
		t.Errorf("ref=12 属性解析错误: %v", a12)
	}
	if a12["role"] != "link" {
		t.Errorf("重复 ref 行同键应后行覆盖前行，got role=%q", a12["role"])
	}
	if got[7]["name"] != "q" || got[7]["type"] != "search" {
		t.Errorf("ref=7 属性解析错误: %v", got[7])
	}

	if got := parseDomSummaryRefAttrs("plain prose\nwithout any flattened lines"); len(got) != 0 {
		t.Errorf("无 [ref=N] 格式应返回空 map，got %v", got)
	}
	if got := parseDomSummaryRefAttrs(""); len(got) != 0 {
		t.Errorf("空 dom_summary 应返回空 map，got %v", got)
	}
}

func TestFuseUnionBoxes(t *testing.T) {
	if got := fuseUnionBoxes(nil); got != nil {
		t.Errorf("无输入应返回 nil，got %v", got)
	}
	if got := fuseUnionBoxes([]*browsernode.BoundingBox{nil, nil}); got != nil {
		t.Errorf("全 nil 输入应返回 nil，got %v", got)
	}
	u := fuseUnionBoxes([]*browsernode.BoundingBox{fuseTestBox(100, 100, 200, 50), nil, fuseTestBox(700, 800, 200, 50)})
	if u == nil || u.X != 100 || u.Y != 100 || u.Width != 800 || u.Height != 750 {
		t.Errorf("并集计算错误: %+v", u)
	}
}
