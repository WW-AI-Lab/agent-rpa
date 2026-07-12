// mapping_proto.go 实现 skillpkg ↔ proto LocatorModality 双向映射（任务 1.2，
// spec「定位器统一模型与三方映射」「text 种类的 proto 映射」「非法与未知取值处理」，
// design D1/D2）。本文件是 M2 唯一的 kind↔modality 翻译入口：
// multimodal-sensing / self-heal-tiered MUST 经此转换，不得私写映射表。
package locator

import (
	"math"
	"sort"
	"strings"

	browsernode "github.com/WW-AI-Lab/Agent-RPA/api/proto"
	"github.com/WW-AI-Lab/Agent-RPA/pkg/skillpkg"
)

// kindToModality 显式穷举五个直映 kind；text 不在表内——它复用 SEMANTIC 通道
// 并以 value 前缀编码（design D2），必须走专门分支而非查表。
// 穷举 + 未知值报错：proto 枚举或 skillpkg kind 新增值时映射函数暴露不一致，
// 而非静默猜测（design 可维护性）。
var kindToModality = map[skillpkg.LocatorKind]browsernode.LocatorModality{
	skillpkg.LocatorAX:     browsernode.LocatorModality_LOCATOR_MODALITY_SEMANTIC,
	skillpkg.LocatorAttr:   browsernode.LocatorModality_LOCATOR_MODALITY_ATTRIBUTE,
	skillpkg.LocatorCSS:    browsernode.LocatorModality_LOCATOR_MODALITY_CSS,
	skillpkg.LocatorXPath:  browsernode.LocatorModality_LOCATOR_MODALITY_XPATH,
	skillpkg.LocatorVisual: browsernode.LocatorModality_LOCATOR_MODALITY_VISUAL,
}

// modalityToKind 是逆向直映表。SEMANTIC 不在表内：它可能还原为 ax 或 text，
// 由 value 前缀裁决（无前缀 → ax，带 text= 前缀 → text 并剥离）。
var modalityToKind = map[browsernode.LocatorModality]skillpkg.LocatorKind{
	browsernode.LocatorModality_LOCATOR_MODALITY_ATTRIBUTE: skillpkg.LocatorAttr,
	browsernode.LocatorModality_LOCATOR_MODALITY_CSS:       skillpkg.LocatorCSS,
	browsernode.LocatorModality_LOCATOR_MODALITY_XPATH:     skillpkg.LocatorXPath,
	browsernode.LocatorModality_LOCATOR_MODALITY_VISUAL:    skillpkg.LocatorVisual,
}

// clampConfidence 是 rank↔confidence 双向共用的统一规则（spec「非法与未知取值处理」）：
// NaN/负值结构化拒绝（不可解释为韧性，静默传递会污染排序），
// >1 截断为 1（有界语义，spec 明文不报错），其余等值传递。
func clampConfidence(c float64) (float64, error) {
	switch {
	case math.IsNaN(c):
		return 0, &ConfidenceError{Confidence: c, Reason: "NaN is not a valid confidence"}
	case c < 0:
		return 0, &ConfidenceError{Confidence: c, Reason: "confidence must not be negative"}
	case c > 1:
		return 1, nil
	default:
		return c, nil
	}
}

// ToProtoLocator 把 skillpkg 定位器映射为 proto Locator。
// scope 是回放期相对容器绑定语义，MUST 由调用方消解后才入映射（spec），
// 静默丢弃会让语义无声丢失，故非空即拒绝。
func ToProtoLocator(l skillpkg.Locator) (*browsernode.Locator, error) {
	if l.Scope != "" {
		return nil, &ScopeNotResolvedError{Kind: l.Kind, Value: l.Value, Scope: l.Scope}
	}
	confidence, err := clampConfidence(l.Rank)
	if err != nil {
		return nil, err
	}

	modality := browsernode.LocatorModality_LOCATOR_MODALITY_UNSPECIFIED
	value := l.Value
	switch l.Kind {
	case skillpkg.LocatorText:
		// text 复用 SEMANTIC 通道并以前缀编码，保证逆映射无损（design D2）。
		modality = browsernode.LocatorModality_LOCATOR_MODALITY_SEMANTIC
		value = textValuePrefix + l.Value
	case skillpkg.LocatorAX:
		// ax value 若已携带规范前缀，入 proto 后将被逆映射误判为 text——
		// 在边界处拒绝歧义（design D2 风险项），而非放行后由消费方猜测。
		if strings.HasPrefix(l.Value, textValuePrefix) {
			return nil, &PrefixConflictError{Value: l.Value}
		}
		modality = browsernode.LocatorModality_LOCATOR_MODALITY_SEMANTIC
	default:
		m, ok := kindToModality[l.Kind]
		if !ok {
			return nil, &UnknownKindError{Kind: l.Kind}
		}
		modality = m
	}
	return &browsernode.Locator{Modality: modality, Value: value, Confidence: confidence}, nil
}

