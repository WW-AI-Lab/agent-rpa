// guard_test.go 是 recorder 侧 I-2 守护测试（任务 7.1，design D3 双重守护第一重）：
// 录制条目字段集合是白名单，任何时序/轨迹字段（鼠标轨迹、时间戳节奏、按键间隔、
// 停顿时长）都不可能进入录制轨迹。
package recorder

import (
	"reflect"
	"strings"
	"testing"

	"github.com/WW-AI-Lab/Agent-RPA/pkg/skillpkg"
)

func TestGuardEntryAcceptsLegalEntry(t *testing.T) {
	entries := []Entry{
		clickEntry("s1"),
		{
			StepID: "s2",
			Action: ActionExtract,
			Intent: "抽取价格",
			ExtractSchema: map[string]skillpkg.ExtractField{
				"price": {
					Locator: skillpkg.LocatorRef{Kind: skillpkg.LocatorCSS, Value: ".price", Scope: ".card"},
					Type:    "string",
					Regex:   `\d+`,
					Attr:    "data-price",
				},
			},
			OutputFields: []string{"price"},
			Assertions:   []AssertionCandidate{NonemptyAssertion("price")},
		},
		{
			StepID: "s3",
			Action: ActionTypeText,
			Intent: "输入机密",
			Input:  &InputBinding{Source: SourceSecret, Value: "%vault:site.login%"},
		},
		{
			StepID: "s4", Action: ActionScroll, Intent: "阅读结果",
			Semantic: &ActionSemantic{
				Scroll:     &ScrollSemantic{Direction: "down", Distance: floatPtr(1200), Unit: "css_pixel", Container: "#results", ReadingIntent: true},
				WaitPolicy: "networkidle", TimeoutMS: intPtr(2000), RequireFocus: true,
				Postcondition: &AssertionCandidate{Kind: skillpkg.AssertElementVisible, Expr: "#last"},
			},
		},
	}
	for _, e := range entries {
		if err := GuardEntry(e); err != nil {
			t.Errorf("合法条目 %s 被守护误拒: %v", e.StepID, err)
		}
	}
}

func floatPtr(v float64) *float64 { return &v }

func intPtr(v int) *int { return &v }

// Scenario: 白名单外字段被拒绝——分别在顶层、嵌套对象、数组元素、input 内
// 注入时序/轨迹字段，全部被拒且错误信息指明违规字段。
func TestGuardEntryDocRejectsTimingFields(t *testing.T) {
	cases := []struct {
		name     string
		doc      string
		badField string
	}{
		{
			name:     "顶层 mouse_path",
			doc:      `{"step_id":"s1","action":"click","intent":"点击","mouse_path":[[1,2],[3,4]]}`,
			badField: "mouse_path",
		},
		{
			name:     "嵌套 timing 对象",
			doc:      `{"step_id":"s1","action":"click","intent":"点击","timing":{"start_ms":10,"end_ms":90}}`,
			badField: "timing",
		},
		{
			name:     "locators 元素内 delay_ms",
			doc:      `{"step_id":"s1","action":"click","intent":"点击","locators":[{"kind":"css","value":"#btn","delay_ms":120}]}`,
			badField: "delay_ms",
		},
		{
			name:     "input 内 keystroke_intervals",
			doc:      `{"step_id":"s1","action":"type","intent":"输入","input":{"source":"constant","value":"abc","keystroke_intervals":[80,95,70]}}`,
			badField: "keystroke_intervals",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := GuardEntryDoc([]byte(tc.doc))
			if err == nil {
				t.Fatalf("含时序字段 %q 的条目未被拒绝", tc.badField)
			}
			if !strings.Contains(err.Error(), tc.badField) {
				t.Fatalf("错误信息 %q 未包含违规字段名 %q", err, tc.badField)
			}
		})
	}
}

