// template_xlsx_test.go 覆盖 XLSX 模板生成（tasks 2.2 完成标准，spec
// parameter-template「XLSX 模板生成与 _schema 元数据」）：数据校验落位、
// _schema sheet 隐藏且含 marker+指纹、写出→读回往返一致。excelize 只
// 允许出现在 XLSX 编解码文件及其测试（design D10 依赖隔离）。
package batch

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"

	"github.com/xuri/excelize/v2"
)

func openXLSX(t *testing.T, data []byte) *excelize.File {
	t.Helper()
	f, err := excelize.OpenReader(bytes.NewReader(data))
	if err != nil {
		t.Fatalf("打开生成的 XLSX: %v", err)
	}
	t.Cleanup(func() { f.Close() })
	return f
}

// TestGenerateXLSXDataSheetSections 覆盖数据 sheet 与 CSV 同语义：表头/
// `#` 注释行/示例行三段齐备。
func TestGenerateXLSXDataSheetSections(t *testing.T) {
	cs := templateColumnSet(t, nil)
	data, err := GenerateXLSX(cs, TemplateOptions{})
	if err != nil {
		t.Fatalf("GenerateXLSX: %v", err)
	}
	f := openXLSX(t, data)

	rows, err := f.GetRows(DataSheetName)
	if err != nil {
		t.Fatalf("读数据 sheet: %v", err)
	}
	if len(rows) < 3 {
		t.Fatalf("数据 sheet 行数 = %d, want >= 3", len(rows))
	}
	wantHeader := []string{"category", "query", "topN"}
	for i, name := range wantHeader {
		if rows[0][i] != name {
			t.Errorf("表头[%d] = %q, want %q", i, rows[0][i], name)
		}
	}
	if !strings.HasPrefix(rows[1][0], CommentPrefix+" ") {
		t.Errorf("注释行首列 = %q, want 以 %q 开头", rows[1][0], CommentPrefix+" ")
	}
	if got, want := rows[1][2], "int(optional,default=10,range=1..50)"; got != want {
		t.Errorf("注释行 topN 列 = %q, want %q", got, want)
	}
	// 示例行通过列模型最小检查（GetRows 会裁掉行尾空单元格，补齐后校验）。
	for i, row := range rows[2:] {
		for j, col := range cs.Columns {
			cell := ""
			if j < len(row) {
				cell = row[j]
			}
			if err := checkTemplateCell(col, cell); err != nil {
				t.Errorf("示例行 %d 列 %s = %q 未通过校验: %v", i+1, col.Name, cell, err)
			}
		}
	}
}

// TestGenerateXLSXDataValidations 覆盖 spec「枚举与范围落为数据校验」：
// category 枚举列下拉（选项等于枚举集合）、topN 数值列 whole between 范围
// 校验，读回断言。
func TestGenerateXLSXDataValidations(t *testing.T) {
	cs := templateColumnSet(t, nil)
	data, err := GenerateXLSX(cs, TemplateOptions{})
	if err != nil {
		t.Fatalf("GenerateXLSX: %v", err)
	}
	f := openXLSX(t, data)

	dvs, err := f.GetDataValidations(DataSheetName)
	if err != nil {
		t.Fatalf("读数据校验: %v", err)
	}

	var dropdown, whole *excelize.DataValidation
	for _, dv := range dvs {
		switch dv.Type {
		case "list":
			dropdown = dv
		case "whole":
			whole = dv
		}
	}

	// category 是 A 列（列序 category, query, topN）。
	if dropdown == nil {
		t.Fatal("枚举列缺少下拉数据校验")
	}
	if !strings.HasPrefix(dropdown.Sqref, "A3") {
		t.Errorf("下拉校验 Sqref = %q, want 自 A3 起（跳过表头与注释行）", dropdown.Sqref)
	}
	for _, member := range []string{"digital", "home", "office"} {
		if !strings.Contains(dropdown.Formula1, member) {
			t.Errorf("下拉选项 %q 缺失枚举成员 %q", dropdown.Formula1, member)
		}
	}

	// topN 是 C 列，range=1..50。
	if whole == nil {
		t.Fatal("数值范围列缺少 whole 数据校验")
	}
	if !strings.HasPrefix(whole.Sqref, "C3") {
		t.Errorf("范围校验 Sqref = %q, want 自 C3 起", whole.Sqref)
	}
	if whole.Operator != "between" {
		t.Errorf("范围校验 Operator = %q, want between", whole.Operator)
	}
	if !strings.Contains(whole.Formula1, "1") || !strings.Contains(whole.Formula2, "50") {
		t.Errorf("范围校验公式 = [%q, %q], want 覆盖 1..50", whole.Formula1, whole.Formula2)
	}
}

// TestGenerateXLSXColumnComments 覆盖列级注释：表头单元格悬浮呈现
// Column.Rule() 规则与 desc。
func TestGenerateXLSXColumnComments(t *testing.T) {
	cs := templateColumnSet(t, nil)
	data, err := GenerateXLSX(cs, TemplateOptions{})
	if err != nil {
		t.Fatalf("GenerateXLSX: %v", err)
	}
	f := openXLSX(t, data)

	comments, err := f.GetComments(DataSheetName)
	if err != nil {
		t.Fatalf("读列注释: %v", err)
	}
	texts := map[string]string{}
	for _, c := range comments {
		var sb strings.Builder
		sb.WriteString(c.Text)
		for _, p := range c.Paragraph {
			sb.WriteString(p.Text)
		}
		texts[c.Cell] = sb.String()
	}
	if len(texts) != len(cs.Columns) {
		t.Fatalf("列注释数 = %d, want %d", len(texts), len(cs.Columns))
	}
	if !strings.Contains(texts["B1"], "string(required)") {
		t.Errorf("query 列注释 = %q, want 含规则 string(required)", texts["B1"])
	}
	if !strings.Contains(texts["A1"], "商品类目") {
		t.Errorf("category 列注释 = %q, want 含 desc 商品类目", texts["A1"])
	}
}

