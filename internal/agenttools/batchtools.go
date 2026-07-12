// batchtools.go 实现批量双工具（mcp-agent-interface 任务 3.4，spec「批量工具
// generate_template 与 run_batch」）：薄封装 batch-parameter-template 的进程内
// Go 能力面（BatchService 接缝），零批量逻辑重复；正常路径 0 Token（I-4/I-6）。
package agenttools

import (
	"context"
	"errors"
)

func registerBatchTools(reg *Registry, deps Deps) error {
	tools := []Tool{
		{
			Name: "generate_template",
			Description: "按技能 io.inputs 生成批量参数模板文件（csv/xlsx），零 LLM。" +
				"技能含机密时模板不出机密列。",
			InputSchema: objectSchema(map[string]any{
				"skill_ref": map[string]any{"type": "string"},
				"format":    map[string]any{"type": "string", "enum": []any{"csv", "xlsx"}},
			}, "skill_ref", "format"),
			Handler: func(ctx context.Context, call *Call) (any, error) {
				return generateTemplate(ctx, deps, call)
			},
		},
		{
			Name: "run_batch",
			Description: "以填好的参数表格批量回放技能，返回 batch_id、账目 summary 与结果导出引用。" +
				"导入校验失败时返回逐行错误报告（行号+列+原因），不入队执行任何行。正常路径 0 Token，自愈另计且经 summary 可见。",
			InputSchema: objectSchema(map[string]any{
				"skill_ref":       map[string]any{"type": "string"},
				"file":            map[string]any{"type": "string", "description": "已填参数表格的文件引用"},
				"identity_policy": map[string]any{"type": "string", "description": "可选：身份轮换策略"},
			}, "skill_ref", "file"),
			Handler: func(ctx context.Context, call *Call) (any, error) {
				return runBatch(ctx, deps, call)
			},
		},
	}
	for _, t := range tools {
		if err := reg.Register(t); err != nil {
			return err
		}
	}
	return nil
}

// generateTemplateResult 是 generate_template 的成功 payload：模板引用整体
// 透传（机密不出模板列由 batch 能力保证，本层不加工不削弱）。
type generateTemplateResult struct {
	Template *TemplateRef `json:"template"`
}

// generateTemplate 实现任务 3.4 前半：参数校验 + BatchService 薄封装。
func generateTemplate(ctx context.Context, deps Deps, call *Call) (any, error) {
	skillRef, err := requireString(call.Args, "skill_ref")
	if err != nil {
		return nil, err
	}
	format, err := requireString(call.Args, "format")
	if err != nil {
		return nil, err
	}
	if format != "csv" && format != "xlsx" {
		return nil, badArg("format", "必须是 csv 或 xlsx")
	}
	if deps.Batch == nil {
		return nil, Errf(CodeUnavailable,
			"generate_template 依赖 batch 能力未装配（gate 5.1b 未解锁）")
	}
	ref, err := deps.Batch.GenerateTemplate(ctx, skillRef, format)
	if err != nil {
		return nil, err
	}
	return generateTemplateResult{Template: ref}, nil
}

// runBatch 实现任务 3.4 后半：BatchService 薄封装 + 导入校验失败的逐行报告
// 结构化信封化。批量行 Run 走 detached（蓝图 11 §6），刻意不经 call.registerRun
// 登记归属。
func runBatch(ctx context.Context, deps Deps, call *Call) (any, error) {
	skillRef, err := requireString(call.Args, "skill_ref")
	if err != nil {
		return nil, err
	}
	file, err := requireString(call.Args, "file")
	if err != nil {
		return nil, err
	}
	identityPolicy, err := argString(call.Args, "identity_policy")
	if err != nil {
		return nil, err
	}
	if deps.Batch == nil {
		return nil, Errf(CodeUnavailable,
			"run_batch 依赖 batch 能力未装配（gate 5.1b 未解锁）")
	}
	outcome, err := deps.Batch.RunBatch(ctx, BatchRequest{
		SkillRef:       skillRef,
		File:           file,
		IdentityPolicy: identityPolicy,
	})
	if err != nil {
		var imp *ErrBatchImport
		if errors.As(err, &imp) {
			details := make([]map[string]any, 0, len(imp.Rows))
			for _, r := range imp.Rows {
				details = append(details, map[string]any{
					"row":    r.Row,
					"column": r.Column,
					"reason": r.Reason,
				})
			}
			return nil, &ToolError{
				Code:    CodeBatchImportFailed,
				Message: "批量导入校验失败，未入队执行任何行；逐行错误见 details",
				Details: details,
			}
		}
		return nil, err
	}
	return outcome, nil
}
