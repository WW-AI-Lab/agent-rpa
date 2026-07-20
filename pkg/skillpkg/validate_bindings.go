package skillpkg

import (
	"encoding/json"
	"fmt"
	"regexp"
	"sort"
	"strings"
)

var (
	varRefPattern   = regexp.MustCompile(`\$\{([^{}]*)\}`)
	vaultRefPattern = regexp.MustCompile(`%vault:[^%\s]+%`)
)

// validateBindings 做变量绑定语义校验（任务 2.3）：
// ${inputs.*} / ${<loop-var>.*} / ${steps.<id>.out.*} 可解析，
// %vault:...% 引用已在 io.secrets 声明。
// 结构校验失败时仍在残缺数据上尽力而为，不 panic。
func validateBindings(pkg *SkillPackage, report *Report) {
	nodes := pkg.ActionGraph.Nodes
	loopBodies := collectLoopBodies(nodes)

	for _, id := range sortedNodeIDs(nodes) {
		n := nodes[id]
		base := "/action_graph/nodes/" + escapePtrToken(id)
		for _, sv := range nodeStringValues(base, n) {
			checkVarRefs(pkg, loopBodies, id, sv.path, sv.value, report)
		}
	}

	checkVaultDeclarations(pkg, report)
}

type stringValue struct {
	path  string
	value string
}

// nodeStringValues 枚举节点上全部可含变量引用的字符串位置。
func nodeStringValues(base string, n Node) []stringValue {
	var out []stringValue
	add := func(path, v string) {
		if v != "" {
			out = append(out, stringValue{path: base + path, value: v})
		}
	}
	addPtr := func(path string, v *string) {
		if v != nil {
			add(path, *v)
		}
	}

	add("/intent", n.Intent)
	add("/scope", n.Scope)
	add("/cond", n.Cond)
	add("/collect_into", n.CollectInto)
	add("/reason", n.Reason)

	if n.Args != nil {
		add("/args/url", n.Args.URL)
		addPtr("/args/text", n.Args.Text)
		if n.Args.Select != nil {
			addPtr("/args/select/value", n.Args.Select.Value)
			addPtr("/args/select/label", n.Args.Select.Label)
		}
		if n.Args.Scroll != nil {
			addPtr("/args/scroll/container", n.Args.Scroll.Container)
			addPtr("/args/scroll/scroll_into_view_target", n.Args.Scroll.ScrollIntoViewTarget)
		}
		addPtr("/args/option", n.Args.Option)
		addPtr("/args/target", n.Args.Target)
		addPtr("/args/condition", n.Args.Condition)
	}
	for i, loc := range n.TargetLocators {
		add(fmt.Sprintf("/target_locators/%d/value", i), loc.Value)
		add(fmt.Sprintf("/target_locators/%d/scope", i), loc.Scope)
	}
	for i, a := range n.Assertions {
		add(fmt.Sprintf("/assertions/%d/expr", i), a.Expr)
	}
	if n.Assertion != nil {
		add("/assertion/expr", n.Assertion.Expr)
	}
	if n.Over != nil {
		add("/over/value", n.Over.Value)
		add("/over/scope", n.Over.Scope)
		if limit, ok := n.Over.Limit.(string); ok {
			add("/over/limit", limit)
		}
	}
	for _, field := range sortedKeys(n.Schema) {
		f := n.Schema[field]
		fbase := "/schema/" + escapePtrToken(field)
		add(fbase+"/locator/value", f.Locator.Value)
		add(fbase+"/locator/scope", f.Locator.Scope)
	}
	if n.Request != nil {
		add("/request/url", n.Request.URL)
		add("/request/body", n.Request.Body)
		for _, k := range sortedKeys(n.Request.Headers) {
			add("/request/headers/"+escapePtrToken(k), n.Request.Headers[k])
		}
	}
	return out
}

