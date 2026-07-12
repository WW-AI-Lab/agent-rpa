// import_test.go 覆盖导入解析与漂移检测（tasks 3.1 完成标准，spec
// parameter-template「导入解析与模板漂移检测」四组 scenario）：忽略注释行/
// `_schema` 精确解析/模板过期/未知列报错，另覆盖 NotPublishedError 透传。
// XLSX 用例在测试内用 excelize 造最小工作簿（tasks 7.2：不依赖切片 A 的
// 生成器，主 agent 汇总补往返联测）。
package batch

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"testing"

	"github.com/xuri/excelize/v2"

	"github.com/WW-AI-Lab/Agent-RPA/pkg/skillpkg"
)

// newSearchReader 构造一个含 published 示例技能的 fake reader（searchInputs
// 形态：query:string 必填、topN:int 默认 10 范围 1..50、category 枚举）。
func newSearchReader(t *testing.T) *fakeSkillReader {
	t.Helper()
	reader := newFakeSkillReader()
	reader.add(testSkill, "1.0.0", skillpkg.StatusPublished,
		testSkillDoc(t, testSkill, "1.0.0", searchInputs(), nil, nil))
	return reader
}

// buildTestXLSX 在测试内造最小导入工作簿：数据 sheet 逐行写入 dataRows；
// meta 非 nil 时追加 `_schema` sheet（A1 marker + A2 SchemaMeta JSON）。
func buildTestXLSX(t *testing.T, meta *SchemaMeta, dataRows [][]string) []byte {
	t.Helper()
	f := excelize.NewFile()
	defer f.Close()
	sheet := f.GetSheetName(0)
	for i, row := range dataRows {
		cell, err := excelize.CoordinatesToCellName(1, i+1)
		if err != nil {
			t.Fatalf("单元格坐标: %v", err)
		}
		r := row
		if err := f.SetSheetRow(sheet, cell, &r); err != nil {
			t.Fatalf("写数据行 %d: %v", i+1, err)
		}
	}
	if meta != nil {
		if _, err := f.NewSheet(SchemaSheetName); err != nil {
			t.Fatalf("建 _schema sheet: %v", err)
		}
		if err := f.SetCellValue(SchemaSheetName, "A1", SchemaMarker); err != nil {
			t.Fatalf("写 _schema marker: %v", err)
		}
		payload, err := json.Marshal(meta)
		if err != nil {
			t.Fatalf("序列化 SchemaMeta: %v", err)
		}
		if err := f.SetCellValue(SchemaSheetName, "A2", string(payload)); err != nil {
			t.Fatalf("写 _schema 元数据: %v", err)
		}
	}
	buf, err := f.WriteToBuffer()
	if err != nil {
		t.Fatalf("写 XLSX: %v", err)
	}
	return buf.Bytes()
}

// TestParseImportIgnoresCommentRows 覆盖 spec「忽略注释行并按 _schema 解析」
// 的 CSV 半边：`#` 注释行（含引号包裹的规则单元格）、中途注释、空行与
// UTF-8 BOM 都不产生数据行；行号按物理行计；行标识按数据行序 1 起分配。
func TestParseImportIgnoresCommentRows(t *testing.T) {
	reader := newSearchReader(t)
	csvData := "\xEF\xBB\xBF" + `query,topN,category
# string(required),"int(optional,default=10,range=1..50)",string(enum=digital|home|office)
laptop,5,digital
# 中途插入的注释行同样被忽略
phone,3,home

`
	parsed, err := ParseImport(context.Background(), reader, testSkill, FormatCSV, []byte(csvData))
	if err != nil {
		t.Fatalf("ParseImport: %v", err)
	}
	if len(parsed.Rows) != 2 {
		t.Fatalf("数据行数 = %d, want 2（注释/空行不产生数据行）", len(parsed.Rows))
	}
	r0, r1 := parsed.Rows[0], parsed.Rows[1]
	if r0.RowID != "1" || r0.Line != 3 || r0.Cells["query"] != "laptop" {
		t.Errorf("行 1 = %+v, want RowID=1 Line=3 query=laptop", r0)
	}
	if r1.RowID != "2" || r1.Line != 5 || r1.Cells["query"] != "phone" {
		t.Errorf("行 2 = %+v, want RowID=2 Line=5 query=phone", r1)
	}
}

