// finalize.go 实现 ④ 断言与抽取固化并组装技能包（任务 4.5，spec「④ 断言与
// 抽取固化」）：断言候选写为可执行断言（交互节点显式 on_fail=heal）、每个动作
// 节点保证 ≥1 断言（无候选时按动作类型确定性兜底）、extract 固化字段级
// schema 并聚合顶层 output_schema、动作图按去噪后顺序线性成链。
//
// 确定性 id/命名规则（主 agent 文档依据）：
//   - 节点 id：step_id 中 [A-Za-z0-9_-] 外的字符转 "-"；清洗后撞名加 -2/-3… 后缀。
//   - skill_ref：<name 的 slug>@<site>。slug = 小写、[a-z0-9_-] 外转 "-"、
//     压缩连续 "-"、去首尾 "-"，为空时取 "skill"；site 侧的 @ 与空白转 "-"
//     以保证 skill_ref 整体不出现第二个 @ 或空白。
package crystallizer

import (
	"sort"
	"strconv"
	"strings"

	"github.com/WW-AI-Lab/Agent-RPA/internal/recorder"
	"github.com/WW-AI-Lab/Agent-RPA/pkg/skillpkg"
)

// assignNodeIDs 为去噪后留存条目定稿节点 id（step_id → 节点 id，顺序确定）。
func assignNodeIDs(kept []recorder.Entry) map[string]string {
	ids := make(map[string]string, len(kept))
	used := map[string]bool{}
	for _, e := range kept {
		base := cleanNodeID(e.StepID)
		id := base
		for n := 2; used[id]; n++ {
			id = base + "-" + itoa(n)
		}
		used[id] = true
		ids[e.StepID] = id
	}
	return ids
}

// cleanNodeID 把 step_id 清洗为合法节点 id（^[A-Za-z0-9_-]+$）。
func cleanNodeID(stepID string) string {
	var b strings.Builder
	for _, r := range stepID {
		switch {
		case r >= 'A' && r <= 'Z', r >= 'a' && r <= 'z', r >= '0' && r <= '9', r == '_', r == '-':
			b.WriteRune(r)
		default:
			b.WriteByte('-')
		}
	}
	return b.String()
}

// itoa 避免仅为整数转字符串引入 strconv 之外的格式化路径差异（fmt 已在别处使用，
// 这里保留最小实现只是为了热路径可读）。
func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	var digits []byte
	for n > 0 {
		digits = append([]byte{byte('0' + n%10)}, digits...)
		n /= 10
	}
	return string(digits)
}

// buildPackage 组装最终技能包：四步产物 + 可选辅助采纳结果 → skillpkg.SkillPackage。
func buildPackage(
	meta recorder.TraceMeta,
	kept []recorder.Entry,
	nodeIDs map[string]string,
	plan *paramPlan,
	locs map[string][]skillpkg.Locator,
	adoption assistAdoption,
) *skillpkg.SkillPackage {
	nodes := make(map[string]skillpkg.Node, len(kept))
	fingerprints := map[string]string{}
	outputSchema := map[string]any{}

	for i, e := range kept {
		id := nodeIDs[e.StepID]
		next := skillpkg.NextDone
		if i+1 < len(kept) {
			next = nodeIDs[kept[i+1].StepID]
		}
		n := buildNode(e, next, plan, locs)
		if extra, ok := adoption.assertions[id]; ok {
			n.Assertions = append(n.Assertions, extra...)
		}
		// 交互节点显式 on_fail=heal（spec：默认 heal；显式写出让产物自描述，
		// 不依赖读取方的缺省解释）。
		if recorder.InteractiveActions[e.Action] {
			for j := range n.Assertions {
				n.Assertions[j].OnFail = skillpkg.OnFailHeal
			}
		}
		nodes[id] = n

		if e.PageFingerprint != "" {
			fingerprints[id] = e.PageFingerprint
		}
		if e.Action == recorder.ActionExtract {
			aggregateOutputSchema(outputSchema, e.ExtractSchema)
		}
	}

	name := meta.Intent
	if adoption.skillName != "" {
		name = adoption.skillName
	}
	if name == "" {
		name = "unnamed-skill"
	}

	secrets := plan.secrets
	if secrets == nil {
		secrets = []string{}
	}

	pkg := &skillpkg.SkillPackage{
		Manifest: skillpkg.Manifest{
			SkillRef:    slug(name) + "@" + refSite(meta.Site),
			Version:     "0.1.0",
			Site:        meta.Site,
			Name:        name,
			Description: meta.Intent,
			WhenToUse:   "当需要在 " + meta.Site + " 完成：" + meta.Intent,
			Status:      skillpkg.StatusDraft,
		},
		IO: skillpkg.IO{
			Inputs:       plan.inputs,
			Secrets:      secrets,
			OutputSchema: outputSchema,
		},
		ActionGraph: skillpkg.ActionGraph{
			Entry: nodeIDs[kept[0].StepID],
			Nodes: nodes,
		},
		Provenance: skillpkg.Provenance{
			ExploredBy: skillpkg.ExploredBy{
				Model: defaultStr(meta.ExploredByModel, "unknown"),
				At:    defaultStr(meta.StartedAt, "1970-01-01T00:00:00Z"),
			},
		},
	}
	if len(fingerprints) > 0 {
		pkg.Provenance.PageFingerprint = fingerprints
	}
	return pkg
}

