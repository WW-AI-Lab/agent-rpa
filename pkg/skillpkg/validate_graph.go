package skillpkg

import (
	"fmt"
	"sort"
)

// validateGraph 做动作图语义校验（任务 2.2）：
// entry 存在、引用可解析、全节点可达、交互节点 ≥2 个 kind 互异定位器、
// 非控制流动作节点 ≥1 断言、loop 必含 over/as/body_entry。
//
// 结构校验失败时本函数仍会在残缺数据上运行：全部检查做 nil/零值保护，
// 缺失字段留给结构层报告，不重复也不 panic。
func validateGraph(pkg *SkillPackage, report *Report) {
	nodes := pkg.ActionGraph.Nodes
	entry := pkg.ActionGraph.Entry

	if entry != "" {
		if _, ok := nodes[entry]; !ok {
			report.Add("/action_graph/entry", CategorySemantic,
				fmt.Sprintf("entry %q 不存在于 nodes", entry))
		}
	}
	if len(nodes) == 0 {
		return
	}

	ids := sortedNodeIDs(nodes)
	loopBodies := collectLoopBodies(nodes)
	inLoopBody := map[string]bool{}
	for _, body := range loopBodies {
		for id := range body {
			inLoopBody[id] = true
		}
	}

	for _, id := range ids {
		n := nodes[id]
		base := "/action_graph/nodes/" + escapePtrToken(id)

		checkNodeRef(report, base+"/next", id, n.Next, nodes, inLoopBody[id])
		checkNodeRef(report, base+"/then", id, n.Then, nodes, inLoopBody[id])
		checkNodeRef(report, base+"/else", id, n.Else, nodes, inLoopBody[id])
		checkNodeRef(report, base+"/body_entry", id, n.BodyEntry, nodes, inLoopBody[id])

		if InteractiveNodeTypes[n.Type] {
			kinds := map[LocatorKind]bool{}
			for _, loc := range n.TargetLocators {
				kinds[loc.Kind] = true
			}
			switch {
			case len(n.TargetLocators) < 2:
				report.Add(base+"/target_locators", CategorySemantic,
					fmt.Sprintf("交互节点 %q 需要 ≥2 个不同 kind 的定位器，当前 %d 个", id, len(n.TargetLocators)))
			case len(kinds) < 2:
				report.Add(base+"/target_locators", CategorySemantic,
					fmt.Sprintf("交互节点 %q 的定位器 kind 必须互异，当前全部为 %q", id, n.TargetLocators[0].Kind))
			}
		}

		if ActionNodeTypes[n.Type] && len(n.Assertions) == 0 {
			report.Add(base+"/assertions", CategorySemantic,
				fmt.Sprintf("动作节点 %q（type=%s）必须至少携带一个断言", id, n.Type))
		}

		if n.Type == NodeLoop {
			if n.Over == nil {
				report.Add(base+"/over", CategorySemantic,
					fmt.Sprintf("loop 节点 %q 缺失 over（迭代来源）", id))
			}
			if n.As == "" {
				report.Add(base+"/as", CategorySemantic,
					fmt.Sprintf("loop 节点 %q 缺失 as（迭代变量名）", id))
			}
			if n.BodyEntry == "" {
				report.Add(base+"/body_entry", CategorySemantic,
					fmt.Sprintf("loop 节点 %q 缺失 body_entry（循环体入口）", id))
			}
		}
	}

	// 可达性：entry 沿 next/body_entry/then/else 可达全部节点。
	if _, ok := nodes[entry]; ok {
		reached := reachableFrom(entry, nodes)
		// 逐节点报告：错误路径直接指向不可达节点，便于结晶器按路径定位修复。
		for _, id := range ids {
			if !reached[id] {
				report.Add("/action_graph/nodes/"+escapePtrToken(id), CategorySemantic,
					fmt.Sprintf("节点 %q 从 entry %q 不可达", id, entry))
			}
		}
	}
}

// checkNodeRef 校验单条节点引用：空引用跳过（缺失由 schema/其他规则管），
// 目标必须是存在的节点 id 或哨兵 done；loop_back 仅在循环体内部的节点上合法。
func checkNodeRef(report *Report, path, fromID, ref string, nodes map[string]Node, fromInLoopBody bool) {
	switch ref {
	case "", NextDone:
		return
	case NextLoopBack:
		if !fromInLoopBody {
			report.Add(path, CategorySemantic,
				fmt.Sprintf("节点 %q 使用了 %q，但该节点不在任何 loop 循环体内", fromID, NextLoopBack))
		}
		return
	}
	if _, ok := nodes[ref]; !ok {
		report.Add(path, CategorySemantic,
			fmt.Sprintf("节点 %q 引用了不存在的节点 %q", fromID, ref))
	}
}

// collectLoopBodies 计算每个 loop 节点的循环体作用域：
// 从 body_entry 沿 next/then/else/嵌套 body_entry 可达、且不越过 loop_back/done 的节点集合。
// validateBindings 复用它判定 loop 变量引用是否在作用域内。
func collectLoopBodies(nodes map[string]Node) map[string]map[string]bool {
	bodies := map[string]map[string]bool{}
	for id, n := range nodes {
		if n.Type != NodeLoop || n.BodyEntry == "" {
			continue
		}
		body := map[string]bool{}
		walkBody(n.BodyEntry, nodes, body)
		bodies[id] = body
	}
	return bodies
}

func walkBody(id string, nodes map[string]Node, seen map[string]bool) {
	if id == "" || id == NextDone || id == NextLoopBack || seen[id] {
		return
	}
	n, ok := nodes[id]
	if !ok {
		return
	}
	seen[id] = true
	walkBody(n.Next, nodes, seen)
	walkBody(n.Then, nodes, seen)
	walkBody(n.Else, nodes, seen)
	walkBody(n.BodyEntry, nodes, seen)
}

// reachableFrom 计算从 entry 沿全部控制流边可达的节点集合。
func reachableFrom(entry string, nodes map[string]Node) map[string]bool {
	seen := map[string]bool{}
	walkBody(entry, nodes, seen)
	return seen
}

func sortedNodeIDs(nodes map[string]Node) []string {
	ids := make([]string, 0, len(nodes))
	for id := range nodes {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	return ids
}