// TestParseImportXLSXSchemaExact 覆盖 spec「忽略注释行并按 _schema 解析」：
// 含注释行与 `_schema` sheet 的已填 XLSX——注释行不产生数据行，指纹一致
// 通过漂移检测，各列按声明类型经校验转换（int → int64）。
func TestParseImportXLSXSchemaExact(t *testing.T) {
	reader := newSearchReader(t)
	cs, err := DeriveColumns(context.Background(), reader, testSkill)
	if err != nil {
		t.Fatalf("DeriveColumns: %v", err)
	}
	meta := cs.Meta()
	data := buildTestXLSX(t, &meta, [][]string{
		{"query", "topN", "category"},
		{"# string(required)", "int(optional,default=10,range=1..50)", "string(enum=digital|home|office)"},
		{"laptop", "7", "digital"},
	})

	parsed, err := ParseImport(context.Background(), reader, testSkill, FormatXLSX, data)
	if err != nil {
		t.Fatalf("ParseImport: %v", err)
	}
	if len(parsed.Rows) != 1 || parsed.Rows[0].Line != 3 {
		t.Fatalf("数据行 = %+v, want 恰 1 行（物理行 3）", parsed.Rows)
	}
	rows, verrs := ValidateRows(parsed.Columns, parsed.Rows)
	if verrs != nil {
		t.Fatalf("校验错误: %v", verrs)
	}
	if got, ok := rows[0].Inputs["topN"].(int64); !ok || got != 7 {
		t.Errorf("topN = %[1]v (%[1]T), want int64(7)（按 _schema 声明的 int 解析）", rows[0].Inputs["topN"])
	}
}

// TestParseImportDetectsTemplateDrift 覆盖 spec「模板过期被检测」：模板基于
// v1 生成（`_schema` 记录 v1 列与指纹），当前 published 已升 v2 新增必填列
// region——解析返回 *DriftError 指明缺失必填列，不产出任何可入队的行。
func TestParseImportDetectsTemplateDrift(t *testing.T) {
	v1Pkg, err := skillpkg.Parse(testSkillDoc(t, testSkill, "1.0.0", searchInputs(), nil, nil))
	if err != nil {
		t.Fatalf("解析 v1 技能包: %v", err)
	}
	v1CS := DeriveColumnsFromPackage(v1Pkg, "1.0.0")

	v2Inputs := searchInputs()
	v2Inputs["region"] = skillpkg.InputSpec{Type: "string", Required: true, Desc: "投放地区"}
	reader := newFakeSkillReader()
	reader.add(testSkill, "2.0.0", skillpkg.StatusPublished,
		testSkillDoc(t, testSkill, "2.0.0", v2Inputs, nil, nil))

	meta := v1CS.Meta()
	data := buildTestXLSX(t, &meta, [][]string{
		{"query", "topN", "category"},
		{"laptop", "5", "digital"},
	})

	parsed, err := ParseImport(context.Background(), reader, testSkill, FormatXLSX, data)
	var drift *DriftError
	if !errors.As(err, &drift) {
		t.Fatalf("err = %v, want *DriftError（模板过期）", err)
	}
	if len(drift.MissingRequired) != 1 || drift.MissingRequired[0] != "region" {
		t.Errorf("MissingRequired = %v, want [region]", drift.MissingRequired)
	}
	if parsed != nil {
		t.Error("模板过期不得产出任何可入队的行")
	}
}

// TestParseImportRejectsUnknownColumn 覆盖 spec「未知列报错」：表头含
// io.inputs 未声明且非保留列的 foo → *UnknownColumnError，不静默丢弃。
func TestParseImportRejectsUnknownColumn(t *testing.T) {
	reader := newSearchReader(t)
	csvData := `query,topN,category,foo
laptop,5,digital,bar
`
	parsed, err := ParseImport(context.Background(), reader, testSkill, FormatCSV, []byte(csvData))
	var unknown *UnknownColumnError
	if !errors.As(err, &unknown) {
		t.Fatalf("err = %v, want *UnknownColumnError", err)
	}
	if len(unknown.Columns) != 1 || unknown.Columns[0] != "foo" {
		t.Errorf("Columns = %v, want [foo]", unknown.Columns)
	}
	if parsed != nil {
		t.Error("未知列报错不得产出任何行")
	}
}

// TestParseImportPassesThroughNotPublished 覆盖无 published 技能的透传语义：
// ResolvePublished 的 *NotPublishedError 原样传播，导入被拒绝。
func TestParseImportPassesThroughNotPublished(t *testing.T) {
	reader := newFakeSkillReader()
	reader.add(testSkill, "0.1.0", skillpkg.StatusDraft,
		testSkillDoc(t, testSkill, "0.1.0", searchInputs(), nil, nil))

	_, err := ParseImport(context.Background(), reader, testSkill, FormatCSV, []byte("query\nlaptop\n"))
	var npe *NotPublishedError
	if !errors.As(err, &npe) {
		t.Fatalf("err = %v, want *NotPublishedError", err)
	}
}

