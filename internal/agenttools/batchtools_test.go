// batchtools_test.go 守护批量双工具的薄封装语义（任务 3.4 完成标准：
// 模板引用返回/批量形状/逐行报告/账目呈现四组 + 归属回调零调用）。
// fake BatchService 只在本文件内定义（gate 5.1b 后由真实 batch 能力替换）。
package agenttools

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
)

type fakeBatch struct {
	template    *TemplateRef
	templateErr error
	outcome     *BatchOutcome
	runErr      error

	gotTemplateArgs [2]string // skillRef, format
	gotRunReq       *BatchRequest
}

func (f *fakeBatch) GenerateTemplate(_ context.Context, skillRef, format string) (*TemplateRef, error) {
	f.gotTemplateArgs = [2]string{skillRef, format}
	return f.template, f.templateErr
}

func (f *fakeBatch) RunBatch(_ context.Context, req BatchRequest) (*BatchOutcome, error) {
	f.gotRunReq = &req
	return f.outcome, f.runErr
}

// attributionCall 构造归属回调记录器：批量工具不应触发任何 register/release。
func attributionCall(tool string, args map[string]any, calls *[]string) *Call {
	return &Call{
		Tool: tool,
		Args: args,
		RegisterRun: func(runID string) {
			*calls = append(*calls, "register:"+runID)
		},
		ReleaseRun: func(runID string) {
			*calls = append(*calls, "release:"+runID)
		},
	}
}

// ---- Scenario: 生成参数模板 ----

func TestGenerateTemplateReturnsRef(t *testing.T) {
	batch := &fakeBatch{template: &TemplateRef{
		Path:    "/tmp/tpl.xlsx",
		Format:  "xlsx",
		Columns: []string{"query", "max_price"},
	}}
	deps := Deps{Batch: batch}

	payload, err := generateTemplate(context.Background(), deps,
		&Call{Args: map[string]any{"skill_ref": "search-and-compare@ecom-x", "format": "xlsx"}})
	if err != nil {
		t.Fatalf("generateTemplate err = %v", err)
	}
	raw, jerr := json.Marshal(payload)
	if jerr != nil {
		t.Fatalf("marshal payload: %v", jerr)
	}
	body := string(raw)
	for _, want := range []string{`"template":{`, `"path":"/tmp/tpl.xlsx"`, `"format":"xlsx"`, `"columns":["query","max_price"]`} {
		if !strings.Contains(body, want) {
			t.Errorf("payload JSON = %s, want 含 %s", body, want)
		}
	}
	if batch.gotTemplateArgs != [2]string{"search-and-compare@ecom-x", "xlsx"} {
		t.Errorf("接缝收到 %v, want 参数透传", batch.gotTemplateArgs)
	}
	// 机密不出模板列由 batch 能力保证，本层透传不削弱：columns 原样出现即
	// 无本层加工（真实语义断言在 batch 能力测试与 SC10 e2e）。
	if strings.Contains(body, "%vault:") {
		t.Errorf("payload JSON = %s，模板引用不应引入机密内容", body)
	}
}

func TestGenerateTemplateRejectsUnknownFormat(t *testing.T) {
	deps := Deps{Batch: &fakeBatch{}}
	_, err := generateTemplate(context.Background(), deps,
		&Call{Args: map[string]any{"skill_ref": "s@x", "format": "pdf"}})
	var ba *ErrBadArg
	if !errors.As(err, &ba) || ba.Param != "format" {
		t.Fatalf("err = %v, want format 参数错误（协议级）", err)
	}
}

// ---- Scenario: 批量执行返回统一形状 ----

func TestRunBatchOutcomeShape(t *testing.T) {
	batch := &fakeBatch{outcome: &BatchOutcome{
		BatchID:   "batch_01",
		Summary:   BatchSummary{Succeeded: 10},
		ExportRef: "artifact://batch_01/export.xlsx",
	}}
	deps := Deps{Batch: batch}

	payload, err := runBatch(context.Background(), deps, &Call{Args: map[string]any{
		"skill_ref":       "s@x",
		"file":            "/tmp/filled.xlsx",
		"identity_policy": "round_robin",
	}})
	if err != nil {
		t.Fatalf("runBatch err = %v", err)
	}
	raw, _ := json.Marshal(payload)
	body := string(raw)
	for _, want := range []string{`"batch_id":"batch_01"`, `"summary":{`, `"export_ref":"artifact://batch_01/export.xlsx"`} {
		if !strings.Contains(body, want) {
			t.Errorf("payload JSON = %s, want 含 %s", body, want)
		}
	}
	req := batch.gotRunReq
	if req.SkillRef != "s@x" || req.File != "/tmp/filled.xlsx" || req.IdentityPolicy != "round_robin" {
		t.Errorf("接缝收到 %+v, want 参数透传", req)
	}
}

