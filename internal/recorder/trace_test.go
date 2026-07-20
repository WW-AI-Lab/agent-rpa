// trace_test.go 验证录制轨迹的即时追加、快照语义、并发安全与输入来源标注
// （spec：边探索边即时录制 / 标注输入来源以支撑参数化，任务 3.2 / 3.5）。
package recorder

import (
	"fmt"
	"reflect"
	"strings"
	"sync"
	"testing"

	"github.com/WW-AI-Lab/Agent-RPA/pkg/skillpkg"
)

// clickEntry 构造一条携带全部四类原料（语义类型/意图/定位器候选/断言候选）的
// 合法 click 条目，作为各测试的基准输入。
func clickEntry(stepID string) Entry {
	return Entry{
		StepID: stepID,
		Action: ActionClick,
		Intent: "点击搜索按钮",
		Input:  &InputBinding{Source: SourceConstant, Value: "确定"},
		Locators: []LocatorCandidate{
			{Kind: skillpkg.LocatorAX, Value: "role=button name=搜索"},
			{Kind: skillpkg.LocatorCSS, Value: "#search-btn"},
		},
		Assertions: []AssertionCandidate{
			{Kind: skillpkg.AssertElementAppears, Expr: ".results"},
		},
		PageFingerprint: "deadbeefdeadbeefdeadbeefdeadbeef",
	}
}

// Scenario: 成功动作即时进入录制轨迹。
func TestAppendImmediatelyVisible(t *testing.T) {
	tr := NewTrace(TraceMeta{RunID: "run-1", Site: "example.com"})
	if err := tr.Append(clickEntry("s1")); err != nil {
		t.Fatalf("Append: %v", err)
	}

	// 不等 Run 结束，追加后立即可读——即时录制是本条 spec 的核心承诺。
	got := tr.Entries()
	if len(got) != 1 {
		t.Fatalf("Entries 长度 = %d, want 1", len(got))
	}
	e := got[0]
	if e.Action != ActionClick {
		t.Errorf("语义类型 = %q, want %q", e.Action, ActionClick)
	}
	if e.Intent == "" {
		t.Error("意图描述缺失")
	}
	if len(e.Locators) < 2 {
		t.Errorf("定位器候选数 = %d, want >= 2", len(e.Locators))
	}
	if len(e.Assertions) == 0 {
		t.Error("断言候选缺失")
	}
	if e.Input == nil || e.Input.Source != SourceConstant {
		t.Errorf("输入来源标注 = %+v, want constant", e.Input)
	}

	// 追加第二条后顺序与真实探索顺序一致。
	if err := tr.Append(clickEntry("s2")); err != nil {
		t.Fatalf("Append s2: %v", err)
	}
	got = tr.Entries()
	if got[0].StepID != "s1" || got[1].StepID != "s2" {
		t.Errorf("条目顺序 = [%s, %s], want [s1, s2]", got[0].StepID, got[1].StepID)
	}
}

// Scenario: 抽取动作记录字段 schema。
func TestAppendExtractSchemaPreserved(t *testing.T) {
	schema := map[string]skillpkg.ExtractField{
		"price": {
			Locator:  skillpkg.LocatorRef{Kind: skillpkg.LocatorCSS, Value: ".price", Scope: ".card"},
			Type:     "string",
			Regex:    `\d+(\.\d+)?`,
			Attr:     "data-price",
			Required: true,
		},
		"商品名": {
			Locator: skillpkg.LocatorRef{Kind: skillpkg.LocatorAX, Value: "role=heading"},
			Type:    "string",
		},
	}
	outputs := []string{"price", "商品名"}

	tr := NewTrace(TraceMeta{RunID: "run-1"})
	err := tr.Append(Entry{
		StepID:            "s-extract",
		Action:            ActionExtract,
		Intent:            "抽取商品价格与名称",
		Assertions:        []AssertionCandidate{NonemptyAssertion("price")},
		ExtractResultType: "list",
		ExtractScope:      ".card",
		ExtractSchema:     schema,
		ExtractSnapshotID: "snapshot-7",
		ExtractEpoch:      7,
		ExtractProvenance: []ExtractionProvenance{{
			SchemaPointer: "$.0.price", SourceLocator: ".price", Ref: 17,
			SourceChannel: "SNAPSHOT_CHANNEL_DOM_SUMMARY", SourceKind: "EXTRACTION_SOURCE_KIND_ATTRIBUTE",
			Attribute: "data-price", Conversion: "regex->string", SnapshotID: "snapshot-7", Epoch: 7,
		}},
		OutputFields: outputs,
	})
	if err != nil {
		t.Fatalf("Append extract: %v", err)
	}

	// schema 与产出字段名是结晶期 extract 节点与步间数据流的唯一原料，必须无损保留。
	got := tr.Entries()[0]
	if !reflect.DeepEqual(got.ExtractSchema, schema) {
		t.Errorf("ExtractSchema 未被完整保留:\ngot  %+v\nwant %+v", got.ExtractSchema, schema)
	}
	if !reflect.DeepEqual(got.OutputFields, outputs) {
		t.Errorf("OutputFields = %v, want %v", got.OutputFields, outputs)
	}
	if got.ExtractResultType != "list" || got.ExtractScope != ".card" ||
		got.ExtractSnapshotID != "snapshot-7" || got.ExtractEpoch != 7 || len(got.ExtractProvenance) != 1 {
		t.Errorf("抽取定位/snapshot/provenance 未完整保留: %+v", got)
	}
}

