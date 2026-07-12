// inputs.go 实现输入 schema 校验（tasks 2.1，spec「技能包加载与输入校验」）：
// 必填缺失/类型不匹配/传入未声明输入一律拒绝启动，可选输入取契约 default。
// 校验发生在任何浏览器动作之前（Run 的第一步）。
package interpreter

import (
	"encoding/json"
	"fmt"
	"sort"

	"github.com/WW-AI-Lab/Agent-RPA/pkg/skillpkg"
)

// validateInputs 按 io.inputs 校验调用方输入并返回绑定后的输入表。
// 一次运行聚合全部错误（与 skillpkg validator 的报告风格一致）。
func validateInputs(specs map[string]skillpkg.InputSpec, provided map[string]any) (map[string]any, error) {
	bound := make(map[string]any, len(specs))
	verr := &InputError{}

	for _, name := range sortedSpecNames(specs) {
		spec := specs[name]
		v, ok := provided[name]
		if !ok {
			switch {
			case spec.Required:
				verr.Missing = append(verr.Missing, name)
			case spec.Default != nil:
				bound[name] = spec.Default
			}
			continue
		}
		if !typeMatches(spec.Type, v) {
			verr.WrongType = append(verr.WrongType,
				fmt.Sprintf("%s: 期望 %s，实际 %T", name, spec.Type, v))
			continue
		}
		bound[name] = v
	}

	var undeclared []string
	for name := range provided {
		if _, ok := specs[name]; !ok {
			undeclared = append(undeclared, name)
		}
	}
	sort.Strings(undeclared)
	verr.Undeclared = undeclared

	if len(verr.Missing) > 0 || len(verr.WrongType) > 0 || len(verr.Undeclared) > 0 {
		return nil, verr
	}
	return bound, nil
}

// typeMatches 按契约 type 检查值形态。契约外的 type 字符串不做本地判定
// （schema 校验已保证枚举合法；此处宽进以免与契约演进脱节）。
func typeMatches(declared string, v any) bool {
	switch declared {
	case "string":
		_, ok := v.(string)
		return ok
	case "number", "integer":
		switch n := v.(type) {
		case int, int32, int64:
			return true
		case float32:
			// integer 声明必须拒绝带小数部分的浮点值，与 float64 同规则：
			// 精度宽度不改变"整数性"判定。
			return declared == "number" || float64(n) == float64(int64(n))
		case float64:
			return declared == "number" || n == float64(int64(n))
		case json.Number:
			if declared == "number" {
				return true
			}
			_, err := n.Int64()
			return err == nil
		}
		return false
	case "boolean":
		_, ok := v.(bool)
		return ok
	case "array":
		_, ok := v.([]any)
		return ok
	case "object":
		_, ok := v.(map[string]any)
		return ok
	}
	return true
}

func sortedSpecNames(specs map[string]skillpkg.InputSpec) []string {
	names := make([]string, 0, len(specs))
	for n := range specs {
		names = append(names, n)
	}
	sort.Strings(names)
	return names
}