// ---- Scenario: 导入校验失败返回逐行报告 ----

func TestRunBatchImportFailureRowReport(t *testing.T) {
	batch := &fakeBatch{runErr: &ErrBatchImport{Rows: []RowError{
		{Row: 3, Column: "max_price", Reason: "类型错误：期望数字"},
		{Row: 7, Column: "query", Reason: "缺必填"},
	}}}
	deps := Deps{Batch: batch}

	_, err := runBatch(context.Background(), deps,
		&Call{Args: map[string]any{"skill_ref": "s@x", "file": "/tmp/bad.csv"}})
	var te *ToolError
	if !errors.As(err, &te) || te.Code != CodeBatchImportFailed {
		t.Fatalf("err = %v, want BATCH_IMPORT_FAILED 信封", err)
	}
	if len(te.Details) != 2 {
		t.Fatalf("details 长度 = %d, want 2（逐行结构化，不折叠）", len(te.Details))
	}
	first := te.Details[0]
	if first["row"] != 3 || first["column"] != "max_price" || first["reason"] != "类型错误：期望数字" {
		t.Errorf("details[0] = %v, want row/column/reason 结构化字段", first)
	}
}

// ---- Scenario: 批量自愈账目可见 ----

func TestRunBatchSummaryAccounting(t *testing.T) {
	batch := &fakeBatch{outcome: &BatchOutcome{
		BatchID: "batch_02",
		Summary: BatchSummary{
			Succeeded:  95,
			Failed:     2,
			Skipped:    3,
			HealedRows: 3,
			HealTokens: 450,
		},
		ExportRef: "artifact://batch_02/export.csv",
	}}
	deps := Deps{Batch: batch}

	payload, err := runBatch(context.Background(), deps,
		&Call{Args: map[string]any{"skill_ref": "s@x", "file": "/tmp/filled.csv"}})
	if err != nil {
		t.Fatalf("runBatch err = %v", err)
	}
	raw, _ := json.Marshal(payload)
	body := string(raw)
	for _, want := range []string{
		`"succeeded":95`, `"failed":2`, `"skipped":3`,
		`"healed_rows":3`, `"heal_tokens":450`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("summary JSON = %s, want 含 %s（自愈另计对 Agent 可见）", body, want)
		}
	}
}

// ---- Scenario: 批量行 Run 走 detached，归属回调零调用 ----

func TestBatchToolsNoAttributionCallbacks(t *testing.T) {
	var calls []string
	batch := &fakeBatch{
		template: &TemplateRef{Path: "/tmp/tpl.csv", Format: "csv"},
		outcome:  &BatchOutcome{BatchID: "batch_03"},
	}
	deps := Deps{Batch: batch}

	if _, err := generateTemplate(context.Background(), deps,
		attributionCall("generate_template", map[string]any{"skill_ref": "s@x", "format": "csv"}, &calls)); err != nil {
		t.Fatalf("generateTemplate err = %v", err)
	}
	if _, err := runBatch(context.Background(), deps,
		attributionCall("run_batch", map[string]any{"skill_ref": "s@x", "file": "/tmp/f.csv"}, &calls)); err != nil {
		t.Fatalf("runBatch err = %v", err)
	}
	// 导入失败路径同样不触碰归属。
	batch.runErr = &ErrBatchImport{Rows: []RowError{{Row: 1, Column: "a", Reason: "缺必填"}}}
	batch.outcome = nil
	if _, err := runBatch(context.Background(), deps,
		attributionCall("run_batch", map[string]any{"skill_ref": "s@x", "file": "/tmp/f.csv"}, &calls)); err == nil {
		t.Fatal("导入失败应返回信封错误")
	}
	if len(calls) != 0 {
		t.Errorf("归属回调被调用 %v, want 零调用（批量行 Run detached）", calls)
	}
}

// ---- 依赖缺席 ----

func TestBatchToolsUnavailableWhenDepsNil(t *testing.T) {
	deps := Deps{}
	for name, invoke := range map[string]func() (any, error){
		"generate_template": func() (any, error) {
			return generateTemplate(context.Background(), deps,
				&Call{Args: map[string]any{"skill_ref": "s@x", "format": "csv"}})
		},
		"run_batch": func() (any, error) {
			return runBatch(context.Background(), deps,
				&Call{Args: map[string]any{"skill_ref": "s@x", "file": "/tmp/f.csv"}})
		},
	} {
		_, err := invoke()
		var te *ToolError
		if !errors.As(err, &te) || te.Code != CodeUnavailable {
			t.Errorf("%s err = %v, want UNAVAILABLE 信封", name, err)
		}
	}
}
