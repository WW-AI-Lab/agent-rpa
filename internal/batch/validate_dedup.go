// validate_dedup.go 实现业务键去重（tasks 3.4，spec parameter-template
// 「业务键去重」，R13）：可选的一列或多列组合业务键——同批重复者首行
// 保留、其余标记 skipped（原因入行状态，结果汇聚可见）；键值写入
// Row.BusinessKey 随行透传（切片 C 映射进 WorkItem.BusinessKey，供
// Work Queue 跨批次幂等去重消费）。未指定业务键时不隐式去重。
package batch

import (
	"encoding/json"
	"fmt"
	"strings"
)

// DedupRows 按业务键去重（原地标记并返回同一切片）。keyColumns 为空 =
// 未指定业务键，原样返回、不隐式去重；重复行保留 BusinessKey（审计可见）
// 但置 RowSkipped，不进入批量执行。
func DedupRows(rows []Row, keyColumns []string) []Row {
	if len(keyColumns) == 0 {
		return rows
	}
	seen := make(map[string]string, len(rows)) // 组合键 → 首现行 RowID
	for i := range rows {
		key := businessKey(rows[i].Inputs, keyColumns)
		rows[i].BusinessKey = key
		if first, ok := seen[key]; ok {
			rows[i].Status = RowSkipped
			rows[i].Reason = fmt.Sprintf("业务键重复（与行 %s 相同）", first)
			continue
		}
		seen[key] = rows[i].RowID
	}
	return rows
}

// businessKey 把键列的规范化值编码为一个 JSON 数组。键列在该行未绑定
// （可选列空且无 default）时以 null 参与——缺失本身是键语义的一部分，
// 两行同缺即同键，且与显式空字符串保持区分。
func businessKey(inputs map[string]any, keyColumns []string) string {
	parts := make([]any, len(keyColumns))
	for i, col := range keyColumns {
		parts[i] = inputs[col]
	}
	raw, err := json.Marshal(parts)
	if err == nil {
		return string(raw)
	}
	// 规范化行值域均可 JSON 编码；兜底只保护未来类型扩展不 panic。
	fallback := make([]string, len(parts))
	for i, part := range parts {
		fallback[i] = keyPart(part)
	}
	return strings.Join(fallback, "\x1f")
}

// keyPart 是 JSON 编码异常时的保守兜底。正常路径由 businessKey 把组合值
// 整体编码为 JSON 数组，字符串转义、类型边界和 map key 排序共同避免拼接
// 碰撞，并确保跨重试/续跑得到稳定业务键。
func keyPart(v any) string {
	switch x := v.(type) {
	case nil:
		return ""
	case string:
		return x
	case json.Number:
		return x.String()
	default:
		return fmt.Sprintf("%v", x)
	}
}
