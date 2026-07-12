// plan.go 实现回沉与变更计划构造（任务 4.1/4.2，design D6，
// spec「回沉与变更计划构造」）：PromotionPlan（rank 重排，蓝图 02 §5
// "L1 成功把命中定位器提前"）与 ReplacementPlan（替换/新增，蓝图 12 §3 回沉）。
//
// 本包 MUST NOT 执行回写：不 import registry 写路径、不调用 RegisterVersion、
// 不做状态迁移、不写 heal_history——版本序列的写入者必须唯一
// （self-heal-tiered 经 skill-registry），双写会竞争 semver 序列与审计源。
// 计划以 skillpkg.LocatorChange 语义表达，使"计划 → 应用 → ComputeDiff 一致
// → bump=patch → Validate 通过"成为可契约测试的闭环。
package locator

import (
	"encoding/json"
	"fmt"
	"math"
	"sort"

	"github.com/WW-AI-Lab/Agent-RPA/pkg/skillpkg"
)

// PromotionPlan 描述把节点内某个命中/验证过的定位器提升为最高优先级的
// rank 重排计划。Changes 与应用后 ComputeDiff 的 LocatorChanges 逐字段一致。
type PromotionPlan struct {
	SkillRef string
	Version  string // 计划构造所基于的源版本
	NodeID   string
	Changes  []skillpkg.LocatorChange // 全部为 rank_changed
}

// ReplacementPlan 描述向节点加入归一化新定位器 / 移除失效定位器的计划。
// Add 中的 rank 已在构造期定妥（可信 confidence 或梯度先验）。
type ReplacementPlan struct {
	SkillRef string
	Version  string
	NodeID   string
	Add      []skillpkg.Locator
	Remove   []LocatorKey
	Changes  []skillpkg.LocatorChange // added / removed
}

// BuildPromotionPlan 构造把 promoted 提升为节点内最高优先级的计划。
//
// rank 分配用确定性阶梯重排：promoted 排首位，其余按（原 rank 降序 →
// kind 梯度序 → value 字典序）保持相对次序，第 i 位（0 起）rank = (n-i)/n。
// 阶梯保证输出全序无并列、全部 ∈ (0,1]，且对任意输入无需特判
// （"promoted 已是最高"或"多个定位器并列 1.0"等边角都被同一规则覆盖）——
// 代价是可能改写节点内多个 rank，diff 噪声换确定性，档位仍是 patch。
func BuildPromotionPlan(src *skillpkg.SkillPackage, nodeID string, promoted LocatorKey) (*PromotionPlan, error) {
	node, err := planInteractiveNode(src, nodeID)
	if err != nil {
		return nil, err
	}
	found := false
	for _, l := range node.TargetLocators {
		if l.Kind == promoted.Kind && l.Value == promoted.Value {
			found = true
			break
		}
	}
	if !found {
		return nil, &PlanRejectedError{
			SkillRef: src.Manifest.SkillRef, NodeID: nodeID,
			Constraint: "promoted locator must exist in node",
			Detail:     fmt.Sprintf("(%s, %q) not in target_locators", promoted.Kind, promoted.Value),
		}
	}

	next := reorderPromoted(node.TargetLocators, promoted)
	n := len(next)
	changes := make([]skillpkg.LocatorChange, 0, n)
	oldRank := map[LocatorKey]float64{}
	for _, l := range node.TargetLocators {
		oldRank[LocatorKey{l.Kind, l.Value}] = l.Rank
	}
	for i := range next {
		next[i].Rank = float64(n-i) / float64(n)
		old := oldRank[LocatorKey{next[i].Kind, next[i].Value}]
		if old != next[i].Rank {
			o, nw := old, next[i].Rank
			changes = append(changes, skillpkg.LocatorChange{
				Change: skillpkg.LocatorRankChanged, Kind: next[i].Kind, Value: next[i].Value,
				OldRank: &o, NewRank: &nw,
			})
		}
	}
	sortLocatorChanges(changes)

	plan := &PromotionPlan{
		SkillRef: src.Manifest.SkillRef,
		Version:  src.Manifest.Version,
		NodeID:   nodeID,
		Changes:  changes,
	}
	// 构造期即校验应用产物（spec：无法满足 MUST 拒绝构造）。
	if _, err := plan.Apply(src); err != nil {
		return nil, err
	}
	return plan, nil
}

