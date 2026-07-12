// l1_axdiff.go 实现 DOM/AX 子树 diff 等价元素查找（tasks 3.2，切片 C；
// design D2 的第二路候选来源，蓝图 02 §5 L1 框图）：对比失败步缓存的
// AX 子树（失败时刻/录制期上下文）与新快照，识别"挪位/改名"后的等价
// 候选，与融合原语候选合并去重后进入统一验证。
//
// 为什么需要独立于融合原语的第二路：融合按"特征仍成立"打分——改名
// 场景下 AX name 特征已失效，融合可能空集或低置信；diff 以"旧快照中
// 目标确实存在过"为锚，从结构变化反推等价元素，是该场景的唯一来源。
//
// 确定性约束（I-4）：纯函数、无时间源无随机、排序全序（置信降序并列
// Id 升序）、不依赖 map 迭代顺序产生输出。
package selfheal

import (
	"sort"

	browsernode "github.com/WW-AI-Lab/Agent-RPA/api/proto"
	"github.com/WW-AI-Lab/Agent-RPA/internal/sensing"
)

const (
	// axDiffMovedConfidence 是挪位等价候选的保守置信常量（初值，实现期
	// 校准）：role+name 双特征在新快照原样存在，仅位置变化——证据强度
	// 高于改名但弱于融合多模态交叉印证，取略高于默认判定阈值（0.6）、
	// 低于融合满分，保证"仅挪位"场景能进入验证而不压过融合高置信候选。
	axDiffMovedConfidence = 0.70
	// axDiffRenamedConfidence 是改名等价候选的置信常量（初值，实现期
	// 校准）：name 特征已失效，仅剩 role + 空间邻域间接证据，置信略低
	// 于挪位（design Risks：阈值保守，宁可升 L2 不误修复）。
	axDiffRenamedConfidence = 0.65
	// axDiffNeighborK 是空间邻域取最近邻居的个数（初值，实现期校准）。
	axDiffNeighborK = 4
	// axDiffNeighborOverlap 是改名判定的邻域重叠下限（初值，实现期校准）：
	// 新旧邻域 role/name 集合的重叠系数 |A∩B|/min(|A|,|B|) 达标才认定
	// "周围环境未变、仅目标改名"。用重叠系数而非 Jaccard：新旧快照节点
	// 数常不等（页面增删无关元素），以小集合为基准更贴合"目标邻域是否
	// 保持"的语义。
	axDiffNeighborOverlap = 0.5
)

// axDiffCandidates 对比新旧 AX 子树，输出与融合原语同形的等价候选：
//   - 挪位：old 中按 target Role+Name 定位目标；new 中同 Role+Name 但 Box
//     位置不同的节点（css/id 怎么变都不看——AX 语义即身份）。
//   - 改名：new 中同 Role 而 Name 不同的节点，其空间邻域与 old 目标邻域
//     显著重叠（周围环境背书身份）。
//
// old 目标找不到（含 target 无 Role 特征）返回空——diff 以旧快照存在性
// 为锚，无锚不猜测。
func axDiffCandidates(target *sensing.TargetFeatures, oldSnap, newSnap *browsernode.MultimodalSnapshot) []sensing.ScoredCandidate {
	if target == nil || target.Role == "" || oldSnap == nil || newSnap == nil {
		return nil
	}

	// old 目标：Role+Name 全等的首个节点（AxTree 序确定性；多个同名节点
	// 时取首个——与录制期 AX 定位器解析到首个匹配的语义一致）。
	var oldTarget *browsernode.AxNode
	for _, n := range oldSnap.AxTree {
		if n != nil && n.Ref != nil && n.Role == target.Role && n.Name == target.Name {
			oldTarget = n
			break
		}
	}
	if oldTarget == nil || oldTarget.Box == nil {
		// 无锚或无空间信息：挪位判定（位置对比）与改名判定（邻域对比）
		// 都失去基准，返回空而非降级猜测。
		return nil
	}

	oldNeighborhood := neighborSignatures(oldSnap.AxTree, oldTarget)

	var out []sensing.ScoredCandidate
	for _, n := range newSnap.AxTree {
		if n == nil || n.Ref == nil || n.Role != target.Role || n.Box == nil {
			continue
		}
		switch {
		case n.Name == target.Name:
			// 挪位：位置未变的同名节点交给融合原语（AX 特征原样命中，
			// 融合置信更有信息量），diff 只认领"确实移动了"的节点。
			if n.Box.X != oldTarget.Box.X || n.Box.Y != oldTarget.Box.Y {
				out = append(out, diffCandidate(n, axDiffMovedConfidence))
			}
		default:
			// 改名：name 已非目标特征，用空间邻域重叠背书身份。
			newNeighborhood := neighborSignatures(newSnap.AxTree, n)
			if signatureOverlap(oldNeighborhood, newNeighborhood) >= axDiffNeighborOverlap {
				out = append(out, diffCandidate(n, axDiffRenamedConfidence))
			}
		}
	}

	sortCandidates(out)
	return out
}

