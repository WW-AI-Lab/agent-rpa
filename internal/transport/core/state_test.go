package core

import (
	"bytes"
	"encoding/json"
	"log/slog"
	"strings"
	"testing"
)

// legalPairs 是 browser-lifecycle spec 逐条列出的全部合法转移，作为单测真理源。
// 与 legalTransitions 表分离手写，防止"表改错、测试跟着错"的同源漂移。
var legalPairs = map[[2]State]bool{
	{StateIdle, StateLaunching}:       true,
	{StateLaunching, StateWarming}:    true,
	{StateWarming, StateReady}:        true,
	{StateWarming, StateLaunchFailed}: true,
	{StateReady, StateBusy}:           true,
	{StateBusy, StateReady}:           true,
	{StateBusy, StateRecovering}:      true,
	{StateRecovering, StateReady}:     true,
	{StateRecovering, StateFailed}:    true,
	{StateReady, StateDraining}:       true,
	{StateDraining, StateParked}:      true,
	{StateParked, StateReady}:         true,
	{StateParked, StateIdle}:          true,
	{StateLaunchFailed, StateIdle}:    true,
	{StateFailed, StateIdle}:          true,
}

// TestTransitionMatrixExhaustive 全枚举 10×10 转移矩阵：每一对 (from,to) 都断言
// CanTransition 与 spec 手写清单一致，覆盖全部合法/非法转移（tasks.md 2.1）。
func TestTransitionMatrixExhaustive(t *testing.T) {
	for _, from := range AllStates {
		for _, to := range AllStates {
			want := legalPairs[[2]State{from, to}]
			if got := CanTransition(from, to); got != want {
				t.Errorf("CanTransition(%s, %s) = %v, want %v", from, to, got, want)
			}
		}
	}
}

// TestMachineLegalTransitionLogs 断言合法转移更新状态并输出含
// session_id/from/to/reason 的结构化日志。
func TestMachineLegalTransitionLogs(t *testing.T) {
	var buf bytes.Buffer
	logger := slog.New(slog.NewJSONHandler(&buf, nil))
	m := NewMachine("sess-A", logger)

	if got := m.State(); got != StateIdle {
		t.Fatalf("初始状态 = %s, want Idle", got)
	}
	if err := m.To(StateLaunching, "session_requested"); err != nil {
		t.Fatalf("Idle→Launching 应合法: %v", err)
	}
	if got := m.State(); got != StateLaunching {
		t.Fatalf("转移后状态 = %s, want Launching", got)
	}

	var entry map[string]any
	if err := json.Unmarshal([]byte(strings.TrimSpace(buf.String())), &entry); err != nil {
		t.Fatalf("日志不是合法 JSON: %v", err)
	}
	for _, field := range []string{"session_id", "from", "to", "reason"} {
		if _, ok := entry[field]; !ok {
			t.Errorf("转移日志缺少字段 %q: %v", field, entry)
		}
	}
	if entry["from"] != "Idle" || entry["to"] != "Launching" || entry["reason"] != "session_requested" {
		t.Errorf("转移日志字段值异常: %v", entry)
	}
	if entry["session_id"] != "sess-A" {
		t.Errorf("session_id = %v, want sess-A", entry["session_id"])
	}
}

// TestMachineIllegalTransitionRejected 断言非法转移被拒绝、状态不变、记 error 日志、
// 返回 *ErrIllegalTransition（spec：Parked→Busy 未经 Ready 为非法）。
func TestMachineIllegalTransitionRejected(t *testing.T) {
	var buf bytes.Buffer
	logger := slog.New(slog.NewJSONHandler(&buf, nil))
	m := NewMachine("sess-B", logger)

	// 先合法走到 Parked：Idle→Launching→Warming→Ready→Draining→Parked。
	steps := [][2]any{
		{StateLaunching, "req"}, {StateWarming, "launched"}, {StateReady, "coherent"},
		{StateDraining, "idle_timeout"}, {StateParked, "saved"},
	}
	for _, s := range steps {
		if err := m.To(s[0].(State), s[1].(string)); err != nil {
			t.Fatalf("前置转移 %v 应合法: %v", s[0], err)
		}
	}
	buf.Reset()

	err := m.To(StateBusy, "illegal_shortcut")
	if err == nil {
		t.Fatal("Parked→Busy 应被拒绝")
	}
	var illegal *ErrIllegalTransition
	if !as(err, &illegal) {
		t.Fatalf("错误类型 = %T, want *ErrIllegalTransition", err)
	}
	if got := m.State(); got != StateParked {
		t.Errorf("非法转移后状态应保持 Parked, got %s", got)
	}

	var entry map[string]any
	if err := json.Unmarshal([]byte(strings.TrimSpace(buf.String())), &entry); err != nil {
		t.Fatalf("错误日志不是合法 JSON: %v", err)
	}
	if entry["level"] != "ERROR" {
		t.Errorf("非法转移应记 error 级日志, got level=%v", entry["level"])
	}
}

// as 是测试内联的 errors.As，避免在测试里额外 import errors。
func as(err error, target **ErrIllegalTransition) bool {
	if e, ok := err.(*ErrIllegalTransition); ok {
		*target = e
		return true
	}
	return false
}
