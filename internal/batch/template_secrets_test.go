// template_secrets_test.go 覆盖机密技能的模板形态（tasks 2.3 完成标准，
// spec parameter-template「机密不进模板（I-5 身份别名列）」，design D5）：
// 别名列生成、模板全文机密否定扫描（含 _schema/列注释/数据校验文本）、
// 无机密技能不出 _identity 列。
package batch

import (
	"regexp"
	"strings"
	"testing"
)

// fakeSecretPlain 是断言用的 fake 机密明文特征串：技能文档本就只含
// %vault:...% 占位（I-5 上游守护），本测试锁定生成路径零解引用——任何
// 出口都不可能出现解引用后的明文形态。
const fakeSecretPlain = "SuperSecret123"

var vaultPlaceholderPattern = regexp.MustCompile(`%vault:[^%\s]+%`)

// assertNoSecretLeak 对模板产出全文断言：无 fake 明文特征；%vault: 只以
// 完整占位形态出现或不出现（生成路径零解引用、零截断泄漏）。
func assertNoSecretLeak(t *testing.T, label, content string) {
	t.Helper()
	if strings.Contains(content, fakeSecretPlain) {
		t.Errorf("%s: 出现机密明文特征串 %q", label, fakeSecretPlain)
	}
	if got, want := strings.Count(content, "%vault:"),
		len(vaultPlaceholderPattern.FindAllString(content, -1)); got != want {
		t.Errorf("%s: %%vault: 出现 %d 次但完整占位仅 %d 个——存在非占位形态的机密引用",
			label, got, want)
	}
}

// xlsxFullText 汇总 XLSX 全部出口文本：所有 sheet（含隐藏 _schema）单元格、
// 列注释、数据校验公式与提示——机密扫描必须覆盖每个可见面。
func xlsxFullText(t *testing.T, data []byte) string {
	t.Helper()
	f := openXLSX(t, data)
	var sb strings.Builder
	for _, sheet := range f.GetSheetList() {
		rows, err := f.GetRows(sheet)
		if err != nil {
			t.Fatalf("读 sheet %s: %v", sheet, err)
		}
		for _, row := range rows {
			for _, cell := range row {
				sb.WriteString(cell)
				sb.WriteByte('\n')
			}
		}
		comments, err := f.GetComments(sheet)
		if err != nil {
			t.Fatalf("读 sheet %s 注释: %v", sheet, err)
		}
		for _, c := range comments {
			sb.WriteString(c.Text)
			for _, p := range c.Paragraph {
				sb.WriteString(p.Text)
			}
			sb.WriteByte('\n')
		}
		dvs, err := f.GetDataValidations(sheet)
		if err != nil {
			t.Fatalf("读 sheet %s 数据校验: %v", sheet, err)
		}
		for _, dv := range dvs {
			sb.WriteString(dv.Formula1)
			sb.WriteString(dv.Formula2)
			for _, p := range []*string{dv.Error, dv.ErrorTitle, dv.Prompt, dv.PromptTitle} {
				if p != nil {
					sb.WriteString(*p)
				}
			}
			sb.WriteByte('\n')
		}
	}
	return sb.String()
}