// extract_schema 第一层 key 是抽取字段名（数据），任意命名合法；
// 但它不能成为白名单的逃逸口——字段值内部仍受白名单约束。
func TestGuardEntryDocExtractSchemaOpenKeys(t *testing.T) {
	legal := `{"step_id":"s1","action":"extract","intent":"抽取",
		"extract_result_type":"list","extract_scope":".card",
		"extract_snapshot_id":"snapshot-7","extract_epoch":7,
		"extract_schema":{
			"price":{"locator":{"kind":"css","value":".price"},"type":"string","required":true},
			"商品名":{"locator":{"kind":"ax","value":"role=heading"},"type":"string"}
		},
		"extract_provenance":[{"schema_pointer":"$.0.price","source_locator":".price","ref":17,
			"source_channel":"SNAPSHOT_CHANNEL_DOM_SUMMARY","source_kind":"EXTRACTION_SOURCE_KIND_TEXT",
			"snapshot_id":"snapshot-7","epoch":7}]}`
	if err := GuardEntryDoc([]byte(legal)); err != nil {
		t.Fatalf("extract_schema 合法字段名被误拒: %v", err)
	}

	smuggled := `{"step_id":"s1","action":"extract","intent":"抽取",
		"extract_schema":{
			"price":{"locator":{"kind":"css","value":".price"},"type":"string","delay_ms":50}
		}}`
	err := GuardEntryDoc([]byte(smuggled))
	if err == nil {
		t.Fatal("经 extract_schema 夹带的 delay_ms 未被拒绝")
	}
	if !strings.Contains(err.Error(), "delay_ms") {
		t.Fatalf("错误信息 %q 未包含违规字段名 delay_ms", err)
	}
}

func TestGuardEntryDocRejectsMalformedJSON(t *testing.T) {
	if err := GuardEntryDoc([]byte(`{"step_id":`)); err == nil {
		t.Error("非法 JSON 未被拒绝")
	}
}

// Scenario: 录制条目不含时序字段——用反射走查 Entry 及全部嵌套结构的 JSON tag，
// 证明结构体能序列化出的 key 全部落在白名单内，时序字段无藏身之处（编译期防线
// 与运行期白名单一致，两重防线之间无缝隙）。
func TestEntryStructKeysAllWhitelisted(t *testing.T) {
	keys := map[string]bool{}
	collectJSONKeys(t, reflect.TypeOf(Entry{}), keys, map[reflect.Type]bool{})

	for k := range keys {
		if !entryFieldWhitelist[k] {
			t.Errorf("Entry 结构可序列化出白名单外的 key %q，两重防线出现缝隙", k)
		}
	}

	// 白名单语义走查：任何一个可能出现的 key 都不得是时序/轨迹类命名。
	timingHints := []string{
		"mouse", "path", "trajectory", "timing", "timestamp",
		"delay", "interval", "pause", "duration", "speed", "keystroke",
	}
	for k := range keys {
		for _, hint := range timingHints {
			if strings.Contains(strings.ToLower(k), hint) {
				t.Errorf("Entry 存在疑似时序/轨迹字段 %q（命中 %q）", k, hint)
			}
		}
	}
}

// collectJSONKeys 递归收集结构体（含嵌套 struct/slice/map/pointer）的全部 JSON key。
// map 的 key 是数据（如 extract_schema 的字段名），只深入其 value 类型。
func collectJSONKeys(t *testing.T, typ reflect.Type, keys map[string]bool, visited map[reflect.Type]bool) {
	t.Helper()
	switch typ.Kind() {
	case reflect.Pointer, reflect.Slice, reflect.Array:
		collectJSONKeys(t, typ.Elem(), keys, visited)
	case reflect.Map:
		collectJSONKeys(t, typ.Elem(), keys, visited)
	case reflect.Struct:
		if visited[typ] {
			return
		}
		visited[typ] = true
		for i := 0; i < typ.NumField(); i++ {
			f := typ.Field(i)
			if !f.IsExported() {
				continue
			}
			tag := f.Tag.Get("json")
			if tag == "-" {
				continue
			}
			name, _, _ := strings.Cut(tag, ",")
			if name == "" {
				name = f.Name
			}
			keys[name] = true
			collectJSONKeys(t, f.Type, keys, visited)
		}
	}
}
