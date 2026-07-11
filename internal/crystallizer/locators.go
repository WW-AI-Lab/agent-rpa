// locators.go 实现 ③ 定位器生成（任务 4.4，spec「③ 每交互节点生成 ≥2 种
// 定位器并按韧性排序」）：只作用于去噪后留存的交互节点（四步按序的边界），
// 从录制候选固化 ≥2 种互异 kind，rank 按韧性梯度确定性初始化。
// M1 没有确定性补足手段：录制期 insufficient 标记或结晶期复核不足 2 种 kind
// 一律收集 step_id 显式失败，不静默产出脆弱节点。
package crystallizer

import (
	"sort"

	"Agent-RPA/internal/recorder"
	"Agent-RPA/pkg/skillpkg"
)

// locatorRank 是韧性梯度的确定性初始 rank（ax ≥ attr > css/xpath > visual/text）。
var locatorRank = map[skillpkg.LocatorKind]float64{
	skillpkg.LocatorAX:     1.0,
	skillpkg.LocatorAttr:   0.9,
	skillpkg.LocatorCSS:    0.7,
	skillpkg.LocatorXPath:  0.7,
	skillpkg.LocatorVisual: 0.5,
	skillpkg.LocatorText:   0.5,
}

// generateLocators 为每个留存交互步固化定位器集合（step_id → 已排序定位器）。
// 任一交互步不足即返回 *InsufficientLocatorsError，Steps 按轨迹顺序排列。
func generateLocators(kept []recorder.Entry) (map[string][]skillpkg.Locator, error) {
	out := map[string][]skillpkg.Locator{}
	var insufficient []string
	for _, e := range kept {
		if !recorder.InteractiveActions[e.Action] {
			continue
		}
		locs := hardenLocators(e.Locators)
		kinds := map[skillpkg.LocatorKind]bool{}
		for _, l := range locs {
			kinds[l.Kind] = true
		}
		if e.InsufficientLocators || len(kinds) < 2 {
			insufficient = append(insufficient, e.StepID)
			continue
		}
		out[e.StepID] = locs
	}
	if len(insufficient) > 0 {
		return nil, &InsufficientLocatorsError{Steps: insufficient}
	}
	return out, nil
}

// hardenLocators 把候选固化为带 rank 的定位器：过滤非法 kind 与空值、
// 按 (kind, value, scope) 去重，排序 rank 降序 → kind 字典序 → value 字典序
// → scope 字典序（完全确定性，与候选采集顺序无关）。
func hardenLocators(cands []recorder.LocatorCandidate) []skillpkg.Locator {
	seen := map[string]bool{}
	var out []skillpkg.Locator
	for _, c := range cands {
		rank, known := locatorRank[c.Kind]
		if !known || c.Value == "" {
			continue
		}
		key := string(c.Kind) + "\x00" + c.Value + "\x00" + c.Scope
		if seen[key] {
			continue
		}
		seen[key] = true
		out = append(out, skillpkg.Locator{Kind: c.Kind, Value: c.Value, Rank: rank, Scope: c.Scope})
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Rank != out[j].Rank {
			return out[i].Rank > out[j].Rank
		}
		if out[i].Kind != out[j].Kind {
			return out[i].Kind < out[j].Kind
		}
		if out[i].Value != out[j].Value {
			return out[i].Value < out[j].Value
		}
		return out[i].Scope < out[j].Scope
	})
	return out
}
