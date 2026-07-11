package skillpkg

import (
	"encoding/json"
	"fmt"
	"strings"
)

// i2FieldBlacklist 是时序/轨迹字段名黑名单（设计 D2：兜开放结构的防线）。
// key 为归一化形态（小写、去 _ 和 -），以覆盖 delayMs / delay_ms / DELAY_MS 等写法。
// 注意 timeout_ms 是 wait 条件的失败边界而非回放节奏参数，不在黑名单（types.go 注释）。
var i2FieldBlacklist = map[string]bool{
	// 轨迹/录制
	"trajectory":      true,
	"mousepath":       true,
	"mousetrajectory": true,
	"recordedframes":  true,
	// 时序
	"timing":             true,
	"timings":            true,
	"delay":              true,
	"delays":             true,
	"delayms":            true,
	"interval":           true,
	"intervals":          true,
	"intervalms":         true,
	"typingdelay":        true,
	"typedelay":          true,
	"keydelay":           true,
	"keystrokedelay":     true,
	"keystrokeinterval":  true,
	"keystrokeintervals": true,
	"clickdelay":         true,
	"pausems":            true,
	"sleepms":            true,
}

// checkInvariantI2 扫描任意层级的时序/轨迹字段黑名单（任务 2.4）。
// 以原始 JSON 为准：黑名单要覆盖开放结构（output_schema、extract schema、
// page_fingerprint 等）内部，解析后的 pkg 类型会丢掉未知字段。
func checkInvariantI2(doc []byte, _ *SkillPackage, report *Report) {
	var root any
	if err := json.Unmarshal(doc, &root); err != nil {
		// 非法 JSON 已由结构层报告。
		return
	}
	scanI2(root, "", false, report)
}

// scanI2 递归遍历 JSON 值。inBehaviorHint 表示当前位于某个 behavior_hint 对象内部：
// 其中任何数值一律拒绝（只允许语义档位字符串枚举）。
func scanI2(v any, path string, inBehaviorHint bool, report *Report) {
	switch t := v.(type) {
	case map[string]any:
		for _, k := range sortedKeys(t) {
			childPath := path + "/" + escapePtrToken(k)
			if i2FieldBlacklist[normalizeFieldName(k)] {
				report.Add(childPath, CategoryInvariantI2,
					fmt.Sprintf("字段 %q 属于时序/轨迹类参数，违反 I-2（技能包只存\"做什么\"，时序/轨迹回放时按身份画像重采样）", k))
			}
			scanI2(t[k], childPath, inBehaviorHint || k == "behavior_hint", report)
		}
	case []any:
		for i, e := range t {
			scanI2(e, fmt.Sprintf("%s/%d", path, i), inBehaviorHint, report)
		}
	case float64, json.Number:
		if inBehaviorHint {
			report.Add(path, CategoryInvariantI2,
				fmt.Sprintf("behavior_hint 中出现数值 %v，违反 I-2：行为提示只允许语义档位字符串枚举，禁止数值时序参数", t))
		}
	}
}

// normalizeFieldName 归一化字段名：小写并去掉 _ / -，用于黑名单比对。
func normalizeFieldName(k string) string {
	k = strings.ToLower(k)
	k = strings.ReplaceAll(k, "_", "")
	return strings.ReplaceAll(k, "-", "")
}
