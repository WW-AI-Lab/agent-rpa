package sensing

// 本文件实现确定性多模态融合重定位原语（tasks 4.2/4.3，spec「确定性多
// 模态融合重定位原语」，蓝图 12 §3/§5，design D4）。
//
// L1 消费契约（self-heal-tiered 消费本原语，接口自 multimodal-sensing
// change 起冻结）：
//   - 输入：失败步的既有定位特征 TargetFeatures（来自技能包定位信息：
//     AX role/name、OCR 邻近文本、相对容器包围盒锚点、稳定 DOM 属性）
//     + 一份对齐性校验通过的新快照 MultimodalSnapshot。
//   - 输出：FusionResult——候选按置信降序（并列按 ElementRef.Id 升序）
//     + 模态间冲突标注 Conflicts + 每候选置信值与各模态原始得分。
//   - 职责边界：本原语只打分排序，不做自愈决策——"置信多高才算命中"
//     的 L1 判定阈值由 self-heal-tiered change 拥有；冲突/低置信时是否
//     升级 L2 亦由上层裁决，本包只如实携带证据。
//   - 确定性（I-4）：零 LLM/Cognition 调用、无随机源、无时间源，
//     同输入同输出（含并列时的稳定排序）。

import (
	"errors"
	"math"
	"sort"

	browsernode "github.com/WW-AI-Lab/Agent-RPA/api/proto"
)

// 各模态常量权重（初值，patch 级修订——design Open Questions 给定的相对
// 排序 AX 语义 > DOM 属性 > OCR 邻近 > 包围盒锚点的量化；权重是代码内
// 常量而非配置或学习参数，保证确定性与可解释性，design D4）。
const (
	fuseWeightAX     = 0.40
	fuseWeightDOM    = 0.25
	fuseWeightOCR    = 0.20
	fuseWeightAnchor = 0.15
)

// fuseAgreementBonusStep：多模态一致提升系数。≥2 个参与模态对同一候选
// 给出非零分时，置信乘 (1 + 0.1×(非零模态数-1))，结果封顶 1.0——交叉
// 印证的核心（一致性越高置信越高，蓝图 12 §3），规则固定无随机，
// 系数为初值、patch 级修订。
const fuseAgreementBonusStep = 0.1

// fuseConflictPenalty：模态冲突惩罚系数。任两个参与模态的最高分候选
// 不一致时，涉事候选置信乘 0.7（每候选只惩罚一次，避免三模态两两冲突
// 时的重复叠罚），并记录 Conflict 供上层复核。初值，patch 级修订。
const fuseConflictPenalty = 0.7

// DeterministicFuser 是 Fuser 的确定性实现：无状态（零值即可用）、
// 天然可并发（design「Boundaries and Ownership」并发条目）。
type DeterministicFuser struct{}

var _ Fuser = (*DeterministicFuser)(nil)

// NewDeterministicFuser 返回可直接消费的融合原语实例。
func NewDeterministicFuser() *DeterministicFuser { return &DeterministicFuser{} }

// fuseModalityOrder 是模态的固定求值顺序。置信累加、冲突配对全部按此
// 顺序执行：浮点加法不满足结合律，固定顺序是"同输入同输出"的前提；
// 任何影响输出的计算不得依赖 map 迭代顺序（I-4）。
var fuseModalityOrder = [4]Modality{ModalityAX, ModalityDOM, ModalityOCR, ModalityAnchor}