// FromProtoLocator 把 proto Locator 逆映射为 skillpkg 定位器。
// 逆向产物 Scope 恒为空（scope 不经映射层承载）。
// nil 输入经 proto getter 得到 UNSPECIFIED，自然落入非法模态拒绝分支。
func FromProtoLocator(pl *browsernode.Locator) (skillpkg.Locator, error) {
	modality := pl.GetModality()
	value := pl.GetValue()

	var kind skillpkg.LocatorKind
	switch modality {
	case browsernode.LocatorModality_LOCATOR_MODALITY_SEMANTIC:
		if strings.HasPrefix(value, textValuePrefix) {
			kind = skillpkg.LocatorText
			value = strings.TrimPrefix(value, textValuePrefix)
		} else {
			kind = skillpkg.LocatorAX
		}
	default:
		k, ok := modalityToKind[modality]
		if !ok {
			// UNSPECIFIED 与越界枚举统一按非法模态拒绝：
			// 驱动侧新增枚举值必须先经本层显式接入。
			return skillpkg.Locator{}, &InvalidModalityError{Modality: int32(modality)}
		}
		kind = k
	}

	rank, err := clampConfidence(pl.GetConfidence())
	if err != nil {
		return skillpkg.Locator{}, err
	}
	return skillpkg.Locator{Kind: kind, Value: value, Rank: rank}, nil
}

// ToProtoBundle 把定位器切片映射为按韧性排序的 LocatorBundle：
// candidates[0] 韧性最高（rank 降序），并列按 kind 梯度序 → value 字典序决胜，
// 保证同输入必产出同一序（确定性，供影子回放与契约测试复现）。
// 排序作用于内部副本，不修改调用方切片。
// 空输入返回 *EmptyBundleError：束契约是"非空且 candidates[0] 韧性最高"，
// 静默产出空束会让调用方误以为映射成功。
func ToProtoBundle(locs []skillpkg.Locator) (*browsernode.LocatorBundle, error) {
	if len(locs) == 0 {
		return nil, &EmptyBundleError{}
	}

	// 先逐个映射（校验优先于排序：未知 kind 无梯度序可比），任一失败即整束失败。
	type pair struct {
		src   skillpkg.Locator
		proto *browsernode.Locator
	}
	pairs := make([]pair, len(locs))
	for i, l := range locs {
		pl, err := ToProtoLocator(l)
		if err != nil {
			return nil, err
		}
		pairs[i] = pair{src: l, proto: pl}
	}

	sort.SliceStable(pairs, func(a, b int) bool {
		la, lb := pairs[a].src, pairs[b].src
		if la.Rank != lb.Rank {
			return la.Rank > lb.Rank
		}
		// 映射成功已保证 kind 合法，KindOrder 必命中。
		oa, _ := KindOrder(la.Kind)
		ob, _ := KindOrder(lb.Kind)
		if oa != ob {
			return oa < ob
		}
		return la.Value < lb.Value
	})

	candidates := make([]*browsernode.Locator, len(pairs))
	for i, p := range pairs {
		candidates[i] = p.proto
	}
	return &browsernode.LocatorBundle{Candidates: candidates}, nil
}

// FromProtoBundle 逐个逆映射 LocatorBundle 的候选，任一失败即整束失败
// （半成品束会让自愈消费方在残缺候选上做决策）。
// 空束与 nil 同样拒绝，与 ToProtoBundle 的非空契约对称。
func FromProtoBundle(b *browsernode.LocatorBundle) ([]skillpkg.Locator, error) {
	candidates := b.GetCandidates()
	if len(candidates) == 0 {
		return nil, &EmptyBundleError{}
	}
	out := make([]skillpkg.Locator, 0, len(candidates))
	for _, pl := range candidates {
		l, err := FromProtoLocator(pl)
		if err != nil {
			return nil, err
		}
		out = append(out, l)
	}
	return out, nil
}