// diffCandidate 把 AX 节点包装为与融合原语同形的候选。ModalityScores
// 留空：diff 证据不属任何融合模态，置信常量本身即证据强度标注。
func diffCandidate(n *browsernode.AxNode, conf float64) sensing.ScoredCandidate {
	return sensing.ScoredCandidate{
		Ref:        n.Ref,
		Role:       n.Role,
		Name:       n.Name,
		Box:        n.Box,
		Confidence: conf,
	}
}

// neighborSignatures 取 center 节点空间最近的 K 个邻居的 role/name 签名
// 集合。邻近序全序（中心距平方升序，并列 Ref.Id 升序）；无 Box/无 Ref
// 节点不参与（无空间信息谈不上邻近）。
func neighborSignatures(tree []*browsernode.AxNode, center *browsernode.AxNode) map[string]bool {
	cx, cy := boxCenter(center.Box)
	type neighbor struct {
		id   int64
		dist float64
		sig  string
	}
	var ns []neighbor
	for _, n := range tree {
		if n == nil || n.Ref == nil || n.Box == nil || n == center {
			continue
		}
		x, y := boxCenter(n.Box)
		dx, dy := x-cx, y-cy
		ns = append(ns, neighbor{
			id:   n.Ref.Id,
			dist: dx*dx + dy*dy,
			sig:  n.Role + "\x00" + n.Name,
		})
	}
	sort.Slice(ns, func(i, j int) bool {
		if ns[i].dist != ns[j].dist {
			return ns[i].dist < ns[j].dist
		}
		return ns[i].id < ns[j].id
	})
	if len(ns) > axDiffNeighborK {
		ns = ns[:axDiffNeighborK]
	}
	set := make(map[string]bool, len(ns))
	for _, n := range ns {
		set[n.sig] = true
	}
	return set
}

// signatureOverlap 计算两个签名集合的重叠系数 |A∩B|/min(|A|,|B|)。
// 任一为空返回 0（无邻居无从背书）。
func signatureOverlap(a, b map[string]bool) float64 {
	if len(a) == 0 || len(b) == 0 {
		return 0
	}
	small, large := a, b
	if len(b) < len(a) {
		small, large = b, a
	}
	inter := 0
	for sig := range small {
		if large[sig] {
			inter++
		}
	}
	return float64(inter) / float64(len(small))
}

// mergeCandidates 把 diff 等价候选并入融合原语候选：按 ElementRef.Id
// 去重，同 Id 保留融合侧条目——融合置信来自多模态交叉印证，信息量
// 高于 diff 的保守常量（融合置信优先）。合并后整体重排。
func mergeCandidates(fused, diff []sensing.ScoredCandidate) []sensing.ScoredCandidate {
	if len(diff) == 0 {
		return fused
	}
	seen := make(map[int64]bool, len(fused))
	for _, c := range fused {
		if c.Ref != nil {
			seen[c.Ref.Id] = true
		}
	}
	out := append([]sensing.ScoredCandidate(nil), fused...)
	for _, c := range diff {
		if c.Ref == nil || seen[c.Ref.Id] {
			continue
		}
		seen[c.Ref.Id] = true
		out = append(out, c)
	}
	sortCandidates(out)
	return out
}

// sortCandidates 按置信降序、并列 Id 升序全序重排（与融合原语同一
// 排序契约，I-4 确定性）。
func sortCandidates(cands []sensing.ScoredCandidate) {
	sort.Slice(cands, func(i, j int) bool {
		if cands[i].Confidence != cands[j].Confidence {
			return cands[i].Confidence > cands[j].Confidence
		}
		return cands[i].Ref.Id < cands[j].Ref.Id
	})
}

// boxCenter 返回包围盒中心坐标。
func boxCenter(b *browsernode.BoundingBox) (float64, float64) {
	return b.X + b.Width/2, b.Y + b.Height/2
}
