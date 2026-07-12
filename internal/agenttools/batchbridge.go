// batchbridge.go 是 BatchService 接缝的真实实现（mcp-agent-interface 任务
// 5.5，gate 5.1b 已满足）：薄封装 internal/batch 的进程内 Go 能力面——
// 模板生成/导入校验/批量执行/汇聚导出全部归 batch 本体，本桥接只做
// 文件落盘、请求编排与账目投影，零批量逻辑复制。
package agenttools

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/WW-AI-Lab/Agent-RPA/internal/batch"
)

// BatchBridge 实现 BatchService。
type BatchBridge struct {
	svc    *batch.Service
	skills batch.SkillReader
	// dir 是模板与导出文件的落盘目录。
	dir string
	// redact 是导出出口脱敏（装配层接 vault.Redactor.Redact；nil 恒等）。
	redact func(string) string
	newID  func() string
}

var _ BatchService = (*BatchBridge)(nil)

// NewBatchBridge 构造批量桥接。
func NewBatchBridge(svc *batch.Service, skills batch.SkillReader, dir string, redact func(string) string) *BatchBridge {
	return &BatchBridge{
		svc:    svc,
		skills: skills,
		dir:    dir,
		redact: redact,
		newID: func() string {
			var b [6]byte
			_, _ = rand.Read(b[:])
			return "batch_" + hex.EncodeToString(b[:])
		},
	}
}

// GenerateTemplate 实现模板生成：列派生与编码归 batch（技能不存在/无
// published 的 NotPublishedError 原样透传；机密不出模板列由列派生保证）。
func (b *BatchBridge) GenerateTemplate(ctx context.Context, skillRef, format string) (*TemplateRef, error) {
	cs, err := batch.DeriveColumns(ctx, b.skills, skillRef)
	if err != nil {
		return nil, err
	}
	var (
		data []byte
		ff   batch.FileFormat
	)
	switch format {
	case "csv":
		ff = batch.FormatCSV
		data, err = batch.GenerateCSV(cs, batch.TemplateOptions{})
	case "xlsx":
		ff = batch.FormatXLSX
		data, err = batch.GenerateXLSX(cs, batch.TemplateOptions{})
	default:
		return nil, badArg("format", "必须是 csv 或 xlsx")
	}
	if err != nil {
		return nil, err
	}
	if err := os.MkdirAll(b.dir, 0o755); err != nil {
		return nil, fmt.Errorf("agenttools: 创建模板目录失败: %w", err)
	}
	path := filepath.Join(b.dir, fmt.Sprintf("template_%s.%s", sanitizeRef(skillRef), ff))
	if err := os.WriteFile(path, data, 0o644); err != nil {
		return nil, fmt.Errorf("agenttools: 写模板文件失败: %w", err)
	}
	columns := make([]string, 0, len(cs.InputColumns()))
	for _, c := range cs.InputColumns() {
		columns = append(columns, c.Name)
	}
	return &TemplateRef{Path: path, Format: string(ff), Columns: columns}, nil
}

// RunBatch 实现批量执行：导入解析 → 逐行校验（失败即逐行报告，不入队
// 任何行）→ 批次创建 → 下发消费 → 汇聚导出 → 账目投影。
func (b *BatchBridge) RunBatch(ctx context.Context, req BatchRequest) (*BatchOutcome, error) {
	data, err := os.ReadFile(req.File)
	if err != nil {
		return nil, badArg("file", "无法读取参数表格: %v", err)
	}
	format := batch.FormatCSV
	if strings.EqualFold(filepath.Ext(req.File), ".xlsx") {
		format = batch.FormatXLSX
	}

	parsed, err := batch.ParseImport(ctx, b.skills, req.SkillRef, format, data)
	if err != nil {
		return nil, err
	}
	rows, rowErrs := batch.ValidateRows(parsed.Columns, parsed.Rows)
	if rowErrs != nil && len(rowErrs.Errors) > 0 {
		return nil, toBatchImportError(rowErrs)
	}

	spec := &batch.Batch{
		BatchID:     b.newID(),
		SkillRef:    req.SkillRef,
		Fingerprint: parsed.Columns.Fingerprint,
		Status:      batch.BatchCreated,
	}
	if req.IdentityPolicy != "" {
		// v1：identity_policy 承载单一身份池声明（复杂轮换策略归 policy 演进）。
		spec.Identities = []string{req.IdentityPolicy}
	}
	if err := b.svc.CreateBatch(ctx, spec, rows, parsed.Columns); err != nil {
		return nil, err
	}
	if err := b.svc.RunBatch(ctx, spec.BatchID); err != nil {
		return nil, err
	}

	res, err := b.svc.AggregateBatch(ctx, spec.BatchID, batch.AggregateOptions{Redact: b.redact})
	if err != nil {
		return nil, err
	}
	if err := os.MkdirAll(b.dir, 0o755); err != nil {
		return nil, fmt.Errorf("agenttools: 创建导出目录失败: %w", err)
	}
	exportPath := filepath.Join(b.dir, batch.ExportFileName(spec.BatchID, batch.FormatCSV))
	if err := batch.WriteExport(res, batch.FormatCSV, exportPath); err != nil {
		return nil, fmt.Errorf("agenttools: 写结果导出失败: %w", err)
	}

	return &BatchOutcome{
		BatchID:   spec.BatchID,
		Summary:   summarize(res),
		ExportRef: exportPath,
	}, nil
}

// summarize 从汇聚统一表投影批量账目（成功/失败/跳过行数、自愈行数与
// 批次 heal token；正常路径全 0，"自愈另计"对 Agent 可见）。
func summarize(res *batch.Result) BatchSummary {
	s := BatchSummary{HealTokens: res.Tokens.HealTokens}
	for _, row := range res.Rows {
		switch batch.RowStatus(fmt.Sprint(row["_status"])) {
		case batch.RowSuccess:
			s.Succeeded++
		case batch.RowFailed:
			s.Failed++
		case batch.RowSkipped:
			s.Skipped++
		}
		if healed, _ := row["_heal"].(bool); healed {
			s.HealedRows++
		}
	}
	return s
}

// toBatchImportError 把 batch 的逐行错误换算为工具面结构化报告
// （行号+列+原因；Raw 原始值不透传——错误报告出口经 batch 侧脱敏后仍
// 保守省略，I-5 纵深）。
func toBatchImportError(errs *batch.RowErrors) *ErrBatchImport {
	out := &ErrBatchImport{}
	for _, e := range errs.Errors {
		out.Rows = append(out.Rows, RowError{Row: e.Line, Column: e.Column, Reason: e.Reason})
	}
	return out
}

// sanitizeRef 把 skill_ref 转为安全文件名片段。
func sanitizeRef(ref string) string {
	return strings.Map(func(r rune) rune {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9', r == '-', r == '_':
			return r
		default:
			return '-'
		}
	}, ref)
}
