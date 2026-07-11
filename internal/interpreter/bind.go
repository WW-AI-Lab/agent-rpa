// bind.go 实现入口变量绑定（tasks 2.2，spec「入口变量绑定与 Vault 解引用」）：
// ${inputs.*} / ${<loop-var>.*} / ${steps.<id>.out.*} 三类引用语法，语义与
// pkg/skillpkg validate_bindings.go 的静态校验逐字对齐。无法解析的引用返回
// *BindError 中止回放，绝不静默置空。
//
// %vault:...% 占位不在本文件处理：绑定只做 ${...} 求值，机密占位原样保留，
// 由传输边界（synth.go 的 secret_ref 分支）或断言比对（assert.go）按 I-5
// 纪律消费。
package interpreter

import (
	"encoding/json"
	"fmt"
	"regexp"
	"strconv"
)

// varRefPattern 与 skillpkg validate_bindings.go 的定义一致（各自未导出，
// 本地镜像；契约测试守护两者不漂移）。
var varRefPattern = regexp.MustCompile(`\$\{([^{}]*)\}`)

// bind 渲染字符串中的全部 ${...} 引用。整串恰为单一引用时返回原生类型值
// （loop limit 的 ${inputs.topN} 需要数值而非字符串）；混合文本做字符串插值。
func (e *engine) bind(nodeID, s string) (any, error) {
	matches := varRefPattern.FindAllStringSubmatchIndex(s, -1)
	if len(matches) == 0 {
		return s, nil
	}
	// 整串单引用：保留原生类型。
	if len(matches) == 1 && matches[0][0] == 0 && matches[0][1] == len(s) {
		return e.resolveRef(nodeID, s[matches[0][2]:matches[0][3]])
	}
	out := make([]byte, 0, len(s)+16)
	last := 0
	for _, m := range matches {
		out = append(out, s[last:m[0]]...)
		v, err := e.resolveRef(nodeID, s[m[2]:m[3]])
		if err != nil {
			return nil, err
		}
		out = append(out, stringify(v)...)
		last = m[1]
	}
	out = append(out, s[last:]...)
	return string(out), nil
}

// bindString 是 bind 的字符串形态便捷入口（节点参数多为字符串）。
func (e *engine) bindString(nodeID, s string) (string, error) {
	v, err := e.bind(nodeID, s)
	if err != nil {
		return "", err
	}
	return stringify(v), nil
}

// resolveRef 解析单条引用体（不含 ${}）。三类语法之外一律 BindError。
func (e *engine) resolveRef(nodeID, ref string) (any, error) {
	full := "${" + ref + "}"
	parts := splitRef(ref)
	if ref == "" || len(parts) == 0 {
		return nil, &BindError{NodeID: nodeID, Ref: full, Reason: "引用为空"}
	}

	switch parts[0] {
	case "inputs":
		if len(parts) < 2 || parts[1] == "" {
			return nil, &BindError{NodeID: nodeID, Ref: full, Reason: "缺少输入变量名（应为 ${inputs.<name>}）"}
		}
		v, ok := e.rc.Input(parts[1])
		if !ok {
			return nil, &BindError{NodeID: nodeID, Ref: full,
				Reason: fmt.Sprintf("输入 %q 未声明或未绑定", parts[1])}
		}
		return v, nil

	case "steps":
		if len(parts) < 4 || parts[2] != "out" {
			return nil, &BindError{NodeID: nodeID, Ref: full, Reason: "格式非法（应为 ${steps.<id>.out.<field>}）"}
		}
		v, ok := e.rc.StepOutput(parts[1], parts[3])
		if !ok {
			return nil, &BindError{NodeID: nodeID, Ref: full,
				Reason: fmt.Sprintf("节点 %q 尚未执行或未产出字段 %q", parts[1], parts[3])}
		}
		return v, nil

	default:
		return e.resolveLoopVar(nodeID, full, parts)
	}
}

// resolveLoopVar 解析 ${<var>} / ${<var>.<field>}：<var> 必须是当前活跃的
// loop 迭代变量。裸引用渲染为迭代项的 Scope 定位表达（blueprint 07 §2 的
// "scope": "${card}" 用法）；字段引用取迭代项字段。
func (e *engine) resolveLoopVar(nodeID, full string, parts []string) (any, error) {
	v, ok := e.rc.LoopVar(parts[0])
	if !ok {
		return nil, &BindError{NodeID: nodeID, Ref: full,
			Reason: fmt.Sprintf("变量 %q 不是 inputs/steps 引用，也不是活跃的 loop 迭代变量", parts[0])}
	}
	item, isItem := v.(LoopItem)
	if len(parts) == 1 {
		if isItem {
			return item.Scope, nil
		}
		return v, nil
	}
	if !isItem {
		return nil, &BindError{NodeID: nodeID, Ref: full,
			Reason: fmt.Sprintf("迭代变量 %q 不含字段 %q", parts[0], parts[1])}
	}
	f, ok := item.Fields[parts[1]]
	if !ok {
		return nil, &BindError{NodeID: nodeID, Ref: full,
			Reason: fmt.Sprintf("迭代项无字段 %q", parts[1])}
	}
	return f, nil
}

// splitRef 按 '.' 切分引用体。steps 引用的字段名可含点（steps.<id>.out.<a.b>）
// 不在契约内，按简单切分处理（与静态校验一致）。
func splitRef(ref string) []string {
	var parts []string
	start := 0
	for i := 0; i < len(ref); i++ {
		if ref[i] == '.' {
			parts = append(parts, ref[start:i])
			start = i + 1
		}
	}
	parts = append(parts, ref[start:])
	return parts
}

// stringify 把绑定值渲染为字符串（插值与定位表达使用）。
func stringify(v any) string {
	switch t := v.(type) {
	case string:
		return t
	case json.Number:
		return t.String()
	case float64:
		return strconv.FormatFloat(t, 'f', -1, 64)
	case bool:
		return strconv.FormatBool(t)
	case nil:
		return ""
	default:
		return fmt.Sprintf("%v", t)
	}
}

// bindLimit 把 loop 的 limit（常量或 ${...} 引用）求值为非负整数上限；
// nil 表示无上限。
func (e *engine) bindLimit(nodeID string, limit any) (int, bool, error) {
	switch t := limit.(type) {
	case nil:
		return 0, false, nil
	case string:
		v, err := e.bind(nodeID, t)
		if err != nil {
			return 0, false, err
		}
		return parseLimit(nodeID, v)
	default:
		return parseLimit(nodeID, t)
	}
}

func parseLimit(nodeID string, v any) (int, bool, error) {
	switch t := v.(type) {
	case int:
		return t, true, nil
	case int64:
		return int(t), true, nil
	case float64:
		return int(t), true, nil
	case json.Number:
		n, err := t.Int64()
		if err != nil {
			return 0, false, &BindError{NodeID: nodeID, Ref: t.String(), Reason: "loop limit 必须是整数"}
		}
		return int(n), true, nil
	case string:
		n, err := strconv.Atoi(t)
		if err != nil {
			return 0, false, &BindError{NodeID: nodeID, Ref: t, Reason: "loop limit 必须是整数"}
		}
		return n, true, nil
	default:
		return 0, false, &BindError{NodeID: nodeID, Ref: fmt.Sprintf("%v", v), Reason: "loop limit 类型非法"}
	}
}