// checkVarRefs 解析字符串中全部 ${...} 引用并逐条校验可解析性。
func checkVarRefs(pkg *SkillPackage, loopBodies map[string]map[string]bool, nodeID, path, value string, report *Report) {
	for _, m := range varRefPattern.FindAllStringSubmatch(value, -1) {
		ref := m[1]
		parts := strings.Split(ref, ".")
		switch {
		case ref == "":
			report.Add(path, CategorySemantic, "变量引用 ${} 为空")
		case parts[0] == "inputs":
			if len(parts) < 2 || parts[1] == "" {
				report.Add(path, CategorySemantic,
					fmt.Sprintf("变量引用 ${%s} 缺少输入变量名（应为 ${inputs.<name>}）", ref))
				continue
			}
			if _, ok := pkg.IO.Inputs[parts[1]]; !ok {
				report.Add(path, CategorySemantic,
					fmt.Sprintf("引用了未声明的输入变量 %q（${%s}），io.inputs 未声明", parts[1], ref))
			}
		case parts[0] == "steps":
			if len(parts) < 4 || parts[2] != "out" {
				report.Add(path, CategorySemantic,
					fmt.Sprintf("步间数据流引用 ${%s} 格式非法（应为 ${steps.<id>.out.<field>}）", ref))
				continue
			}
			if _, ok := pkg.ActionGraph.Nodes[parts[1]]; !ok {
				report.Add(path, CategorySemantic,
					fmt.Sprintf("步间数据流引用 ${%s} 指向不存在的节点 %q", ref, parts[1]))
			}
		default:
			checkLoopVarRef(pkg, loopBodies, nodeID, path, ref, parts[0], report)
		}
	}
}

// checkLoopVarRef 校验 ${<var>} / ${<var>.<field>}：
// <var> 必须是某个 loop 的 as 变量，且引用所在节点位于该 loop 的循环体作用域内。
func checkLoopVarRef(pkg *SkillPackage, loopBodies map[string]map[string]bool, nodeID, path, ref, varName string, report *Report) {
	declared := false
	for loopID, n := range pkg.ActionGraph.Nodes {
		if n.Type != NodeLoop || n.As != varName {
			continue
		}
		declared = true
		if loopBodies[loopID][nodeID] {
			return
		}
	}
	if declared {
		report.Add(path, CategorySemantic,
			fmt.Sprintf("变量 %q（${%s}）是 loop 迭代变量，但节点 %q 不在其循环体作用域内", varName, ref, nodeID))
		return
	}
	report.Add(path, CategorySemantic,
		fmt.Sprintf("引用了未声明的变量 %q（${%s}）：不是 io.inputs 输入、steps 输出或任何 loop 的 as 变量", varName, ref))
}

// checkVaultDeclarations 扫描包内全部字符串值（io.secrets 声明本身除外），
// 每个 %vault:...% 引用必须已在 io.secrets 声明。
func checkVaultDeclarations(pkg *SkillPackage, report *Report) {
	declared := map[string]bool{}
	for _, s := range pkg.IO.Secrets {
		declared[s] = true
	}

	raw, err := json.Marshal(pkg)
	if err != nil {
		return
	}
	var doc any
	if err := json.Unmarshal(raw, &doc); err != nil {
		return
	}

	walkStrings(doc, "", func(path, s string) {
		if strings.HasPrefix(path, "/io/secrets/") {
			return
		}
		for _, ref := range vaultRefPattern.FindAllString(s, -1) {
			if !declared[ref] {
				report.Add(path, CategorySemantic,
					fmt.Sprintf("机密引用 %s 未在 io.secrets 声明；机密引用必须先在 io.secrets 声明", ref))
			}
		}
	})
}

// walkStrings 递归遍历 JSON 值，对每个字符串叶子回调（path 为 JSON Pointer）。
func walkStrings(v any, path string, fn func(path, s string)) {
	switch t := v.(type) {
	case string:
		fn(path, t)
	case map[string]any:
		for _, k := range sortedKeys(t) {
			walkStrings(t[k], path+"/"+escapePtrToken(k), fn)
		}
	case []any:
		for i, e := range t {
			walkStrings(e, fmt.Sprintf("%s/%d", path, i), fn)
		}
	}
}

func sortedKeys[V any](m map[string]V) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}
