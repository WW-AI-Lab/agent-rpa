package sensing

// 本文件是融合原语的各模态匹配器（tasks 4.1）：全部为无全局可变状态的
// 纯函数，输入输出显式，可独立单测。模态参与判定与交叉印证见 fuse.go。

import (
	"math"
	"regexp"
	"strconv"
	"strings"

	browsernode "github.com/WW-AI-Lab/Agent-RPA/api/proto"
)

// ---------------------------------------------------------------------------
// AX role/name 语义匹配
// ---------------------------------------------------------------------------

// fuseAXNameSimThreshold：规范化编辑距离相似度（1 - Levenshtein/maxLen）
// 低于该值记 0 分——低相似度的模糊命中比"无信号"更危险，会把错误候选顶
// 上排序。初值 0.7，patch 级修订（design Open Questions）。
const fuseAXNameSimThreshold = 0.7

// fuseAXFuzzyFactor 把模糊命中线性压到"规范化后相等"档（0.9）之下，
// 维持 精确(1.0) > 规范化相等(0.9) > 模糊(<0.9) 的严格分层。
const fuseAXFuzzyFactor = 0.9

// matchAXRoleName 计算 AX 语义模态得分。role 规范化后不匹配 → 0；
// role 匹配（或 target role 为空 = 特征不含 role 约束）后按 name 分层：
// 精确相等 1.0；规范化（trim/小写/空白折叠，不做全半角折叠）后相等 0.9；
// 否则规范化编辑距离相似度 ≥ 阈值时线性给分（fuzzyFactor × 相似度），
// 低于阈值 0。target name 为空 = 特征仅约束 role，role 命中即满分
// （AX 模态参与前提 Role/Name 至少一者非空，由 fuse.go 把关）。
func matchAXRoleName(targetRole, targetName, candRole, candName string) float64 {
	if targetRole != "" && normalizeMatchText(targetRole) != normalizeMatchText(candRole) {
		return 0
	}
	if targetName == "" {
		return 1.0
	}
	if targetName == candName {
		return 1.0
	}
	tn, cn := normalizeMatchText(targetName), normalizeMatchText(candName)
	if tn == cn {
		return 0.9
	}
	sim := levenshteinSimilarity(tn, cn)
	if sim < fuseAXNameSimThreshold {
		return 0
	}
	return fuseAXFuzzyFactor * sim
}

// normalizeMatchText 是文本比对前的统一规范化：trim + 小写 + 空白折叠。
// 全半角折叠刻意不做——保持规则最小可预期，避免引入区域相关的折叠表。
func normalizeMatchText(s string) string {
	return strings.Join(strings.Fields(strings.ToLower(s)), " ")
}

// levenshteinSimilarity = 1 - Levenshtein(a,b)/max(len)，按 rune 计。
// 两串均空返回 1（调用方在相等分支已短路，此处仅防除零）。
func levenshteinSimilarity(a, b string) float64 {
	ra, rb := []rune(a), []rune(b)
	maxLen := max(len(ra), len(rb))
	if maxLen == 0 {
		return 1
	}
	return 1 - float64(levenshteinDistance(ra, rb))/float64(maxLen)
}

func levenshteinDistance(a, b []rune) int {
	if len(a) == 0 {
		return len(b)
	}
	if len(b) == 0 {
		return len(a)
	}
	prev := make([]int, len(b)+1)
	curr := make([]int, len(b)+1)
	for j := range prev {
		prev[j] = j
	}
	for i := 1; i <= len(a); i++ {
		curr[0] = i
		for j := 1; j <= len(b); j++ {
			cost := 1
			if a[i-1] == b[j-1] {
				cost = 0
			}
			curr[j] = min(prev[j]+1, curr[j-1]+1, prev[j-1]+cost)
		}
		prev, curr = curr, prev
	}
	return prev[len(b)]
}

// ---------------------------------------------------------------------------
// OCR 文本邻近
// ---------------------------------------------------------------------------

// fuseOCRRadiusFrac：邻近半径 = 场景对角线 × 本系数，超出半径记 0。
// 0.25 取"目标与其邻近文本通常处于同一视觉分组内"的经验尺度（初值，
// patch 级修订）。
const fuseOCRRadiusFrac = 0.25