// Apply 把计划应用到源版本，返回内容更新后的深拷贝（不修改输入、不回写）。
// manifest（含 version）原样保留：版本递增与 heal_history 归 self-heal-tiered。
func (p *PromotionPlan) Apply(src *skillpkg.SkillPackage) (*skillpkg.SkillPackage, error) {
	next, err := deepCopyPackage(src)
	if err != nil {
		return nil, err
	}
	node := next.ActionGraph.Nodes[p.NodeID]
	newRank := map[LocatorKey]float64{}
	for _, c := range p.Changes {
		if c.Change != skillpkg.LocatorRankChanged || c.NewRank == nil {
			return nil, &PlanRejectedError{
				SkillRef: p.SkillRef, NodeID: p.NodeID,
				Constraint: "promotion plan carries only rank_changed entries",
				Detail:     fmt.Sprintf("unexpected change %q for (%s, %q)", c.Change, c.Kind, c.Value),
			}
		}
		newRank[LocatorKey{c.Kind, c.Value}] = *c.NewRank
	}
	for i := range node.TargetLocators {
		if r, ok := newRank[LocatorKey{node.TargetLocators[i].Kind, node.TargetLocators[i].Value}]; ok {
			node.TargetLocators[i].Rank = r
		}
	}
	sortLocatorsByRank(node.TargetLocators)
	next.ActionGraph.Nodes[p.NodeID] = node
	if err := validateApplied(next, p.SkillRef, p.NodeID); err != nil {
		return nil, err
	}
	return next, nil
}

// BuildReplacementPlan 构造加入 add / 移除 remove 的计划。
// add 中 rank ≤ 0 视为无可信 confidence 来源，取该 kind 的梯度先验（spec
// 「新增定位器按先验赋 rank」）；rank > 1 截断为 1；NaN/负 rank 拒绝。
// add 与 remove 身份重叠视为语义矛盾拒绝——rank 调整应表达为 PromotionPlan
// （rank_changed），而非同一身份的 removed+added。
func BuildReplacementPlan(src *skillpkg.SkillPackage, nodeID string, add []skillpkg.Locator, remove []LocatorKey) (*ReplacementPlan, error) {
	node, err := planInteractiveNode(src, nodeID)
	if err != nil {
		return nil, err
	}
	if len(add) == 0 && len(remove) == 0 {
		return nil, &PlanRejectedError{
			SkillRef: src.Manifest.SkillRef, NodeID: nodeID,
			Constraint: "replacement plan must add or remove at least one locator",
			Detail:     "empty add and remove",
		}
	}

	existing := map[LocatorKey]bool{}
	for _, l := range node.TargetLocators {
		existing[LocatorKey{l.Kind, l.Value}] = true
	}
	removeSet := map[LocatorKey]bool{}
	for _, k := range remove {
		if !existing[k] {
			return nil, &PlanRejectedError{
				SkillRef: src.Manifest.SkillRef, NodeID: nodeID,
				Constraint: "removed locator must exist in node",
				Detail:     fmt.Sprintf("(%s, %q) not in target_locators", k.Kind, k.Value),
			}
		}
		removeSet[k] = true
	}

	normalizedAdd := make([]skillpkg.Locator, 0, len(add))
	addSeen := map[LocatorKey]bool{}
	for _, l := range add {
		key := LocatorKey{l.Kind, l.Value}
		if removeSet[key] {
			return nil, &PlanRejectedError{
				SkillRef: src.Manifest.SkillRef, NodeID: nodeID,
				Constraint: "add and remove must not overlap on the same locator identity",
				Detail:     fmt.Sprintf("(%s, %q) appears in both", l.Kind, l.Value),
			}
		}
		if existing[key] || addSeen[key] {
			return nil, &PlanRejectedError{
				SkillRef: src.Manifest.SkillRef, NodeID: nodeID,
				Constraint: "same kind+value must not duplicate within node",
				Detail:     fmt.Sprintf("(%s, %q) already present", l.Kind, l.Value),
			}
		}
		addSeen[key] = true
		switch {
		case math.IsNaN(l.Rank) || l.Rank < 0:
			return nil, &ConfidenceError{Confidence: l.Rank, Reason: "rank must not be NaN or negative"}
		case l.Rank == 0:
			prior, ok := PriorRank(l.Kind)
			if !ok {
				return nil, &UnknownKindError{Kind: l.Kind}
			}
			l.Rank = prior
		case l.Rank > 1:
			l.Rank = 1
		default:
			if _, ok := PriorRank(l.Kind); !ok {
				return nil, &UnknownKindError{Kind: l.Kind}
			}
		}
		normalizedAdd = append(normalizedAdd, l)
	}

	changes := make([]skillpkg.LocatorChange, 0, len(normalizedAdd)+len(remove))
	for _, l := range normalizedAdd {
		changes = append(changes, skillpkg.LocatorChange{Change: skillpkg.LocatorAdded, Kind: l.Kind, Value: l.Value})
	}
	for _, k := range remove {
		changes = append(changes, skillpkg.LocatorChange{Change: skillpkg.LocatorRemoved, Kind: k.Kind, Value: k.Value})
	}
	sortLocatorChanges(changes)

	plan := &ReplacementPlan{
		SkillRef: src.Manifest.SkillRef,
		Version:  src.Manifest.Version,
		NodeID:   nodeID,
		Add:      normalizedAdd,
		Remove:   append([]LocatorKey(nil), remove...),
		Changes:  changes,
	}
	if _, err := plan.Apply(src); err != nil {
		return nil, err
	}
	return plan, nil
}

