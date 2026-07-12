// normalize.go 实现 cognition Locator.strategy 的归一化（任务 1.3，
// spec「cognition strategy 规范取值集合与别名归一」「非法与未知取值处理」）。
// 兑现 cognition.proto 注释"strategy 取值由 locator capability 定义细化"的委托：
// 规范集合 = 六 kind 字符串，别名归一与非法处理单处收敛于此。
package locator

import (
	"fmt"
	"math"
	"strings"

	"github.com/WW-AI-Lab/Agent-RPA/pkg/skillpkg"
)

// StrategyCandidate 与 cognition.Locator 字段同形（Strategy/Value/Confidence），
// 由调用方逐字段转换后传入。不直接 import internal/cognition：
// 本包 0 Token、只处理数据形状，import 边会把认知端口拉进回放期依赖闭包，
// 违背 I-4/I-6 静态隔离（design D7，有守护测试断言无此 import 边）。
type StrategyCandidate struct {
	Strategy   string
	Value      string
	Confidence float64
}

// 剔除原因的稳定前缀：报告消费方（审计/契约测试）按前缀分类，
// 不解析自由文本（RejectedCandidate.Reason 本身携带细节）。
const (
	RejectReasonUnknownStrategy   = "unknown strategy"
	RejectReasonInvalidConfidence = "invalid confidence"
)

// strategyAliases 是规范集合之外的别名归一表（spec 明文最小集合）。
// 规范值本身不入此表：查找顺序先规范集合后别名，保持"规范值是唯一输出形态"。
var strategyAliases = map[string]skillpkg.LocatorKind{
	"aria":        skillpkg.LocatorAX,
	"semantic":    skillpkg.LocatorAX,
	"data-testid": skillpkg.LocatorAttr,
	"testid":      skillpkg.LocatorAttr,
}

// canonicalKind 把 strategy 字符串归一为规范 kind。
// 匹配忽略大小写与首尾空白：cognition 侧是 LLM 产物，形态噪声常态存在，
// 但语义歧义（未知值）绝不猜测。
func canonicalKind(strategy string) (skillpkg.LocatorKind, bool) {
	key := strings.ToLower(strings.TrimSpace(strategy))
	k := skillpkg.LocatorKind(key)
	if _, ok := rankPriors[k]; ok {
		return k, true
	}
	if k, ok := strategyAliases[key]; ok {
		return k, true
	}
	return "", false
}

// NormalizeCandidates 把一束 cognition 候选归一化为 skillpkg 定位器：
//   - strategy 不可归一或 confidence 为 NaN/负值：剔除该候选并记入报告
//     （含原始 strategy 与输入位置，调用方可审计），不让坏值静默进入排序；
//   - confidence ∈ (0,1]：rank 等值；== 0（cognition 未设）：rank 取该 kind 的
//     梯度先验（spec：确定性赋 rank，不留未定义值）；> 1：截断为 1。
//
// 输出保持输入顺序（位置语义留给调用方消费），value 原样、Scope 恒空。
// 报告始终返回；全部剔除（含空输入）时返回 *EmptyBundleError，
// 不得让调用方误以为归一成功（spec scenario）。
func NormalizeCandidates(cands []StrategyCandidate) ([]skillpkg.Locator, *NormalizeReport, error) {
	report := &NormalizeReport{}
	out := make([]skillpkg.Locator, 0, len(cands))
	for i, c := range cands {
		kind, ok := canonicalKind(c.Strategy)
		if !ok {
			report.Rejected = append(report.Rejected, RejectedCandidate{
				Index:    i,
				Strategy: c.Strategy,
				Value:    c.Value,
				Reason:   fmt.Sprintf("%s %q: not in canonical set or alias table", RejectReasonUnknownStrategy, c.Strategy),
			})
			continue
		}

		var rank float64
		switch {
		case math.IsNaN(c.Confidence):
			report.Rejected = append(report.Rejected, RejectedCandidate{
				Index:    i,
				Strategy: c.Strategy,
				Value:    c.Value,
				Reason:   RejectReasonInvalidConfidence + ": NaN",
			})
			continue
		case c.Confidence < 0:
			report.Rejected = append(report.Rejected, RejectedCandidate{
				Index:    i,
				Strategy: c.Strategy,
				Value:    c.Value,
				Reason:   fmt.Sprintf("%s: negative (%v)", RejectReasonInvalidConfidence, c.Confidence),
			})
			continue
		case c.Confidence == 0:
			// canonicalKind 已保证 kind 在先验表内，此处必命中。
			rank, _ = PriorRank(kind)
		case c.Confidence > 1:
			rank = 1
		default:
			rank = c.Confidence
		}

		out = append(out, skillpkg.Locator{Kind: kind, Value: c.Value, Rank: rank})
	}

	if len(out) == 0 {
		return nil, report, &EmptyBundleError{Report: *report}
	}
	return out, report, nil
}

// ToStrategyCandidate 把 skillpkg 定位器映射为 cognition 方向的候选：
// strategy 输出规范值本身（六 kind 字符串），confidence = rank 等值传递
// （skillpkg 校验已保证 rank ∈ [0,1]，本方向不重复校验数值）。
// scope MUST 由调用方消解后才入映射，与 proto 方向语义一致。
func ToStrategyCandidate(l skillpkg.Locator) (StrategyCandidate, error) {
	if _, ok := rankPriors[l.Kind]; !ok {
		return StrategyCandidate{}, &UnknownKindError{Kind: l.Kind}
	}
	if l.Scope != "" {
		return StrategyCandidate{}, &ScopeNotResolvedError{Kind: l.Kind, Value: l.Value, Scope: l.Scope}
	}
	return StrategyCandidate{
		Strategy:   string(l.Kind),
		Value:      l.Value,
		Confidence: l.Rank,
	}, nil
}
