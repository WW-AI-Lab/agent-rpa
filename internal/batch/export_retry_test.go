// export_retry_test.go 覆盖 tasks 5.3 的三组完成标准：重试模板含且仅含
// failed 行 / 表头+`#` 注释行布局与参数模板同构（手工断言首两行形态）/
// 行值序列化往返语义一致与业务键沿用。再导入形成重试批次的跨切片联测
// （5.3↔3.1）归主 agent 汇总（tasks 7.2）。
package batch

import (
	"bytes"
	"encoding/csv"
	"encoding/json"
	"reflect"
	"strconv"
	"strings"
	"testing"

	"github.com/WW-AI-Lab/Agent-RPA/pkg/skillpkg"
)

// retryTestColumnSet 构造覆盖全部输入类型的列模型（含 _identity）：
// bool/object/number/string/array/int + 身份别名列，序列化往返全类型覆盖。
func retryTestColumnSet(t *testing.T) *ColumnSet {
	t.Helper()
	inputs := map[string]skillpkg.InputSpec{
		"query": {Type: "string", Required: true, Desc: "搜索关键词"},
		"topN":  {Type: "int", Default: json.Number("10"), Desc: "取前 N 条 range=1..50"},
		"price": {Type: "number", Desc: "价格上限"},
		"flag":  {Type: "bool", Desc: "是否包邮"},
		"tags":  {Type: "array", Desc: "标签集合"},
		"meta":  {Type: "object", Desc: "扩展参数"},
	}
	doc := testSkillDoc(t, "search@example.com", "1.0.0", inputs, []string{"login"}, nil)
	pkg, err := skillpkg.Parse(doc)
	if err != nil {
		t.Fatalf("解析测试技能文档失败: %v", err)
	}
	return DeriveColumnsFromPackage(pkg, "1.0.0")
}

func parseRetryCSV(t *testing.T, data []byte) [][]string {
	t.Helper()
	r := csv.NewReader(bytes.NewReader(data))
	r.FieldsPerRecord = -1
	records, err := r.ReadAll()
	if err != nil {
		t.Fatalf("重试模板 CSV 读回失败: %v", err)
	}
	return records
}

func TestRetryTemplateOnlyFailedRows(t *testing.T) {
	cs := retryTestColumnSet(t)
	rows := []Row{
		{RowID: "1", Status: RowSuccess, Inputs: map[string]any{"query": "ok"}},
		{RowID: "10", Status: RowFailed, Inputs: map[string]any{"query": "后失败行"}},
		{RowID: "2", Status: RowFailed, Inputs: map[string]any{"query": "先失败行"}},
		{RowID: "3", Status: RowSkipped, Inputs: map[string]any{"query": "dup"}},
		{RowID: "4", Status: RowPending, Inputs: map[string]any{"query": "未完成"}},
	}
	records := parseRetryCSV(t, RetryTemplateCSV(cs, rows, nil))
	data := records[2:] // 首两行 = 表头 + 注释
	if len(data) != 2 {
		t.Fatalf("重试模板数据行数 = %d, want 2（仅 failed 行）", len(data))
	}
	// 行序按 RowID 数值序（"10" 在 "2" 之后）。
	if data[0][0] != "2" || data[1][0] != "10" {
		t.Fatalf("重试模板 _row_id 序 = [%s %s], want [2 10]", data[0][0], data[1][0])
	}
	for _, rec := range data {
		if rec[0] == "1" || rec[0] == "3" || rec[0] == "4" {
			t.Errorf("非 failed 行 %s 混入重试模板", rec[0])
		}
	}
}

func TestRetryTemplateLayoutMatchesTemplate(t *testing.T) {
	cs := retryTestColumnSet(t)
	records := parseRetryCSV(t, RetryTemplateCSV(cs, []Row{
		{RowID: "1", Status: RowFailed, Inputs: map[string]any{"query": "q"}},
	}, nil))
	if len(records) < 2 {
		t.Fatalf("重试模板至少含表头+注释两行, got %d", len(records))
	}

	// 第 1 行表头：_row_id + 输入列（列模型序，_identity 恒在末尾）。
	header := records[0]
	want := append([]string{ColRowID}, "flag", "meta", "price", "query", "tags", "topN", ColIdentity)
	if !reflect.DeepEqual(header, want) {
		t.Fatalf("表头 = %v, want %v", header, want)
	}

	// 第 2 行 `#` 规则注释：首格以 CommentPrefix 起头（导入侧据此忽略整行），
	// 其余格 = Column.Rule()——与参数模板注释行同构（蓝图 11 §2 布局）。
	comment := records[1]
	if !strings.HasPrefix(comment[0], CommentPrefix) {
		t.Fatalf("注释行首格 = %q, want 以 %q 起头", comment[0], CommentPrefix)
	}
	if len(comment) != len(header) {
		t.Fatalf("注释行格数 = %d, want %d（与表头逐列对齐）", len(comment), len(header))
	}
	for i, c := range cs.Columns {
		if comment[i+1] != c.Rule() {
			t.Errorf("注释行列 %s = %q, want Column.Rule() = %q", c.Name, comment[i+1], c.Rule())
		}
	}
	// 手工锚定示例形态：int 列注释与蓝图 11 §2 的 int(default=10,range=1..50) 同款。
	if got := cs.Column("topN").Rule(); got != "int(optional,default=10,range=1..50)" {
		t.Errorf("topN 规则注释 = %q，与模板注释形态约定漂移", got)
	}
}