// TestGenerateXLSXSchemaSheetHidden 覆盖 spec「_schema sheet 隐藏且含
// 指纹」：GetSheetVisible = false，A1 为格式标记，A2 元数据含逐列 schema、
// skill_ref、version 与指纹。
func TestGenerateXLSXSchemaSheetHidden(t *testing.T) {
	cs := templateColumnSet(t, nil)
	data, err := GenerateXLSX(cs, TemplateOptions{})
	if err != nil {
		t.Fatalf("GenerateXLSX: %v", err)
	}
	f := openXLSX(t, data)

	visible, err := f.GetSheetVisible(SchemaSheetName)
	if err != nil {
		t.Fatalf("GetSheetVisible: %v", err)
	}
	if visible {
		t.Error("_schema sheet 必须隐藏（用户填表视图不可见）")
	}
	marker, err := f.GetCellValue(SchemaSheetName, "A1")
	if err != nil {
		t.Fatalf("读 A1: %v", err)
	}
	if marker != SchemaMarker {
		t.Errorf("A1 = %q, want %q", marker, SchemaMarker)
	}
	raw, err := f.GetCellValue(SchemaSheetName, "A2")
	if err != nil {
		t.Fatalf("读 A2: %v", err)
	}
	var meta SchemaMeta
	if err := json.Unmarshal([]byte(raw), &meta); err != nil {
		t.Fatalf("A2 元数据非合法 JSON: %v", err)
	}
	if meta.SkillRef != cs.SkillRef || meta.Version != cs.Version {
		t.Errorf("元数据 skill_ref/version = %q/%q, want %q/%q",
			meta.SkillRef, meta.Version, cs.SkillRef, cs.Version)
	}
	if meta.Fingerprint != cs.Fingerprint {
		t.Errorf("元数据指纹 = %q, want %q", meta.Fingerprint, cs.Fingerprint)
	}
	if len(meta.Columns) != len(cs.Columns) {
		t.Errorf("元数据列数 = %d, want %d", len(meta.Columns), len(cs.Columns))
	}
}

// TestSchemaSheetRoundTrip 覆盖往返：GenerateXLSX 写出 → ReadSchemaSheet
// 读回的 SchemaMeta 与原 ColumnSet.Meta() 语义一致（JSON 字节等价——Desc
// 不入 schema，Default 经 UseNumber 保持 json.Number 不漂移），还原列模型
// 与原列模型漂移判定为兼容。
func TestSchemaSheetRoundTrip(t *testing.T) {
	cs := templateColumnSet(t, []string{"%vault:ecom-x.login%"})
	data, err := GenerateXLSX(cs, TemplateOptions{})
	if err != nil {
		t.Fatalf("GenerateXLSX: %v", err)
	}

	meta, ok, err := ReadSchemaSheet(data)
	if err != nil {
		t.Fatalf("ReadSchemaSheet: %v", err)
	}
	if !ok {
		t.Fatal("_schema sheet 应存在")
	}

	wantJSON, err := json.Marshal(cs.Meta())
	if err != nil {
		t.Fatalf("序列化原元数据: %v", err)
	}
	gotJSON, err := json.Marshal(*meta)
	if err != nil {
		t.Fatalf("序列化读回元数据: %v", err)
	}
	if !bytes.Equal(gotJSON, wantJSON) {
		t.Errorf("往返元数据不一致:\n got %s\nwant %s", gotJSON, wantJSON)
	}
	if drift := cs.Diff(ColumnSetOf(*meta).Columns); drift != nil {
		t.Errorf("读回列模型与原列模型应兼容, got drift: %v", drift)
	}
}

// TestReadSchemaSheetAbsentOrBroken 覆盖读回边界：无 _schema sheet 返回
// (nil, false, nil) 走退化路径；marker 不符报错不静默退化；非 XLSX 数据
// 报错。
func TestReadSchemaSheetAbsentOrBroken(t *testing.T) {
	// 无 _schema sheet。
	plain := excelize.NewFile()
	defer plain.Close()
	buf, err := plain.WriteToBuffer()
	if err != nil {
		t.Fatalf("构造空 XLSX: %v", err)
	}
	meta, ok, err := ReadSchemaSheet(buf.Bytes())
	if meta != nil || ok || err != nil {
		t.Errorf("无 _schema: got (%v, %v, %v), want (nil, false, nil)", meta, ok, err)
	}

	// marker 不符。
	bad := excelize.NewFile()
	defer bad.Close()
	if _, err := bad.NewSheet(SchemaSheetName); err != nil {
		t.Fatalf("建 _schema sheet: %v", err)
	}
	if err := bad.SetCellStr(SchemaSheetName, "A1", "unknown-layout/v9"); err != nil {
		t.Fatalf("写坏 marker: %v", err)
	}
	badBuf, err := bad.WriteToBuffer()
	if err != nil {
		t.Fatalf("构造坏 marker XLSX: %v", err)
	}
	if _, _, err := ReadSchemaSheet(badBuf.Bytes()); err == nil {
		t.Error("marker 不符必须报错，不得静默退化")
	}

	// 非 XLSX 数据。
	if _, _, err := ReadSchemaSheet([]byte("query,topN\nx,1\n")); err == nil {
		t.Error("非 XLSX 数据必须报错")
	}
}