// TestSecretSkillTemplateIdentityAliasColumn 覆盖 spec「含机密技能生成
// 身份别名列」：模板不含机密列、_identity 居末、规则注释说明取值为 Vault
// 身份别名、示例行给别名样例。
func TestSecretSkillTemplateIdentityAliasColumn(t *testing.T) {
	cs := templateColumnSet(t, []string{"%vault:ecom-x.login%"})
	csvData, err := GenerateCSV(cs, TemplateOptions{})
	if err != nil {
		t.Fatalf("GenerateCSV: %v", err)
	}
	rows := parseCSV(t, csvData)

	// 表头恰为 io 派生列 + _identity，无任何密码/凭据明文列。
	wantHeader := []string{"category", "query", "topN", ColIdentity}
	if len(rows[0]) != len(wantHeader) {
		t.Fatalf("表头 = %v, want %v", rows[0], wantHeader)
	}
	for i, name := range wantHeader {
		if rows[0][i] != name {
			t.Errorf("表头[%d] = %q, want %q", i, rows[0][i], name)
		}
	}

	// 规则注释说明取值为 Vault 身份别名。
	idIdx := len(wantHeader) - 1
	if !strings.Contains(rows[1][idIdx], "vault identity alias") {
		t.Errorf("_identity 规则注释 = %q, want 含 vault identity alias", rows[1][idIdx])
	}

	// 首个示例行 _identity 给别名样例。
	if got := rows[2][idIdx]; got != identityAliasSample {
		t.Errorf("示例行 _identity = %q, want 别名样例 %q", got, identityAliasSample)
	}

	// XLSX 同形态：表头含 _identity，列注释说明别名语义。
	xlsxData, err := GenerateXLSX(cs, TemplateOptions{})
	if err != nil {
		t.Fatalf("GenerateXLSX: %v", err)
	}
	f := openXLSX(t, xlsxData)
	xrows, err := f.GetRows(DataSheetName)
	if err != nil {
		t.Fatalf("读数据 sheet: %v", err)
	}
	if got := xrows[0][idIdx]; got != ColIdentity {
		t.Errorf("XLSX 表头末列 = %q, want %q", got, ColIdentity)
	}
	comments, err := f.GetComments(DataSheetName)
	if err != nil {
		t.Fatalf("读列注释: %v", err)
	}
	found := false
	for _, c := range comments {
		var sb strings.Builder
		sb.WriteString(c.Text)
		for _, p := range c.Paragraph {
			sb.WriteString(p.Text)
		}
		if strings.Contains(sb.String(), "Vault 身份别名") {
			found = true
		}
	}
	if !found {
		t.Error("XLSX _identity 列注释应说明取值为 Vault 身份别名")
	}
}

// TestSecretSkillTemplateFullScanNoPlaintext 覆盖 spec「模板全文机密否定
// 用例」：对含 %vault:ecom-x.login% 的技能生成 CSV+XLSX，全文（表头/注释/
// 示例/_schema/列注释/数据校验）扫描无机密明文特征，%vault: 只以占位形态
// 出现或不出现。
func TestSecretSkillTemplateFullScanNoPlaintext(t *testing.T) {
	cs := templateColumnSet(t, []string{"%vault:ecom-x.login%"})
	opts := TemplateOptions{
		ExampleInputs: []map[string]any{{"query": "无线降噪耳机", "topN": 10}},
	}

	csvData, err := GenerateCSV(cs, opts)
	if err != nil {
		t.Fatalf("GenerateCSV: %v", err)
	}
	assertNoSecretLeak(t, "CSV 全文", string(csvData))

	xlsxData, err := GenerateXLSX(cs, opts)
	if err != nil {
		t.Fatalf("GenerateXLSX: %v", err)
	}
	assertNoSecretLeak(t, "XLSX 全文", xlsxFullText(t, xlsxData))

	// _schema 元数据单独扫描：列 schema 只承载名称/类型/规则，绝无机密。
	meta, ok, err := ReadSchemaSheet(xlsxData)
	if err != nil || !ok {
		t.Fatalf("ReadSchemaSheet: ok=%v err=%v", ok, err)
	}
	for _, col := range meta.Columns {
		if strings.Contains(col.Name, fakeSecretPlain) {
			t.Errorf("_schema 列名泄漏明文: %q", col.Name)
		}
	}
}

// TestNoSecretsSkillNoIdentityColumn 覆盖 spec「无机密技能不生成 _identity
// 列」：CSV 与 XLSX 模板列恰为 io.inputs 派生列。
func TestNoSecretsSkillNoIdentityColumn(t *testing.T) {
	cs := templateColumnSet(t, nil)

	csvData, err := GenerateCSV(cs, TemplateOptions{})
	if err != nil {
		t.Fatalf("GenerateCSV: %v", err)
	}
	rows := parseCSV(t, csvData)
	for _, name := range rows[0] {
		if name == ColIdentity {
			t.Error("无机密技能 CSV 模板不得出现 _identity 列")
		}
	}
	if len(rows[0]) != 3 {
		t.Errorf("CSV 表头列数 = %d, want 3（恰为 io.inputs 派生列）", len(rows[0]))
	}

	xlsxData, err := GenerateXLSX(cs, TemplateOptions{})
	if err != nil {
		t.Fatalf("GenerateXLSX: %v", err)
	}
	f := openXLSX(t, xlsxData)
	xrows, err := f.GetRows(DataSheetName)
	if err != nil {
		t.Fatalf("读数据 sheet: %v", err)
	}
	for _, name := range xrows[0] {
		if name == ColIdentity {
			t.Error("无机密技能 XLSX 模板不得出现 _identity 列")
		}
	}
}