func TestAppendRejections(t *testing.T) {
	cases := []struct {
		name    string
		setup   func(t *testing.T, tr *Trace)
		entry   Entry
		wantSub string
	}{
		{
			name:    "缺少 step_id",
			entry:   Entry{Action: ActionClick, Intent: "点击"},
			wantSub: "step_id",
		},
		{
			name:    "白名单外动作",
			entry:   Entry{StepID: "s1", Action: "hover", Intent: "悬停"},
			wantSub: "白名单",
		},
		{
			name: "重复 step_id",
			setup: func(t *testing.T, tr *Trace) {
				if err := tr.Append(clickEntry("s1")); err != nil {
					t.Fatalf("预置条目失败: %v", err)
				}
			},
			entry:   clickEntry("s1"),
			wantSub: "已存在",
		},
		{
			name:    "关闭后追加",
			setup:   func(t *testing.T, tr *Trace) { tr.Close() },
			entry:   clickEntry("s2"),
			wantSub: "已关闭",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			tr := NewTrace(TraceMeta{RunID: "run-1"})
			if tc.setup != nil {
				tc.setup(t, tr)
			}
			err := tr.Append(tc.entry)
			if err == nil {
				t.Fatal("期望拒绝，实际成功")
			}
			if !strings.Contains(err.Error(), tc.wantSub) {
				t.Fatalf("错误信息 %q 未包含 %q", err, tc.wantSub)
			}
		})
	}
}

func TestEntriesReturnsSnapshot(t *testing.T) {
	tr := NewTrace(TraceMeta{RunID: "run-1"})
	if err := tr.Append(clickEntry("s1")); err != nil {
		t.Fatalf("Append: %v", err)
	}

	// 消费方改写返回切片不得污染轨迹本体——审计与结晶依赖轨迹不可变。
	snap := tr.Entries()
	snap[0] = clickEntry("tampered")
	_ = append(snap, clickEntry("extra"))

	got := tr.Entries()
	if len(got) != 1 || got[0].StepID != "s1" {
		t.Errorf("内部轨迹被外部改写污染: %+v", got)
	}
}

func TestMark(t *testing.T) {
	tr := NewTrace(TraceMeta{RunID: "run-1"})
	if err := tr.Append(clickEntry("s1")); err != nil {
		t.Fatalf("Append: %v", err)
	}
	if err := tr.Mark("s1", VerdictDeadEnd); err != nil {
		t.Fatalf("Mark dead_end: %v", err)
	}
	if got := tr.Entries()[0].Verdict; got != VerdictDeadEnd {
		t.Errorf("Verdict = %q, want %q", got, VerdictDeadEnd)
	}
	if err := tr.Mark("s1", "maybe"); err == nil {
		t.Error("非法判定值未被拒绝")
	}
	if err := tr.Mark("missing", VerdictOK); err == nil {
		t.Error("不存在的 step 未被拒绝")
	}
}

// 配 -race 运行：act/extract 采集与审计读取可交错是 Trace 的并发承诺。
func TestAppendConcurrent(t *testing.T) {
	tr := NewTrace(TraceMeta{RunID: "run-c"})
	const n = 64
	var wg sync.WaitGroup
	errs := make(chan error, n)
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			if err := tr.Append(clickEntry(fmt.Sprintf("s%d", i))); err != nil {
				errs <- err
			}
		}(i)
	}
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_ = tr.Entries()
			_ = tr.Closed()
		}()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Errorf("并发 Append 失败: %v", err)
	}
	if got := len(tr.Entries()); got != n {
		t.Fatalf("条目数 = %d, want %d", got, n)
	}
}