// Fuse 对新快照中的每个 AX 候选做交叉印证打分并稳定排序。
//
// 模态缺省语义：TargetFeatures 某特征为零值，或快照缺失对应通道
// （无 OCR span 命中 / dom_summary 缺失或无 [ref=N] 展平格式 / AX 包围
// 盒并集退化），该模态整体不参与——不加分也不参与冲突判定。全部模态
// 均缺省时返回空结果（无候选无冲突），是否升级由上层决定。
// 全模态得分为零的候选不进入结果（零证据候选对 L1 无意义，只添噪声）。
func (f *DeterministicFuser) Fuse(target *TargetFeatures, snap *browsernode.MultimodalSnapshot) (*FusionResult, error) {
	if target == nil || snap == nil {
		return nil, errors.New("sensing: fuse: target and snapshot must be non-nil")
	}

	axOn := target.Role != "" || target.Name != ""

	var domAttrsByRef map[int64]map[string]string
	domOn := false
	if len(target.DOMAttributes) > 0 && snap.DomSummary != nil {
		domAttrsByRef = parseDomSummaryRefAttrs(snap.GetDomSummary())
		domOn = len(domAttrsByRef) > 0
	}

	var matchedSpans []*browsernode.OcrText
	var sceneDiag float64
	ocrOn := false
	if target.NearbyText != "" && len(snap.Ocr) > 0 {
		matchedSpans = matchingOcrSpans(target.NearbyText, snap.Ocr)
		if len(matchedSpans) > 0 {
			sceneDiag = fuseSceneDiagonal(snap)
			ocrOn = sceneDiag > 0
		}
	}

	var newContainer *browsernode.BoundingBox
	anchorOn := false
	if target.AnchorBox != nil && target.ContainerBox != nil {
		newContainer = fuseUnionBoxes(fuseAxBoxes(snap))
		anchorOn = newContainer != nil && newContainer.Width > 0 && newContainer.Height > 0
	}

	participating := map[Modality]bool{
		ModalityAX:     axOn,
		ModalityDOM:    domOn,
		ModalityOCR:    ocrOn,
		ModalityAnchor: anchorOn,
	}

	var candidates []ScoredCandidate
	// rawScores 与 candidates 同下标，按固定模态顺序存放原始得分，
	// 供冲突投票复用（避免读 ModalityScores map）。
	var rawScores [][4]float64
	for _, n := range snap.AxTree {
		if n == nil || n.Ref == nil {
			continue
		}
		var s [4]float64
		if axOn {
			s[0] = matchAXRoleName(target.Role, target.Name, n.Role, n.Name)
		}
		if domOn {
			s[1] = matchDOMAttributes(target.DOMAttributes, domAttrsByRef[n.Ref.Id])
		}
		if ocrOn {
			s[2] = ocrProximityScore(matchedSpans, n.Box, sceneDiag)
		}
		if anchorOn {
			s[3] = matchAnchorPose(target.AnchorBox, target.ContainerBox, n.Box, newContainer)
		}

		nonzero := 0
		for _, v := range s {
			if v > 0 {
				nonzero++
			}
		}
		if nonzero == 0 {
			continue
		}

		// 置信 = 固定顺序加权累加 → 一致性加成 → 封顶 1.0；冲突惩罚在
		// 全体候选投票完成后统一施加（见下）。
		conf := fuseWeightAX*s[0] + fuseWeightDOM*s[1] + fuseWeightOCR*s[2] + fuseWeightAnchor*s[3]
		if nonzero >= 2 {
			conf *= 1 + fuseAgreementBonusStep*float64(nonzero-1)
		}
		conf = math.Min(conf, 1.0)

		// ModalityScores 只含参与模态（含 0 分）：键缺失 = 模态缺省，
		// 键为 0 = 参与但未命中，供审计区分两种情形。
		ms := make(map[Modality]float64, 4)
		for i, m := range fuseModalityOrder {
			if participating[m] {
				ms[m] = s[i]
			}
		}
		candidates = append(candidates, ScoredCandidate{
			Ref:            n.Ref,
			Role:           n.Role,
			Name:           n.Name,
			Box:            n.Box,
			Confidence:     conf,
			ModalityScores: ms,
		})
		rawScores = append(rawScores, s)
	}

	conflicts, conflicted := detectConflicts(candidates, rawScores, participating)
	for i := range candidates {
		if conflicted[candidates[i].Ref.Id] {
			candidates[i].Confidence *= fuseConflictPenalty
		}
	}

	// 置信降序，并列按 ElementRef.Id 升序——比较器全序，排序结果与
	// 初始顺序及算法稳定性无关（I-4 稳定排序）。
	sort.Slice(candidates, func(i, j int) bool {
		if candidates[i].Confidence != candidates[j].Confidence {
			return candidates[i].Confidence > candidates[j].Confidence
		}
		return candidates[i].Ref.Id < candidates[j].Ref.Id
	})

	return &FusionResult{Candidates: candidates, Conflicts: conflicts}, nil
}

// detectConflicts 做模态间冲突判定：每个参与模态把票投给自己原始得分
// 最高的候选（并列按 ElementRef.Id 升序取小，确定性；最高分为 0 = 该
// 模态无命中、弃权），随后按固定模态顺序两两配对，票向不同候选即记录
// 一条 Conflict。返回冲突列表与涉事候选 id 集合。
func detectConflicts(candidates []ScoredCandidate, rawScores [][4]float64, participating map[Modality]bool) ([]Conflict, map[int64]bool) {
	votes := [4]*browsernode.ElementRef{}
	for mi, m := range fuseModalityOrder {
		if !participating[m] {
			continue
		}
		best := 0.0
		var bestRef *browsernode.ElementRef
		for ci := range candidates {
			v := rawScores[ci][mi]
			if v > best || (v == best && v > 0 && candidates[ci].Ref.Id < bestRef.Id) {
				best = v
				bestRef = candidates[ci].Ref
			}
		}
		votes[mi] = bestRef
	}

	var conflicts []Conflict
	conflicted := map[int64]bool{}
	for i := 0; i < len(fuseModalityOrder); i++ {
		for j := i + 1; j < len(fuseModalityOrder); j++ {
			a, b := votes[i], votes[j]
			if a == nil || b == nil || a.Id == b.Id {
				continue
			}
			conflicts = append(conflicts, Conflict{
				ModalityA:  fuseModalityOrder[i],
				CandidateA: a,
				ModalityB:  fuseModalityOrder[j],
				CandidateB: b,
			})
			conflicted[a.Id] = true
			conflicted[b.Id] = true
		}
	}
	return conflicts, conflicted
}

// fuseAxBoxes 收集快照 AX 节点的全部包围盒（保持 AxTree 顺序）。
func fuseAxBoxes(snap *browsernode.MultimodalSnapshot) []*browsernode.BoundingBox {
	var boxes []*browsernode.BoundingBox
	for _, n := range snap.AxTree {
		if n != nil {
			boxes = append(boxes, n.Box)
		}
	}
	return boxes
}

// fuseSceneDiagonal 用 AX+OCR 全部包围盒并集的对角线近似截图范围，做
// OCR 邻近距离归一化——契约 Screenshot 不携带像素尺寸，且轻通道下截图
// 可缺省，并集近似让 OCR 模态在两种情形下都以同一确定性基准工作。
func fuseSceneDiagonal(snap *browsernode.MultimodalSnapshot) float64 {
	boxes := fuseAxBoxes(snap)
	for _, s := range snap.Ocr {
		if s != nil {
			boxes = append(boxes, s.Box)
		}
	}
	u := fuseUnionBoxes(boxes)
	if u == nil {
		return 0
	}
	return math.Hypot(u.Width, u.Height)
}
