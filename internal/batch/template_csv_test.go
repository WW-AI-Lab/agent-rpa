// template_csv_test.go 覆盖 CSV 模板生成（tasks 2.1 完成标准，spec
// parameter-template「CSV 模板生成」）：表头/注释/示例三段、示例行通过
// 列模型校验（切片 B 就绪前的最小检查兜底）、探索输入预填。共享测试
// 辅助（templateColumnSet/parseCSV）供 template_xlsx_test.go 与
// template_secrets_test.go 复用。
package batch

import (
	"bytes"
	"encoding/csv"
	"encoding/json"
	"strings"
	"testing"

	"github.com/WW-AI-Lab/Agent-RPA/pkg/skillpkg"
)

// templateColumnSet 从 searchInputs 示例技能构造列模型（secrets 非空时
// 含 _identity 列）。列顺序为字典序：category, query, topN。
func templateColumnSet(t *testing.T, secrets []string) *ColumnSet {
	t.Helper()
	pkg, err := skillpkg.Parse(testSkillDoc(t, testSkill, "1.0.0", searchInputs(), secrets, nil))
	if err != nil {
		t.Fatalf("解析技能文档: %v", err)
	}
	return DeriveColumnsFromPackage(pkg, "1.0.0")
}

func parseCSV(t *testing.T, data []byte) [][]string {
	t.Helper()
	r := csv.NewReader(bytes.NewReader(data))
	r.FieldsPerRecord = -1
	rows, err := r.ReadAll()
	if err != nil {
		t.Fatalf("解析生成的 CSV: %v", err)
	}
	return rows
}

// TestGenerateCSVSections 覆盖 spec「生成表头、规则注释与示例行」：第一行
// 列名逐字一致，第二行 `#` 规则注释逐列 Rule()，随后至少一行示例数据。
func TestGenerateCSVSections(t *testing.T) {
	cs := templateColumnSet(t, nil)
	data, err := GenerateCSV(cs, TemplateOptions{})
	if err != nil {
		t.Fatalf("GenerateCSV: %v", err)
	}
	rows := parseCSV(t, data)
	if len(rows) < 3 {
		t.Fatalf("行数 = %d, want >= 3（表头+注释+至少 1 示例行）", len(rows))
	}

	wantHeader := []string{"category", "query", "topN"}
	for i, name := range wantHeader {
		if rows[0][i] != name {
			t.Errorf("表头[%d] = %q, want %q", i, rows[0][i], name)
		}
	}

	comment := rows[1]
	if !strings.HasPrefix(comment[0], CommentPrefix+" ") {
		t.Errorf("注释行首列 = %q, want 以 %q 开头", comment[0], CommentPrefix+" ")
	}
	if got, want := comment[0], "# string(optional,enum=digital|home|office)"; got != want {
		t.Errorf("注释行首列 = %q, want %q", got, want)
	}
	if got, want := comment[1], "string(required)"; got != want {
		t.Errorf("注释行 query 列 = %q, want %q", got, want)
	}
	if got, want := comment[2], "int(optional,default=10,range=1..50)"; got != want {
		t.Errorf("注释行 topN 列 = %q, want %q", got, want)
	}

	for i, row := range rows[2:] {
		if strings.HasPrefix(strings.TrimSpace(row[0]), CommentPrefix) {
			t.Errorf("示例行 %d 不应是注释行: %v", i+1, row)
		}
	}
}

// TestGenerateCSVExampleRowsPassValidation 覆盖 spec「示例行通过自身导入
// 校验」的生成侧半边：全部示例行逐列通过列模型最小检查；且存在可选列
// 留空的行（展示导入侧 default 填充）。
func TestGenerateCSVExampleRowsPassValidation(t *testing.T) {
	cs := templateColumnSet(t, nil)
	data, err := GenerateCSV(cs, TemplateOptions{
		ExampleInputs: []map[string]any{{"query": "无线降噪耳机", "topN": 10}},
	})
	if err != nil {
		t.Fatalf("GenerateCSV: %v", err)
	}
	rows := parseCSV(t, data)

	hasBlankOptional := false
	for i, row := range rows[2:] {
		if len(row) != len(cs.Columns) {
			t.Fatalf("示例行 %d 列数 = %d, want %d", i+1, len(row), len(cs.Columns))
		}
		for j, col := range cs.Columns {
			if err := checkTemplateCell(col, row[j]); err != nil {
				t.Errorf("示例行 %d 列 %s = %q 未通过校验: %v", i+1, col.Name, row[j], err)
			}
			if !col.Required && strings.TrimSpace(row[j]) == "" {
				hasBlankOptional = true
			}
		}
	}
	if !hasBlankOptional {
		t.Error("示例行应至少有一处可选列留空，展示默认填充语义")
	}
}

// TestGenerateCSVPrefillsExampleInputs 覆盖探索输入预填：预填行在前且值
// 逐字落位，合成样例行随后补充。
func TestGenerateCSVPrefillsExampleInputs(t *testing.T) {
	cs := templateColumnSet(t, nil)
	data, err := GenerateCSV(cs, TemplateOptions{
		ExampleInputs: []map[string]any{
			{"query": "无线降噪耳机", "topN": 10},
			{"query": "机械键盘", "topN": json.Number("20"), "category": "home"},
		},
	})
	if err != nil {
		t.Fatalf("GenerateCSV: %v", err)
	}
	rows := parseCSV(t, data)
	if got, want := len(rows), 2+2+syntheticRowCount; got != want {
		t.Fatalf("总行数 = %d, want %d（表头+注释+2 预填+%d 合成）", got, want, syntheticRowCount)
	}

	// 列序 category, query, topN
	first := rows[2]
	if first[1] != "无线降噪耳机" || first[2] != "10" {
		t.Errorf("预填行 1 = %v, want query=无线降噪耳机 topN=10", first)
	}
	if first[0] != "" {
		t.Errorf("预填行 1 category 未提供应留空, got %q", first[0])
	}
	second := rows[3]
	if second[0] != "home" || second[1] != "机械键盘" || second[2] != "20" {
		t.Errorf("预填行 2 = %v, want category=home query=机械键盘 topN=20", second)
	}
}

// TestGenerateCSVRejectsInvalidExampleInputs 覆盖模板自洽的失败面：非法
// 预填（枚举外/越界）在生成期报错，绝不产出违规模板。
func TestGenerateCSVRejectsInvalidExampleInputs(t *testing.T) {
	cs := templateColumnSet(t, nil)
	cases := []map[string]any{
		{"query": "x", "category": "nonexistent"}, // 枚举外
		{"query": "x", "topN": 999},               // 越界（range=1..50）
		{"query": "x", "topN": "abc"},             // 类型错
	}
	for i, inputs := range cases {
		if _, err := GenerateCSV(cs, TemplateOptions{ExampleInputs: []map[string]any{inputs}}); err == nil {
			t.Errorf("用例 %d：非法预填 %v 应拒绝生成", i, inputs)
		}
	}
}

// TestGenerateCSVRejectsEmptyColumnSet 覆盖零列防御：无输入列的列模型
// 拒绝生成（模板无意义）。
func TestGenerateCSVRejectsEmptyColumnSet(t *testing.T) {
	if _, err := GenerateCSV(&ColumnSet{SkillRef: "empty@x"}, TemplateOptions{}); err == nil {
		t.Error("零列列模型应拒绝生成")
	}
}