// Apply 把计划应用到源版本，返回内容更新后的深拷贝（不修改输入、不回写）。
func (p *ReplacementPlan) Apply(src *skillpkg.SkillPackage) (*skillpkg.SkillPackage, error) {
	next, err := deepCopyPackage(src)
	if err != nil {
		return nil, err
	}
	node := next.ActionGraph.Nodes[p.NodeID]
	removeSet := map[LocatorKey]bool{}
	for _, k := range p.Remove {
		removeSet[k] = true
	}
	kept := node.TargetLocators[:0]
	for _, l := range node.TargetLocators {
		if !removeSet[LocatorKey{l.Kind, l.Value}] {
			kept = append(kept, l)
		}
	}
	node.TargetLocators = append(kept, p.Add...)
	sortLocatorsByRank(node.TargetLocators)
	next.ActionGraph.Nodes[p.NodeID] = node
	if err := validateApplied(next, p.SkillRef, p.NodeID); err != nil {
		return nil, err
	}
	return next, nil
}

// planInteractiveNode 取出计划目标节点并校验其为携带定位器的交互节点。
func planInteractiveNode(src *skillpkg.SkillPackage, nodeID string) (skillpkg.Node, error) {
	node, ok := src.ActionGraph.Nodes[nodeID]
	if !ok {
		return skillpkg.Node{}, &PlanRejectedError{
			SkillRef: src.Manifest.SkillRef, NodeID: nodeID,
			Constraint: "target node must exist",
			Detail:     "node not found in action graph",
		}
	}
	if !skillpkg.InteractiveNodeTypes[node.Type] {
		return skillpkg.Node{}, &PlanRejectedError{
			SkillRef: src.Manifest.SkillRef, NodeID: nodeID,
			Constraint: "target node must be interactive",
			Detail:     fmt.Sprintf("node type %q carries no target_locators", node.Type),
		}
	}
	return node, nil
}

