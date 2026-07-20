package mcpserver

// 统一错误信封映射单测（mcp-agent-interface 任务 2.4 完成标准：六语义码
// 逐一映射 + 底层结构化错误兜底归类 + 协议错误不入信封，spec「统一错误与
// 升级语义信封」、design D8）。双面一致由 MCP/REST 消费同一 classifyError/
// toErrorBody 传递保证（REST 侧断言见 rest_test.go）。

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/WW-AI-Lab/Agent-RPA/internal/agenttools"
)

// marshalBody 序列化信封并解回 map，供线格式（json tag）断言。
func marshalBody(t *testing.T, body *ErrorBody) map[string]any {
	t.Helper()
	raw, err := json.Marshal(body)
	if err != nil {
		t.Fatalf("marshal ErrorBody: %v", err)
	}
	var m map[string]any
	if err := json.Unmarshal(raw, &m); err != nil {
		t.Fatalf("unmarshal ErrorBody: %v", err)
	}
	return m
}

// Scenario: 六语义码逐一经 classifyError/toErrorBody 映射，线格式字段齐备
// （code/run_id/reason/from/to/cost/details 的 json tag 正确序列化）。
func TestClassifySixSemanticCodes(t *testing.T) {
	cases := map[string]struct {
		in   *agenttools.ToolError
		want map[string]any
	}{
		"SKILL_NOT_FOUND": {
			in: &agenttools.ToolError{
				Code:    agenttools.CodeSkillNotFound,
				Message: "技能 checkout@ecom-x 不存在",
			},
			want: map[string]any{
				"code":    "SKILL_NOT_FOUND",
				"message": "技能 checkout@ecom-x 不存在",
			},
		},
		"SKILL_DEPRECATED": {
			in: &agenttools.ToolError{
				Code:    agenttools.CodeSkillDeprecated,
				Message: "技能 checkout@ecom-x 已弃用",
			},
			want: map[string]any{
				"code":    "SKILL_DEPRECATED",
				"message": "技能 checkout@ecom-x 已弃用",
			},
		},
		"NEEDS_HUMAN(reason=captcha)": {
			in: &agenttools.ToolError{
				Code: agenttools.CodeNeedsHuman, RunID: "run-42", SessionID: "session-42",
				SnapshotID: "snapshot-42", Epoch: 42, Reason: "captcha",
			},
			want: map[string]any{
				"code": "NEEDS_HUMAN", "run_id": "run-42", "session_id": "session-42",
				"snapshot_id": "snapshot-42", "epoch": float64(42), "reason": "captcha",
			},
		},
		"NEEDS_APPROVAL": {
			in: &agenttools.ToolError{
				Code:    agenttools.CodeNeedsApproval,
				RunID:   "run-43",
				Message: "下单动作待人工审批",
			},
			want: map[string]any{
				"code":    "NEEDS_APPROVAL",
				"run_id":  "run-43",
				"message": "下单动作待人工审批",
			},
		},
		"TIER_ESCALATED(from,to)": {
			in: &agenttools.ToolError{
				Code:  agenttools.CodeTierEscalated,
				RunID: "run-44",
				From:  "T0",
				To:    "T1",
			},
			want: map[string]any{
				"code":   "TIER_ESCALATED",
				"run_id": "run-44",
				"from":   "T0",
				"to":     "T1",
			},
		},
		"BUDGET_EXCEEDED": {
			in: &agenttools.ToolError{
				Code:  agenttools.CodeBudgetExceeded,
				RunID: "run-45",
				Cost:  &agenttools.Cost{Tokens: 5000},
			},
			want: map[string]any{
				"code":   "BUDGET_EXCEEDED",
				"run_id": "run-45",
			},
		},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			body, ok := classifyError(tc.in)
			if !ok {
				t.Fatal("classifyError = (_, false), want 信封承载")
			}
			m := marshalBody(t, body)
			for key, want := range tc.want {
				if got := m[key]; got != want {
					t.Errorf("线格式字段 %q = %v, want %v", key, got, want)
				}
			}
			// omitempty：未赋值字段不得出现在线格式（信封紧凑可编程）。
			for _, absent := range []string{"param", "details"} {
				if _, present := m[absent]; present {
					t.Errorf("线格式不应含未赋值字段 %q: %v", absent, m)
				}
			}
		})
	}

	// BUDGET_EXCEEDED 的 cost 子对象单独断言（json tag: cost.tokens）。
	body, ok := classifyError(&agenttools.ToolError{
		Code: agenttools.CodeBudgetExceeded,
		Cost: &agenttools.Cost{Tokens: 5000},
	})
	if !ok {
		t.Fatal("classifyError(BUDGET_EXCEEDED) 应入信封")
	}
	m := marshalBody(t, body)
	cost, isMap := m["cost"].(map[string]any)
	if !isMap {
		t.Fatalf("cost 字段 = %v, want 对象", m["cost"])
	}
	if cost["tokens"] != float64(5000) {
		t.Errorf("cost.tokens = %v, want 5000", cost["tokens"])
	}
}

