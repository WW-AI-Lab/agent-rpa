// guard.go 是 I-2 双重守护的第一重（design D3）：录制条目字段白名单。
//
// Entry 结构本身封闭（编译期防线），本文件再对序列化形态做运行期白名单扫描，
// 防御两类侵蚀路径：① 未来给 Entry 加字段时忘记评审（新字段不在白名单即被拒）；
// ② 采集逻辑经开放结构（extract_schema 的字段名之外的嵌套）夹带时序数据。
// 第二重守护是 pkg/skillpkg validator 的 I-2 黑名单否定式校验。
package recorder

import (
	"encoding/json"
	"fmt"
)

// entryFieldWhitelist 是录制条目允许出现的全部 JSON key（spec：只记录"做什么"）。
// 白名单之外的任何 key（尤其 trajectory/timing/delay 等时序类）一律拒绝。
var entryFieldWhitelist = map[string]bool{
	// Entry 顶层
	"step_id": true, "action": true, "intent": true,
	"input": true, "locators": true, "insufficient_locators": true,
	"assertions": true, "page_fingerprint": true, "semantic": true,
	"extract_result_type": true, "extract_scope": true,
	"extract_schema": true, "extract_snapshot_id": true, "extract_epoch": true,
	"extract_provenance": true, "output_fields": true, "verdict": true,
	// InputBinding
	"source": true, "value": true, "param_hint": true,
	"from_step_id": true, "from_field": true,
	// ActionSemantic / SelectSemantic / ScrollSemantic
	"select": true, "scroll": true, "wait_policy": true, "timeout_ms": true, "postcondition": true,
	"require_focus": true, "importance": true,
	"label": true, "index": true, "direction": true, "distance": true,
	"unit": true, "container": true, "scroll_into_view_target": true,
	"reading_intent": true,
	// LocatorCandidate / AssertionCandidate / skillpkg.ExtractField
	"kind": true, "scope": true, "expr": true,
	"locator": true, "type": true, "regex": true, "attr": true, "required": true,
	// ExtractionProvenance
	"schema_pointer": true, "source_locator": true, "ref": true,
	"source_channel": true, "source_kind": true, "attribute": true,
	"conversion": true, "snapshot_id": true, "epoch": true,
}

// GuardEntry 校验一条录制条目的序列化形态只含白名单字段。
// Append 的必经路径：白名单外字段被拒绝，不静默忽略（spec scenario）。
func GuardEntry(e Entry) error {
	doc, err := json.Marshal(e)
	if err != nil {
		return fmt.Errorf("recorder: 序列化录制条目失败: %w", err)
	}
	return GuardEntryDoc(doc)
}

// GuardEntryDoc 对任意 JSON 形态的录制条目做字段白名单扫描。
// extract_schema 的第一层 key 是抽取字段名（数据而非 schema 字段），跳过
// 白名单比对，但其值的内部结构仍受白名单约束。
func GuardEntryDoc(doc []byte) error {
	var root any
	if err := json.Unmarshal(doc, &root); err != nil {
		return fmt.Errorf("recorder: 录制条目不是合法 JSON: %w", err)
	}
	return walkGuard(root, "", false)
}

func walkGuard(v any, path string, keysAreData bool) error {
	switch t := v.(type) {
	case map[string]any:
		for k, child := range t {
			childPath := path + "/" + k
			if !keysAreData && !entryFieldWhitelist[k] {
				return fmt.Errorf("recorder: 字段 %q（%s）不在录制白名单内，违反 I-2（只记录\"做什么\"，时序/轨迹由回放期重采样）", k, childPath)
			}
			// extract_schema 下一层的 key 是抽取字段名（数据）；再往内又是 schema 字段。
			if err := walkGuard(child, childPath, !keysAreData && k == "extract_schema"); err != nil {
				return err
			}
		}
	case []any:
		for i, e := range t {
			if err := walkGuard(e, fmt.Sprintf("%s/%d", path, i), false); err != nil {
				return err
			}
		}
	}
	return nil
}