func TestRetryTemplateValueRoundTrip(t *testing.T) {
	cs := retryTestColumnSet(t)
	// 规范化后形态的失败行（导入期产物）：int64/float64/bool/array/object +
	// 含逗号引号的字符串 + 身份别名。query 兼作业务键列。
	failed := Row{
		RowID:  "7",
		Status: RowFailed,
		Inputs: map[string]any{
			"query": `键盘, 型号 "K870"`,
			"topN":  int64(20),
			"price": float64(12.5),
			"flag":  true,
			"tags":  []any{"a", "b"},
			"meta":  map[string]any{"k": "v"},
		},
		Identity:    "acct-a",
		BusinessKey: `键盘, 型号 "K870"`,
	}
	records := parseRetryCSV(t, RetryTemplateCSV(cs, []Row{failed}, nil))
	if len(records) != 3 {
		t.Fatalf("记录数 = %d, want 3（表头+注释+1 数据行）", len(records))
	}
	header, rec := records[0], records[2]

	cell := func(name string) string {
		for i, h := range header {
			if h == name {
				return rec[i]
			}
		}
		t.Fatalf("表头缺列 %s", name)
		return ""
	}

	// 字符串形态断言：int64 十进制、float64 最短表示、bool true/false、
	// array/object JSON、字符串原样（CSV 转义往返不破坏内容）。
	if cell(ColRowID) != "7" {
		t.Errorf("_row_id = %q, want 7（行标识沿用，导入侧对齐）", cell(ColRowID))
	}
	if cell("topN") != "20" || cell("price") != "12.5" || cell("flag") != "true" {
		t.Errorf("标量序列化 = topN=%q price=%q flag=%q, want 20/12.5/true",
			cell("topN"), cell("price"), cell("flag"))
	}
	if cell("tags") != `["a","b"]` || cell("meta") != `{"k":"v"}` {
		t.Errorf("复合值序列化 = tags=%q meta=%q, want JSON 形态", cell("tags"), cell("meta"))
	}
	if cell(ColIdentity) != "acct-a" {
		t.Errorf("_identity = %q, want acct-a（别名透传，I-5）", cell(ColIdentity))
	}
	// 业务键沿用：键列（query）值原样保留在输入列中，重试批次按同键幂等。
	if cell("query") != failed.BusinessKey {
		t.Errorf("业务键列 query = %q, want %q（键值沿用）", cell("query"), failed.BusinessKey)
	}

	// 往返语义：按列声明类型把字符串形态解析回，与原规范化值一致。
	if v, err := strconv.ParseInt(cell("topN"), 10, 64); err != nil || v != 20 {
		t.Errorf("topN 往返 = %v/%v, want 20", v, err)
	}
	if v, err := strconv.ParseFloat(cell("price"), 64); err != nil || v != 12.5 {
		t.Errorf("price 往返 = %v/%v, want 12.5", v, err)
	}
	if v, err := strconv.ParseBool(cell("flag")); err != nil || v != true {
		t.Errorf("flag 往返 = %v/%v, want true", v, err)
	}
	var tags []any
	if err := json.Unmarshal([]byte(cell("tags")), &tags); err != nil || !reflect.DeepEqual(tags, []any{"a", "b"}) {
		t.Errorf("tags 往返 = %v/%v, want [a b]", tags, err)
	}
	var meta map[string]any
	if err := json.Unmarshal([]byte(cell("meta")), &meta); err != nil || !reflect.DeepEqual(meta, map[string]any{"k": "v"}) {
		t.Errorf("meta 往返 = %v/%v, want map[k:v]", meta, err)
	}
}
