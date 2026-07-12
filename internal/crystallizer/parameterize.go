// parameterize.go 实现 ② 参数化与机密占位（任务 4.3，spec「② 参数化与机密占位」）：
// 按 Recorder 的输入来源标注四分——intent_param 提升为 ${inputs.*} 并登记变量
// schema；step_output 表达为 ${steps.<id>.out.*} 步间引用；secret 原样保留
// %vault:...% 占位并登记 io.secrets（I-5：明文机密不进产物）；constant 固化字面量。
//
// 确定性命名规则（无 Agent 时的默认策略，I-6）：
//   - 有 ParamHint：小写化，[a-z0-9_] 外的字符转 _，首字符非字母加 "param_" 前缀；
//     同一 hint 复用同一 input，不同 hint 清洗后撞名时加 _2/_3… 序号后缀。
//   - 无 ParamHint：按无名输入首次出现顺序命名 param_1/param_2…。
package crystallizer

import (
	"fmt"
	"regexp"
	"sort"
	"strings"

	"github.com/WW-AI-Lab/Agent-RPA/internal/recorder"
	"github.com/WW-AI-Lab/Agent-RPA/pkg/skillpkg"
)

// identPattern 与 skillpkg schema 的 io.inputs propertyNames 约束一致。
var identPattern = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)

// valueRef 是一个动作主输入参数化后的表达。inputName 非空时渲染为
// ${inputs.<name>}——保留名字间接层是为了让可选认知辅助的重命名在渲染前
// 仍可介入（assist.go）；其余情形 literal 在参数化期即定稿
// （常量字面量 / %vault:...% 占位 / ${steps...} 引用）。
type valueRef struct {
	inputName string
	literal   string
}

// paramPlan 是参数化步骤的产物，供 ④ 固化与可选辅助消费。
type paramPlan struct {
	// inputOrder 按输入变量首次出现顺序排列（辅助重命名的采纳顺序依据）。
	inputOrder []string
	inputs     map[string]skillpkg.InputSpec
	// secrets 已排序去重（io.secrets 的最终形态）。
	secrets []string
	// resolved 按 step_id 索引每步主输入的参数化结果。
	resolved map[string]valueRef
}

// render 渲染某步主输入的最终字符串；该步无主输入时 ok=false。
func (p *paramPlan) render(stepID string) (value string, ok bool) {
	ref, ok := p.resolved[stepID]
	if !ok {
		return "", false
	}
	if ref.inputName != "" {
		return "${inputs." + ref.inputName + "}", true
	}
	return ref.literal, true
}

// rename 把输入变量 old 更名为 new（认知辅助采纳路径专用）。
// 调用方保证 new 合法且不与现有名冲突。
func (p *paramPlan) rename(old, new string) {
	for i, n := range p.inputOrder {
		if n == old {
			p.inputOrder[i] = new
		}
	}
	p.inputs[new] = p.inputs[old]
	delete(p.inputs, old)
	for k, ref := range p.resolved {
		if ref.inputName == old {
			ref.inputName = new
			p.resolved[k] = ref
		}
	}
}

// parameterize 对去噪后留存条目执行参数化。nodeIDs 是 step_id → 节点 id 映射
// （步间引用 ${steps.<节点 id>.out.*} 必须用清洗后的节点 id，与动作图键一致）。
func parameterize(kept []recorder.Entry, nodeIDs map[string]string) *paramPlan {
	plan := &paramPlan{
		inputs:   map[string]skillpkg.InputSpec{},
		resolved: map[string]valueRef{},
	}
	hintToName := map[string]string{}
	usedNames := map[string]bool{}
	secretSeen := map[string]bool{}
	unnamed := 0

	for _, e := range kept {
		if e.Input == nil {
			continue
		}
		in := *e.Input
		switch in.Source {
		case recorder.SourceIntentParam:
			if in.ParamHint != "" {
				if name, ok := hintToName[in.ParamHint]; ok {
					// 同 hint 复用同一 input：多步引用同一意图参数。
					plan.resolved[e.StepID] = valueRef{inputName: name}
					continue
				}
			}
			var base string
			if in.ParamHint == "" {
				unnamed++
				base = fmt.Sprintf("param_%d", unnamed)
			} else {
				base = cleanParamName(in.ParamHint)
			}
			name := uniqueName(base, usedNames)
			usedNames[name] = true
			if in.ParamHint != "" {
				hintToName[in.ParamHint] = name
			}
			plan.inputOrder = append(plan.inputOrder, name)
			plan.inputs[name] = skillpkg.InputSpec{Type: "string", Required: true, Desc: e.Intent}
			plan.resolved[e.StepID] = valueRef{inputName: name}

		case recorder.SourceStepOutput:
			plan.resolved[e.StepID] = valueRef{
				literal: fmt.Sprintf("${steps.%s.out.%s}", nodeIDs[in.FromStepID], in.FromField),
			}

		case recorder.SourceSecret:
			// 值本身就是 %vault:...% 占位（recorder 入口强制，I-5），原样固化。
			plan.resolved[e.StepID] = valueRef{literal: in.Value}
			if !secretSeen[in.Value] {
				secretSeen[in.Value] = true
				plan.secrets = append(plan.secrets, in.Value)
			}

		default: // SourceConstant：探索期具体值固化为字面量
			plan.resolved[e.StepID] = valueRef{literal: in.Value}
		}
	}
	sort.Strings(plan.secrets)
	return plan
}

// cleanParamName 把 ParamHint 清洗为合法输入变量名（^[A-Za-z_][A-Za-z0-9_]*$）。
func cleanParamName(hint string) string {
	var b strings.Builder
	for _, r := range strings.ToLower(hint) {
		switch {
		case r >= 'a' && r <= 'z', r >= '0' && r <= '9', r == '_':
			b.WriteRune(r)
		default:
			b.WriteByte('_')
		}
	}
	name := b.String()
	// 首字符非小写字母（数字/下划线/被转写字符）加前缀，保证首字符是字母：
	// schema 允许下划线开头，但统一加前缀让不同 hint 的产物形态一致可预测。
	if name[0] < 'a' || name[0] > 'z' {
		name = "param_" + name
	}
	return name
}

// uniqueName 在 base 撞名时追加 _2/_3… 序号后缀（确定性冲突消解）。
func uniqueName(base string, used map[string]bool) string {
	if !used[base] {
		return base
	}
	for n := 2; ; n++ {
		cand := fmt.Sprintf("%s_%d", base, n)
		if !used[cand] {
			return cand
		}
	}
}