// validateApplied 对应用产物做构造期校验（spec：交互节点 ≥2 种不同 kind、
// rank ∈ [0,1]、同 kind+value 不重复、整包过 skillpkg.Validate）。
// ≥2 kind 等约束 Validate 本身也会报，但此处先给出结构化、可分支的错误类别。
func validateApplied(next *skillpkg.SkillPackage, skillRef, nodeID string) error {
	node := next.ActionGraph.Nodes[nodeID]
	kinds := map[skillpkg.LocatorKind]bool{}
	seen := map[LocatorKey]bool{}
	for _, l := range node.TargetLocators {
		kinds[l.Kind] = true
		key := LocatorKey{l.Kind, l.Value}
		if seen[key] {
			return &PlanRejectedError{
				SkillRef: skillRef, NodeID: nodeID,
				Constraint: "same kind+value must not duplicate within node",
				Detail:     fmt.Sprintf("(%s, %q) duplicated after apply", l.Kind, l.Value),
			}
		}
		seen[key] = true
		if math.IsNaN(l.Rank) || l.Rank < 0 || l.Rank > 1 {
			return &PlanRejectedError{
				SkillRef: skillRef, NodeID: nodeID,
				Constraint: "locator rank must be within [0,1]",
				Detail:     fmt.Sprintf("(%s, %q) rank %v", l.Kind, l.Value, l.Rank),
			}
		}
	}
	if len(kinds) < 2 {
		return &PlanRejectedError{
			SkillRef: skillRef, NodeID: nodeID,
			Constraint: "interactive node requires >=2 distinct locator kinds",
			Detail:     fmt.Sprintf("only %d kind(s) remain after apply", len(kinds)),
		}
	}
	doc, err := json.Marshal(next)
	if err != nil {
		return fmt.Errorf("locator: marshal applied package: %w", err)
	}
	if _, report := skillpkg.Validate(doc); !report.Valid() {
		return &PlanRejectedError{
			SkillRef: skillRef, NodeID: nodeID,
			Constraint: "applied package must pass skill-package validation",
			Detail:     report.Error(),
		}
	}
	return nil
}

// reorderPromoted 产出提升后的定位器次序：promoted 首位，
// 其余按（原 rank 降序 → kind 梯度序 → value 字典序）保持确定性相对次序。
func reorderPromoted(locs []skillpkg.Locator, promoted LocatorKey) []skillpkg.Locator {
	out := make([]skillpkg.Locator, 0, len(locs))
	var head skillpkg.Locator
	for _, l := range locs {
		if l.Kind == promoted.Kind && l.Value == promoted.Value {
			head = l
			continue
		}
		out = append(out, l)
	}
	sortLocatorsByRank(out)
	return append([]skillpkg.Locator{head}, out...)
}

// sortLocatorsByRank 按 rank 降序 → kind 梯度序 → value 字典序排序（确定性全序）。
// 未知 kind 不应出现在此路径（构造期已拒绝），按声明兜底排到末尾即可。
func sortLocatorsByRank(locs []skillpkg.Locator) {
	sort.SliceStable(locs, func(i, j int) bool {
		if locs[i].Rank != locs[j].Rank {
			return locs[i].Rank > locs[j].Rank
		}
		oi, iok := KindOrder(locs[i].Kind)
		oj, jok := KindOrder(locs[j].Kind)
		if iok && jok && oi != oj {
			return oi < oj
		}
		if iok != jok {
			return iok
		}
		return locs[i].Value < locs[j].Value
	})
}

// sortLocatorChanges 按 ComputeDiff 的输出序（change 类型 → kind → value）排序，
// 使"计划描述 == diff 输出"可逐字段直接比较。
func sortLocatorChanges(changes []skillpkg.LocatorChange) {
	sort.Slice(changes, func(i, j int) bool {
		if changes[i].Change != changes[j].Change {
			return changes[i].Change < changes[j].Change
		}
		if changes[i].Kind != changes[j].Kind {
			return changes[i].Kind < changes[j].Kind
		}
		return changes[i].Value < changes[j].Value
	})
}

// deepCopyPackage 经 JSON 往返做深拷贝：skillpkg 类型即 JSON 契约镜像，
// 往返无损由其 contract 测试守护，此处复用避免手写逐字段拷贝漂移。
func deepCopyPackage(src *skillpkg.SkillPackage) (*skillpkg.SkillPackage, error) {
	doc, err := json.Marshal(src)
	if err != nil {
		return nil, fmt.Errorf("locator: deep copy marshal: %w", err)
	}
	return skillpkg.Parse(doc)
}