// matchingOcrSpans 返回文本命中 nearbyText（精确或规范化后相等）的 span。
// 无 Box 的 span 被跳过（无空间信息无法做邻近印证）。返回空 = OCR 模态
// 整体缺省（spec：无匹配 span 时该模态不参与）。
func matchingOcrSpans(nearbyText string, spans []*browsernode.OcrText) []*browsernode.OcrText {
	want := normalizeMatchText(nearbyText)
	var out []*browsernode.OcrText
	for _, s := range spans {
		if s == nil || s.Box == nil {
			continue
		}
		if s.Text == nearbyText || normalizeMatchText(s.Text) == want {
			out = append(out, s)
		}
	}
	return out
}

// ocrProximityScore 取候选盒中心到各命中 span 中心的空间距离，距离越近
// 分越高：score = 1 - dist/radius（radius = fuseOCRRadiusFrac × sceneDiag），
// 超出半径为 0；多个命中 span 取最高分（max 与遍历顺序无关，确定性）。
//
// sceneDiag 是场景包围盒对角线：契约的 Screenshot 不携带像素尺寸，故用
// 同一快照内 AX+OCR 全部包围盒并集近似截图范围做归一化——同快照内确定
// 性可复算，且截图缺省时 OCR 模态仍可工作。
func ocrProximityScore(matched []*browsernode.OcrText, candBox *browsernode.BoundingBox, sceneDiag float64) float64 {
	if candBox == nil || sceneDiag <= 0 || len(matched) == 0 {
		return 0
	}
	radius := fuseOCRRadiusFrac * sceneDiag
	cx, cy := fuseBoxCenter(candBox)
	best := 0.0
	for _, s := range matched {
		sx, sy := fuseBoxCenter(s.Box)
		d := math.Hypot(cx-sx, cy-sy)
		if d >= radius {
			continue
		}
		if score := 1 - d/radius; score > best {
			best = score
		}
	}
	return best
}

// ---------------------------------------------------------------------------
// 相对容器包围盒锚点
// ---------------------------------------------------------------------------

// fuseAnchorDeviationLimit：相对位姿偏差（容器归一化坐标系下 中心欧氏
// 偏移 + 平均尺寸比偏差）达到该值记 0，之内线性给分。0.5 取宽松初值：
// 锚点是权重最低的兜底模态，宁可召回略宽、交由高权重模态区分。
const fuseAnchorDeviationLimit = 0.5

// matchAnchorPose 计算相对容器包围盒锚点模态得分。
//
// 录制时锚点以"相对关键容器"表达（anchorBox 相对 recordedContainer），
// 因此整体布局漂移（容器平移/整体缩放）不改变相对位姿——这是蓝图 12 §3
// "坐标以相对容器包围盒表达以抗整体布局漂移"的直接实现。新快照中没有
// 关键容器的既有映射，取全部 AxNode 包围盒的并集近似新容器
// （newContainer 由调用方计算）：并集随页面内容整体平移/缩放而同步变换，
// 保持相对表达的抗漂移性质；准确的容器重映射属 self-heal-tiered /
// locator-repository 下游职责，不在本原语内。
//
// 任一输入缺失或容器退化（宽/高 ≤ 0）→ 0。
func matchAnchorPose(anchorBox, recordedContainer, candBox, newContainer *browsernode.BoundingBox) float64 {
	tp, ok := relPoseIn(anchorBox, recordedContainer)
	if !ok {
		return 0
	}
	cp, ok := relPoseIn(candBox, newContainer)
	if !ok {
		return 0
	}
	centerDev := math.Hypot(tp.cx-cp.cx, tp.cy-cp.cy)
	sizeDev := (math.Abs(tp.w-cp.w) + math.Abs(tp.h-cp.h)) / 2
	dev := centerDev + sizeDev
	if dev >= fuseAnchorDeviationLimit {
		return 0
	}
	return 1 - dev/fuseAnchorDeviationLimit
}

// fuseRelPose 是包围盒相对容器的归一化位姿（中心 + 尺寸比）。
type fuseRelPose struct{ cx, cy, w, h float64 }