// Scenario: ErrNotPending 兜底归类为 RUN_NOT_PENDING，Message 含当前状态、
// 携带 run_id（approve 收到非待批 Run 的结构化呈现）。
func TestClassifyErrNotPending(t *testing.T) {
	err := &agenttools.ErrNotPending{RunID: "run-9", CurrentStatus: "succeeded"}
	body, ok := classifyError(fmt.Errorf("approve: %w", err))
	if !ok {
		t.Fatal("classifyError(ErrNotPending) = (_, false), want 信封承载")
	}
	if body.Code != string(agenttools.CodeRunNotPending) {
		t.Errorf("Code = %q, want RUN_NOT_PENDING", body.Code)
	}
	if body.RunID != "run-9" {
		t.Errorf("RunID = %q, want run-9", body.RunID)
	}
	if !strings.Contains(body.Message, "succeeded") {
		t.Errorf("Message 应含当前状态 succeeded, got %q", body.Message)
	}
}

// Scenario: ErrBatchImport 兜底归类为 BATCH_IMPORT_FAILED，Rows 转
// Details（[{row,column,reason}...] 结构化明细，不折叠为自由文本）。
func TestClassifyErrBatchImport(t *testing.T) {
	err := &agenttools.ErrBatchImport{Rows: []agenttools.RowError{
		{Row: 2, Column: "price", Reason: "非数值"},
		{Row: 5, Column: "sku", Reason: "必填缺失"},
	}}
	body, ok := classifyError(err)
	if !ok {
		t.Fatal("classifyError(ErrBatchImport) = (_, false), want 信封承载")
	}
	if body.Code != string(agenttools.CodeBatchImportFailed) {
		t.Errorf("Code = %q, want BATCH_IMPORT_FAILED", body.Code)
	}
	m := marshalBody(t, body)
	details, isSlice := m["details"].([]any)
	if !isSlice || len(details) != 2 {
		t.Fatalf("details = %v, want 2 条逐行明细", m["details"])
	}
	first, _ := details[0].(map[string]any)
	if first["row"] != float64(2) || first["column"] != "price" || first["reason"] != "非数值" {
		t.Errorf("details[0] = %v, want {row:2, column:price, reason:非数值}", first)
	}
}

// Scenario: 普通 error 不入信封（协议/参数错误由传输面按协议 error 呈现）。
func TestClassifyPlainErrorIsProtocolError(t *testing.T) {
	for name, err := range map[string]error{
		"普通 error":       errors.New("boom"),
		"ErrBadArg":      &agenttools.ErrBadArg{Param: "skill_ref", Message: "必填"},
		"ErrUnknownTool": &agenttools.ErrUnknownTool{Name: "nope"},
	} {
		t.Run(name, func(t *testing.T) {
			if body, ok := classifyError(err); ok {
				t.Errorf("classifyError = (%+v, true), want (nil, false)", body)
			}
		})
	}
}

func TestClassifyActionOutcomeFields(t *testing.T) {
	body, ok := classifyError(&agenttools.ToolError{
		Code: agenttools.CodeActionTimeout, ActionID: "act-9",
		ExpectedEpoch: 8, ObservedEpoch: 9,
		TerminalState: "timeout", SideEffectState: "unknown",
		NavigationState: "started", StabilityState: "timeout",
		PostconditionState: "pending", InputPath: "cdp_fallback",
		InputEventCount: 1, Retryable: false, Degraded: true,
	})
	if !ok {
		t.Fatal("动作错误必须进入统一语义信封")
	}
	got := marshalBody(t, body)
	want := map[string]any{
		"code": "ACTION_TIMEOUT", "action_id": "act-9",
		"expected_epoch": float64(8), "observed_epoch": float64(9),
		"terminal_state": "timeout", "side_effect_state": "unknown",
		"navigation_state": "started", "stability_state": "timeout",
		"postcondition_state": "pending", "input_path": "cdp_fallback",
		"input_event_count": float64(1), "degraded": true,
	}
	for key, value := range want {
		if got[key] != value {
			t.Errorf("%s=%v, want %v; body=%v", key, got[key], value, got)
		}
	}
}