// Scenario: 标注来自意图参数的输入 / 标注机密输入来源（任务 3.5）。
func TestInputSourceAnnotation(t *testing.T) {
	cases := []struct {
		name       string
		input      *InputBinding
		wantErr    bool
		wantSub    string
		notContain string // 错误信息不得回显的内容（机密明文）
	}{
		{
			name:  "constant 常量值",
			input: &InputBinding{Source: SourceConstant, Value: "iphone 15"},
		},
		{
			name:  "intent_param 带 param_hint",
			input: &InputBinding{Source: SourceIntentParam, Value: "深圳", ParamHint: "city"},
		},
		{
			name:  "step_output 步间引用",
			input: &InputBinding{Source: SourceStepOutput, FromStepID: "s0", FromField: "price"},
		},
		{
			name:  "secret 占位引用",
			input: &InputBinding{Source: SourceSecret, Value: "%vault:site.login%"},
		},
		{
			name:       "secret 明文被拒",
			input:      &InputBinding{Source: SourceSecret, Value: "hunter2-plaintext"},
			wantErr:    true,
			wantSub:    "占位",
			notContain: "hunter2-plaintext",
		},
		{
			// 机密伪装成常量是绕过脱敏的典型路径，必须在入口堵死。
			name:    "constant 携带 vault 占位被拒",
			input:   &InputBinding{Source: SourceConstant, Value: "%vault:site.login%"},
			wantErr: true,
			wantSub: "secret",
		},
		{
			name:    "intent_param 携带 vault 占位被拒",
			input:   &InputBinding{Source: SourceIntentParam, Value: "%vault:site.token%"},
			wantErr: true,
			wantSub: "secret",
		},
		{
			name:    "step_output 缺 from_step_id",
			input:   &InputBinding{Source: SourceStepOutput, FromField: "price"},
			wantErr: true,
			wantSub: "from_step_id",
		},
		{
			name:    "step_output 缺 from_field",
			input:   &InputBinding{Source: SourceStepOutput, FromStepID: "s0"},
			wantErr: true,
			wantSub: "from_field",
		},
		{
			name:    "未知来源被拒",
			input:   &InputBinding{Source: "env"},
			wantErr: true,
			wantSub: "非法输入来源",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			tr := NewTrace(TraceMeta{RunID: "run-input"})
			err := tr.Append(Entry{StepID: "s1", Action: ActionTypeText, Intent: "填写输入框", Input: tc.input})
			if tc.wantErr {
				if err == nil {
					t.Fatal("期望拒绝，实际通过")
				}
				if !strings.Contains(err.Error(), tc.wantSub) {
					t.Fatalf("错误信息 %q 未包含 %q", err, tc.wantSub)
				}
				if tc.notContain != "" && strings.Contains(err.Error(), tc.notContain) {
					t.Fatalf("错误信息回显了机密明文: %q", err)
				}
				// 被拒条目不得残留在轨迹中——轨迹里永远见不到明文（I-5）。
				if len(tr.Entries()) != 0 {
					t.Fatal("被拒条目进入了轨迹")
				}
				return
			}
			if err != nil {
				t.Fatalf("合法来源被误拒: %v", err)
			}
			if got := tr.Entries()[0].Input; !reflect.DeepEqual(got, tc.input) {
				t.Fatalf("输入来源标注未被原样保留: %+v", got)
			}
		})
	}
}

func TestActionSemanticValidationAndPreservation(t *testing.T) {
	value := "price-asc"
	tr := NewTrace(TraceMeta{RunID: "run-semantic"})
	entry := Entry{
		StepID: "s1", Action: ActionSelect, Intent: "按价格排序",
		Input: &InputBinding{Source: SourceIntentParam, Value: value, ParamHint: "sort"},
		Semantic: &ActionSemantic{
			Select: &SelectSemantic{Value: &value}, WaitPolicy: "networkidle",
			Postcondition: &AssertionCandidate{Kind: skillpkg.AssertValueEquals, Expr: value},
			RequireFocus:  true,
		},
	}
	if err := tr.Append(entry); err != nil {
		t.Fatalf("合法语义动作被拒绝: %v", err)
	}
	if got := tr.Entries()[0].Semantic; !reflect.DeepEqual(got, entry.Semantic) {
		t.Fatalf("录制语义未原样保留: got=%+v want=%+v", got, entry.Semantic)
	}

	label := "Price"
	bad := Entry{
		StepID: "s2", Action: ActionSelect, Intent: "歧义选择",
		Semantic: &ActionSemantic{Select: &SelectSemantic{Value: &value, Label: &label}},
	}
	if err := tr.Append(bad); err == nil || !strings.Contains(err.Error(), "只能设置一个") {
		t.Fatalf("歧义 select 未被拒绝: %v", err)
	}

	zero := 0.0
	badScroll := Entry{
		StepID: "s3", Action: ActionScroll, Intent: "零距离滚动",
		Semantic: &ActionSemantic{Scroll: &ScrollSemantic{Direction: "down", Distance: &zero, Unit: "css_pixel"}},
	}
	if err := tr.Append(badScroll); err == nil || !strings.Contains(err.Error(), "正数") {
		t.Fatalf("零距离 scroll 未被拒绝: %v", err)
	}

	intoView := Entry{
		StepID: "s4", Action: ActionScroll, Intent: "滚入视口",
		Semantic: &ActionSemantic{Scroll: &ScrollSemantic{ScrollIntoViewTarget: "#checkout"}},
	}
	if err := tr.Append(intoView); err != nil {
		t.Fatalf("scroll_into_view-only 语义被误拒: %v", err)
	}
}