func relPoseIn(box, container *browsernode.BoundingBox) (fuseRelPose, bool) {
	if box == nil || container == nil || container.Width <= 0 || container.Height <= 0 {
		return fuseRelPose{}, false
	}
	bx, by := fuseBoxCenter(box)
	return fuseRelPose{
		cx: (bx - container.X) / container.Width,
		cy: (by - container.Y) / container.Height,
		w:  box.Width / container.Width,
		h:  box.Height / container.Height,
	}, true
}

// ---------------------------------------------------------------------------
// 稳定 DOM 属性一致性
// ---------------------------------------------------------------------------

// matchDOMAttributes 计算稳定 DOM 属性一致性得分：命中比例 = 值完全相等
// 的目标属性数 / 目标属性总数。逐键独立比对后计数，结果与 map 迭代顺序
// 无关（I-4 确定性）。目标属性为空 → 0（参与判定由调用方负责）。
func matchDOMAttributes(target, cand map[string]string) float64 {
	if len(target) == 0 {
		return 0
	}
	hits := 0
	for k, v := range target {
		if cv, ok := cand[k]; ok && cv == v {
			hits++
		}
	}
	return float64(hits) / float64(len(target))
}

// dom_summary 展平约定（驱动侧 driver-cdp 须按同一格式实现，tasks 5.2）：
// 每个元素一行，行首（允许前导空白，缩进可表达层级）为
// "[ref=<ElementRef.Id 十进制>]"，其后同一行内的 `key="value"` 对是该
// 元素的稳定属性——key 匹配 [A-Za-z_][A-Za-z0-9_.:-]*，value 为双引号
// 包裹、不含双引号、无转义（驱动侧须先剔除/替换内嵌引号）。不带该前缀
// 的行（shadow/iframe 边界标注等结构行）被本解析器忽略；重复 ref 行
// 合并、同键后行覆盖前行。整个 dom_summary 无任何 [ref=N] 行 → DOM
// 模态缺省不参与（fuse.go 参与判定）。
var (
	fuseDomRefLineRe = regexp.MustCompile(`^\[ref=(\d+)\]`)
	fuseDomAttrRe    = regexp.MustCompile(`([A-Za-z_][A-Za-z0-9_.:-]*)="([^"]*)"`)
)

// parseDomSummaryRefAttrs 按上述展平约定解析 dom_summary，返回
// ElementRef.Id → 属性集。格式不符的行一律跳过，不报错——dom_summary
// 是尽力而为的可选通道，解析失败等价于该通道缺省。
func parseDomSummaryRefAttrs(domSummary string) map[int64]map[string]string {
	out := map[int64]map[string]string{}
	for _, line := range strings.Split(domSummary, "\n") {
		line = strings.TrimSpace(line)
		m := fuseDomRefLineRe.FindStringSubmatch(line)
		if m == nil {
			continue
		}
		id, err := strconv.ParseInt(m[1], 10, 64)
		if err != nil {
			continue
		}
		attrs := out[id]
		if attrs == nil {
			attrs = map[string]string{}
			out[id] = attrs
		}
		for _, am := range fuseDomAttrRe.FindAllStringSubmatch(line[len(m[0]):], -1) {
			attrs[am[1]] = am[2]
		}
	}
	return out
}

// ---------------------------------------------------------------------------
// 几何辅助
// ---------------------------------------------------------------------------

func fuseBoxCenter(b *browsernode.BoundingBox) (float64, float64) {
	return b.X + b.Width/2, b.Y + b.Height/2
}

// fuseUnionBoxes 返回覆盖全部输入盒的最小包围盒；无有效输入返回 nil。
func fuseUnionBoxes(boxes []*browsernode.BoundingBox) *browsernode.BoundingBox {
	var u *browsernode.BoundingBox
	for _, b := range boxes {
		if b == nil {
			continue
		}
		if u == nil {
			u = &browsernode.BoundingBox{X: b.X, Y: b.Y, Width: b.Width, Height: b.Height}
			continue
		}
		x1 := math.Min(u.X, b.X)
		y1 := math.Min(u.Y, b.Y)
		x2 := math.Max(u.X+u.Width, b.X+b.Width)
		y2 := math.Max(u.Y+u.Height, b.Y+b.Height)
		u.X, u.Y, u.Width, u.Height = x1, y1, x2-x1, y2-y1
	}
	return u
}
