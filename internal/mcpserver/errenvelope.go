// errenvelope.go 是统一错误信封的单一映射层（mcp-agent-interface 任务 2.4，
// design D8，spec「统一错误与升级语义信封」）：底层结构化错误 → 六语义码 +
// 结构化字段（run_id/reason/from/to/param/明细）。MCP 面与 REST 面消费同一
// 映射（双面一致）；协议级 error 只留给协议/参数错误。
package mcpserver

import (
	"errors"

	"github.com/WW-AI-Lab/Agent-RPA/internal/agenttools"
)

// ErrorBody 是信封的线格式（Response.Error）。
type ErrorBody struct {
	Code               string           `json:"code"`
	Message            string           `json:"message,omitempty"`
	RunID              string           `json:"run_id,omitempty"`
	SessionID          string           `json:"session_id,omitempty"`
	SnapshotID         string           `json:"snapshot_id,omitempty"`
	Epoch              uint64           `json:"epoch,omitempty"`
	Reason             string           `json:"reason,omitempty"`
	From               string           `json:"from,omitempty"`
	To                 string           `json:"to,omitempty"`
	Param              string           `json:"param,omitempty"`
	Cost               *agenttools.Cost `json:"cost,omitempty"`
	Details            []map[string]any `json:"details,omitempty"`
	ActionID           string           `json:"action_id,omitempty"`
	ExpectedEpoch      uint64           `json:"expected_epoch,omitempty"`
	ObservedEpoch      uint64           `json:"observed_epoch,omitempty"`
	TerminalState      string           `json:"terminal_state,omitempty"`
	SideEffectState    string           `json:"side_effect_state,omitempty"`
	NavigationState    string           `json:"navigation_state,omitempty"`
	StabilityState     string           `json:"stability_state,omitempty"`
	PostconditionState string           `json:"postcondition_state,omitempty"`
	InputPath          string           `json:"input_path,omitempty"`
	InputEventCount    uint32           `json:"input_event_count,omitempty"`
	Retryable          bool             `json:"retryable,omitempty"`
	Duplicate          bool             `json:"duplicate,omitempty"`
	Degraded           bool             `json:"degraded,omitempty"`
}

// toErrorBody 把 agenttools.ToolError 转为线格式。
func toErrorBody(e *agenttools.ToolError) *ErrorBody {
	return &ErrorBody{
		Code:               string(e.Code),
		Message:            e.Message,
		RunID:              e.RunID,
		SessionID:          e.SessionID,
		SnapshotID:         e.SnapshotID,
		Epoch:              e.Epoch,
		Reason:             e.Reason,
		From:               e.From,
		To:                 e.To,
		Param:              e.Param,
		Cost:               e.Cost,
		Details:            e.Details,
		ActionID:           e.ActionID,
		ExpectedEpoch:      e.ExpectedEpoch,
		ObservedEpoch:      e.ObservedEpoch,
		TerminalState:      e.TerminalState,
		SideEffectState:    e.SideEffectState,
		NavigationState:    e.NavigationState,
		StabilityState:     e.StabilityState,
		PostconditionState: e.PostconditionState,
		InputPath:          e.InputPath,
		InputEventCount:    e.InputEventCount,
		Retryable:          e.Retryable,
		Duplicate:          e.Duplicate,
		Degraded:           e.Degraded,
	}
}

// classifyError 判定一个 handler 错误是否属于语义信封（业务状态）。
// 返回 (body, true) 表示信封承载；(nil, false) 表示协议/参数错误。
//
// 主路径是 handler 直接返回 *agenttools.ToolError（含 registry 哨兵错误
// 的 SKILL_NOT_FOUND 映射——该映射在 agenttools 层完成，本包零 registry
// import 的调用边约束使然）；本层只兜底 agenttools 自有结构化错误类型
// 未经 handler 信封化就漏出的情形，保证双面一致的最后防线。
func classifyError(err error) (*ErrorBody, bool) {
	var te *agenttools.ToolError
	if errors.As(err, &te) {
		return toErrorBody(te), true
	}
	var notPending *agenttools.ErrNotPending
	if errors.As(err, &notPending) {
		return &ErrorBody{
			Code:    string(agenttools.CodeRunNotPending),
			Message: notPending.Error(),
			RunID:   notPending.RunID,
		}, true
	}
	var batchImport *agenttools.ErrBatchImport
	if errors.As(err, &batchImport) {
		details := make([]map[string]any, 0, len(batchImport.Rows))
		for _, r := range batchImport.Rows {
			details = append(details, map[string]any{
				"row":    r.Row,
				"column": r.Column,
				"reason": r.Reason,
			})
		}
		return &ErrorBody{
			Code:    string(agenttools.CodeBatchImportFailed),
			Message: batchImport.Error(),
			Details: details,
		}, true
	}
	return nil, false
}