// TestParseImportXLSXWithoutSchemaDegrades 覆盖 design D6 退化路径：`_schema`
// 被剥离的 XLSX 按表头对照解析——表头兼容时正常产行，缺失必填列时报
// 模板过期（Type 留空走 Diff 退化分支）。
func TestParseImportXLSXWithoutSchemaDegrades(t *testing.T) {
	reader := newSearchReader(t)

	ok := buildTestXLSX(t, nil, [][]string{
		{"query", "topN", "category"},
		{"laptop", "5", "digital"},
	})
	parsed, err := ParseImport(context.Background(), reader, testSkill, FormatXLSX, ok)
	if err != nil || len(parsed.Rows) != 1 {
		t.Fatalf("退化解析 = (%v, %v), want 1 行无错", parsed, err)
	}

	missing := buildTestXLSX(t, nil, [][]string{
		{"topN", "category"}, // 必填列 query 被删
		{"5", "digital"},
	})
	_, err = ParseImport(context.Background(), reader, testSkill, FormatXLSX, missing)
	var drift *DriftError
	if !errors.As(err, &drift) {
		t.Fatalf("err = %v, want *DriftError（缺失必填列）", err)
	}
	if len(drift.MissingRequired) != 1 || drift.MissingRequired[0] != "query" {
		t.Errorf("MissingRequired = %v, want [query]", drift.MissingRequired)
	}
}

// TestParseImportDetectsFingerprintOnlyDrift 覆盖精确漂移检测：列名/类型/范围
// 完全相同、仅 optional default 改变时 ColumnSet.Diff 为空，但 `_schema`
// 指纹不同，仍须返回结构化模板过期错误，不能继续沿用旧 default。
func TestParseImportDetectsFingerprintOnlyDrift(t *testing.T) {
	v1Pkg, err := skillpkg.Parse(testSkillDoc(t, testSkill, "1.0.0", searchInputs(), nil, nil))
	if err != nil {
		t.Fatalf("解析 v1 技能包: %v", err)
	}
	v1Meta := DeriveColumnsFromPackage(v1Pkg, "1.0.0").Meta()

	v2Inputs := searchInputs()
	v2Inputs["topN"] = skillpkg.InputSpec{Type: "int", Default: 20, Desc: "range=1..50"}
	reader := newFakeSkillReader()
	reader.add(testSkill, "1.1.0", skillpkg.StatusPublished,
		testSkillDoc(t, testSkill, "1.1.0", v2Inputs, nil, nil))
	data := buildTestXLSX(t, &v1Meta, [][]string{{"query", "topN", "category"}, {"laptop", "", "digital"}})

	parsed, err := ParseImport(context.Background(), reader, testSkill, FormatXLSX, data)
	var drift *SchemaDriftError
	if !errors.As(err, &drift) {
		t.Fatalf("err = %v, want *SchemaDriftError", err)
	}
	if parsed != nil || drift.TemplateVersion != "1.0.0" {
		t.Errorf("parsed/drift = (%v, %+v), want 无行且模板版本 1.0.0", parsed, drift)
	}
}

// TestParseImportRejectsUntrustedSchema 覆盖 `_schema` 存在但不可信的两条
// 失败路径：未知 marker 不得静默退化；逐列 schema 与存储指纹不自洽时返回
// 结构化漂移错误。
func TestParseImportRejectsUntrustedSchema(t *testing.T) {
	reader := newSearchReader(t)
	cs, err := DeriveColumns(context.Background(), reader, testSkill)
	if err != nil {
		t.Fatalf("DeriveColumns: %v", err)
	}

	t.Run("unknown marker", func(t *testing.T) {
		data := buildTestXLSX(t, &SchemaMeta{}, [][]string{{"query", "topN", "category"}, {"laptop", "5", "digital"}})
		f, err := excelize.OpenReader(bytes.NewReader(data))
		if err != nil {
			t.Fatalf("打开 XLSX: %v", err)
		}
		if err := f.SetCellValue(SchemaSheetName, "A1", "praxis-template-schema/v999"); err != nil {
			t.Fatalf("改 marker: %v", err)
		}
		buf, err := f.WriteToBuffer()
		f.Close()
		if err != nil {
			t.Fatalf("写 XLSX: %v", err)
		}
		if _, err := ParseImport(context.Background(), reader, testSkill, FormatXLSX, buf.Bytes()); err == nil {
			t.Fatal("未知 _schema marker 不得静默退化")
		}
	})

	t.Run("fingerprint does not describe columns", func(t *testing.T) {
		meta := cs.Meta()
		meta.Columns[0].Type = "object"
		data := buildTestXLSX(t, &meta, [][]string{{"query", "topN", "category"}, {"laptop", "5", "digital"}})
		_, err := ParseImport(context.Background(), reader, testSkill, FormatXLSX, data)
		var drift *SchemaDriftError
		if !errors.As(err, &drift) {
			t.Fatalf("err = %v, want *SchemaDriftError", err)
		}
	})
}