// buildNode 把一条留存条目固化为动作图节点（断言的 on_fail 由调用方统一补写）。
func buildNode(e recorder.Entry, next string, plan *paramPlan, locs map[string][]skillpkg.Locator) skillpkg.Node {
	n := skillpkg.Node{
		Type: skillpkg.NodeType(e.Action),
		// intent 是 schema 必填：条目缺意图描述时以动作类型兜底，保证产物合法。
		Intent: defaultStr(e.Intent, string(e.Action)),
		Next:   next,
	}
	if recorder.InteractiveActions[e.Action] {
		n.TargetLocators = locs[e.StepID]
	}
	rendered, hasInput := plan.render(e.StepID)

	switch e.Action {
	case recorder.ActionNavigate:
		n.Args = &skillpkg.NodeArgs{URL: rendered}
	case recorder.ActionTypeText:
		n.Args = &skillpkg.NodeArgs{Text: &rendered}
	case recorder.ActionSelect:
		if e.Semantic != nil && e.Semantic.Select != nil {
			n.Args = &skillpkg.NodeArgs{Select: crystallizeSelect(e.Semantic.Select, rendered, hasInput)}
		} else {
			// 旧轨迹没有 value/label/index 区分，仅能保持 legacy option。
			n.Args = &skillpkg.NodeArgs{Option: &rendered}
		}
	case recorder.ActionScroll:
		if e.Semantic != nil && e.Semantic.Scroll != nil {
			n.Args = &skillpkg.NodeArgs{Scroll: crystallizeScroll(e.Semantic.Scroll)}
		} else if delta, err := strconv.Atoi(rendered); err == nil {
			// 兼容旧轨迹：旧录制只能表达无方向/单位的 delta。
			n.Args = &skillpkg.NodeArgs{Delta: &delta}
		}
	case recorder.ActionWait:
		// 条件取值规则（确定性，文档化）：首个断言候选 expr → 主输入值 → 意图描述。
		cond := ""
		switch {
		case len(e.Assertions) > 0 && e.Assertions[0].Expr != "":
			cond = e.Assertions[0].Expr
		case hasInput:
			cond = rendered
		default:
			cond = e.Intent
		}
		n.Args = &skillpkg.NodeArgs{Condition: &cond}
	case recorder.ActionExtract:
		n.Schema = e.ExtractSchema
	}
	if e.Semantic != nil {
		if n.Args == nil && (e.Semantic.WaitPolicy != "" || e.Semantic.TimeoutMS != nil || e.Semantic.RequireFocus) {
			n.Args = &skillpkg.NodeArgs{}
		}
		if n.Args != nil {
			n.Args.WaitPolicy = e.Semantic.WaitPolicy
			n.Args.TimeoutMS = e.Semantic.TimeoutMS
			if e.Semantic.RequireFocus {
				requireFocus := true
				n.Args.RequireFocus = &requireFocus
			}
		}
		if e.Semantic.Importance != "" {
			n.BehaviorHint = &skillpkg.BehaviorHint{Importance: e.Semantic.Importance}
		}
	}

	n.Assertions = hardenAssertions(e, n)
	return n
}

func crystallizeSelect(in *recorder.SelectSemantic, rendered string, hasInput bool) *skillpkg.SelectOption {
	out := &skillpkg.SelectOption{Index: in.Index}
	if in.Value != nil {
		value := *in.Value
		if hasInput {
			value = rendered
		}
		out.Value = &value
	}
	if in.Label != nil {
		label := *in.Label
		if hasInput {
			label = rendered
		}
		out.Label = &label
	}
	return out
}

func crystallizeScroll(in *recorder.ScrollSemantic) *skillpkg.ScrollIntent {
	out := &skillpkg.ScrollIntent{
		Direction:     in.Direction,
		Distance:      in.Distance,
		Unit:          in.Unit,
		ReadingIntent: in.ReadingIntent,
	}
	if in.Container != "" {
		out.Container = &in.Container
	}
	if in.ScrollIntoViewTarget != "" {
		out.ScrollIntoViewTarget = &in.ScrollIntoViewTarget
	}
	return out
}

