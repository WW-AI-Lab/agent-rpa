package skillpkg

import (
	"bytes"
	"encoding/json"
	"sort"
)

// ComputeDiff 计算两个技能包版本间的节点级结构化 diff（蓝图 07 §7）。
// prev 为 nil 表示首个版本，返回空 diff。纯函数，输出顺序确定：
// Added/Removed/Modified 按节点 id 升序，节点内变化按 change 类型+kind+value 升序。
func ComputeDiff(prev, next *SkillPackage) Diff {
	var d Diff
	if prev == nil {
		return d
	}
	prevNodes := prev.ActionGraph.Nodes
	nextNodes := next.ActionGraph.Nodes

	for id := range nextNodes {
		if _, ok := prevNodes[id]; !ok {
			d.Added = append(d.Added, id)
		}
	}
	for id := range prevNodes {
		if _, ok := nextNodes[id]; !ok {
			d.Removed = append(d.Removed, id)
		}
	}
	sort.Strings(d.Added)
	sort.Strings(d.Removed)

	common := make([]string, 0, len(prevNodes))
	for id := range prevNodes {
		if _, ok := nextNodes[id]; ok {
			common = append(common, id)
		}
	}
	sort.Strings(common)
	for _, id := range common {
		if m := diffNode(id, prevNodes[id], nextNodes[id]); m != nil {
			d.Modified = append(d.Modified, *m)
		}
	}
	return d
}

// diffNode 返回单节点的修改描述；无任何变化返回 nil。
func diffNode(id string, prevN, nextN Node) *NodeModification {
	m := NodeModification{
		NodeID:           id,
		LocatorChanges:   diffLocators(prevN.TargetLocators, nextN.TargetLocators),
		AssertionChanges: diffAssertions(prevN.Assertions, nextN.Assertions),
		ArgsChanged:      nodeArgsChanged(prevN, nextN),
	}
	if len(m.LocatorChanges) == 0 && len(m.AssertionChanges) == 0 && !m.ArgsChanged {
		return nil
	}
	return &m
}

// nodeArgsChanged 判定 target_locators / assertions 之外的任何节点字段是否变化
// （type/intent/next/scope/args/behavior_hint/schema/assertion/over/as/body_entry/
// collect_into/cond/then/else/request/reason）。实现方式：剥离两个列表字段后
// JSON 序列化比较——Go 的 map key 序列化有序，比较是确定性的。
func nodeArgsChanged(a, b Node) bool {
	a.TargetLocators, a.Assertions = nil, nil
	b.TargetLocators, b.Assertions = nil, nil
	ja, _ := json.Marshal(a)
	jb, _ := json.Marshal(b)
	return !bytes.Equal(ja, jb)
}

// locIdentity 以 (kind, value) 识别同一定位器；顺序变化不算变化（有序性由 rank 表达）。
type locIdentity struct {
	kind  LocatorKind
	value string
}

func diffLocators(prev, next []Locator) []LocatorChange {
	prevM := make(map[locIdentity]Locator, len(prev))
	for _, l := range prev {
		prevM[locIdentity{l.Kind, l.Value}] = l
	}
	nextM := make(map[locIdentity]Locator, len(next))
	for _, l := range next {
		nextM[locIdentity{l.Kind, l.Value}] = l
	}

	var out []LocatorChange
	for k, nl := range nextM {
		pl, ok := prevM[k]
		switch {
		case !ok:
			out = append(out, LocatorChange{Change: LocatorAdded, Kind: k.kind, Value: k.value})
		case pl.Rank != nl.Rank:
			oldRank, newRank := pl.Rank, nl.Rank
			out = append(out, LocatorChange{
				Change: LocatorRankChanged, Kind: k.kind, Value: k.value,
				OldRank: &oldRank, NewRank: &newRank,
			})
		}
	}
	for k := range prevM {
		if _, ok := nextM[k]; !ok {
			out = append(out, LocatorChange{Change: LocatorRemoved, Kind: k.kind, Value: k.value})
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Change != out[j].Change {
			return out[i].Change < out[j].Change
		}
		if out[i].Kind != out[j].Kind {
			return out[i].Kind < out[j].Kind
		}
		return out[i].Value < out[j].Value
	})
	return out
}

// assertIdentity 以 (kind, expr) 识别同一断言。
type assertIdentity struct {
	kind AssertionKind
	expr string
}

func diffAssertions(prev, next []Assertion) []AssertionChange {
	prevM := make(map[assertIdentity]Assertion, len(prev))
	for _, a := range prev {
		prevM[assertIdentity{a.Kind, a.Expr}] = a
	}
	nextM := make(map[assertIdentity]Assertion, len(next))
	for _, a := range next {
		nextM[assertIdentity{a.Kind, a.Expr}] = a
	}

	var out []AssertionChange
	for k, na := range nextM {
		pa, ok := prevM[k]
		switch {
		case !ok:
			out = append(out, AssertionChange{Change: AssertionAdded, Kind: k.kind, Expr: k.expr})
		// on_fail 按缺省语义（heal）比较：显式 "heal" 与缺省不算变化。
		case pa.EffectiveOnFail() != na.EffectiveOnFail():
			out = append(out, AssertionChange{Change: AssertionModified, Kind: k.kind, Expr: k.expr})
		}
	}
	for k := range prevM {
		if _, ok := nextM[k]; !ok {
			out = append(out, AssertionChange{Change: AssertionRemoved, Kind: k.kind, Expr: k.expr})
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Change != out[j].Change {
			return out[i].Change < out[j].Change
		}
		if out[i].Kind != out[j].Kind {
			return out[i].Kind < out[j].Kind
		}
		return out[i].Expr < out[j].Expr
	})
	return out
}