// hardenAssertions 把断言候选写为可执行断言；无合法候选时按动作类型确定性兜底
// （spec：每个动作节点 ≥1 断言）。
func hardenAssertions(e recorder.Entry, n skillpkg.Node) []skillpkg.Assertion {
	var out []skillpkg.Assertion
	if e.Semantic != nil && e.Semantic.Postcondition != nil {
		c := e.Semantic.Postcondition
		if c.Expr != "" && validAssertionKind(c.Kind) {
			out = append(out, skillpkg.Assertion{Kind: c.Kind, Expr: c.Expr})
		}
	}
	for _, c := range e.Assertions {
		if c.Expr == "" || !validAssertionKind(c.Kind) {
			continue
		}
		if len(out) > 0 && out[0].Kind == c.Kind && out[0].Expr == c.Expr {
			continue
		}
		out = append(out, skillpkg.Assertion{Kind: c.Kind, Expr: c.Expr})
	}
	if len(out) > 0 {
		return out
	}

	switch e.Action {
	case recorder.ActionNavigate:
		return []skillpkg.Assertion{{Kind: skillpkg.AssertURLMatches, Expr: n.Args.URL}}
	case recorder.ActionWait:
		return []skillpkg.Assertion{{Kind: skillpkg.AssertCustom, Expr: *n.Args.Condition}}
	case recorder.ActionExtract:
		return []skillpkg.Assertion{{Kind: skillpkg.AssertNonempty, Expr: firstOutputField(e)}}
	default: // 交互节点：目标元素出现即视为动作生效的最保守判据
		if len(n.TargetLocators) > 0 {
			return []skillpkg.Assertion{{Kind: skillpkg.AssertElementAppears, Expr: n.TargetLocators[0].Value}}
		}
		return nil
	}
}

// firstOutputField 取 extract 步的首个输出字段名：优先 OutputFields 声明序，
// 缺省取 schema 字段名字典序首个（确定性）。
func firstOutputField(e recorder.Entry) string {
	if len(e.OutputFields) > 0 {
		return e.OutputFields[0]
	}
	keys := make([]string, 0, len(e.ExtractSchema))
	for k := range e.ExtractSchema {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	if len(keys) > 0 {
		return keys[0]
	}
	return ""
}

// aggregateOutputSchema 把 extract 字段按图序聚合进顶层 output_schema；
// 节点内字段按名字典序，同名后者覆盖（确定性）。
func aggregateOutputSchema(dst map[string]any, fields map[string]skillpkg.ExtractField) {
	if len(fields) == 0 {
		return
	}
	props, _ := dst["properties"].(map[string]any)
	if props == nil {
		props = map[string]any{}
	}
	keys := make([]string, 0, len(fields))
	for k := range fields {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		props[k] = map[string]any{"type": fields[k].Type}
	}
	dst["type"] = "object"
	dst["properties"] = props
}

func validAssertionKind(k skillpkg.AssertionKind) bool {
	switch k {
	case skillpkg.AssertURLMatches, skillpkg.AssertElementAppears, skillpkg.AssertElementVisible,
		skillpkg.AssertValueEquals, skillpkg.AssertTextContains, skillpkg.AssertNonempty,
		skillpkg.AssertCountGTE, skillpkg.AssertCustom:
		return true
	}
	return false
}

// slug 生成 skill_ref 的名字段（规则见文件头注释）。
func slug(name string) string {
	var b strings.Builder
	for _, r := range strings.ToLower(name) {
		switch {
		case r >= 'a' && r <= 'z', r >= '0' && r <= '9', r == '_', r == '-':
			b.WriteRune(r)
		default:
			b.WriteByte('-')
		}
	}
	s := b.String()
	for strings.Contains(s, "--") {
		s = strings.ReplaceAll(s, "--", "-")
	}
	s = strings.Trim(s, "-")
	if s == "" {
		return "skill"
	}
	return s
}

// refSite 清洗 skill_ref 的 site 段：@ 与空白转 "-"，防止 skill_ref 出现
// 第二个 @ 或空白破坏 ^[^@\s]+@[^@\s]+$ 约束（manifest.site 本体保留原值）。
func refSite(site string) string {
	return strings.Map(func(r rune) rune {
		switch r {
		case '@', ' ', '\t', '\n', '\r':
			return '-'
		}
		return r
	}, site)
}

func defaultStr(v, fallback string) string {
	if v == "" {
		return fallback
	}
	return v
}
