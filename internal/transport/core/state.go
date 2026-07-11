package core

import (
	"fmt"
	"log/slog"
	"sync"
)

// State 是单会话生命周期状态（browser-lifecycle spec「会话生命周期状态机」，
// 蓝图 04 §2）。恰好 10 态，不增不减。
type State string

const (
	StateIdle         State = "Idle"
	StateLaunching    State = "Launching"
	StateWarming      State = "Warming"
	StateReady        State = "Ready"
	StateBusy         State = "Busy"
	StateRecovering   State = "Recovering"
	StateDraining     State = "Draining"
	StateParked       State = "Parked"
	StateLaunchFailed State = "LaunchFailed"
	StateFailed       State = "Failed"
)

// AllStates 是 10 个合法状态的枚举，供测试全枚举转移矩阵使用。
var AllStates = []State{
	StateIdle, StateLaunching, StateWarming, StateReady, StateBusy,
	StateRecovering, StateDraining, StateParked, StateLaunchFailed, StateFailed,
}

// legalTransitions 是唯一合法转移表：键为 from，值集合为允许的 to。
// 表内容与 browser-lifecycle spec 逐条对齐，任何未列出的转移一律拒绝。
// 显式转移表（而非散落布尔标志）让"非法转移可断言"成为单测的一等公民（design 决策）。
var legalTransitions = map[State]map[State]bool{
	StateIdle:         {StateLaunching: true},
	StateLaunching:    {StateWarming: true},
	StateWarming:      {StateReady: true, StateLaunchFailed: true},
	StateReady:        {StateBusy: true, StateDraining: true},
	StateBusy:         {StateReady: true, StateRecovering: true},
	StateRecovering:   {StateReady: true, StateFailed: true},
	StateDraining:     {StateParked: true},
	StateParked:       {StateReady: true, StateIdle: true},
	StateLaunchFailed: {StateIdle: true},
	StateFailed:       {StateIdle: true},
}

// CanTransition 报告 from→to 是否为合法转移，供池/生命周期在转移前预检。
func CanTransition(from, to State) bool {
	return legalTransitions[from][to]
}

// ErrIllegalTransition 由 Machine.To 在非法转移时返回，包装 from/to 供调用方判定。
type ErrIllegalTransition struct {
	SessionID string
	From      State
	To        State
}

func (e *ErrIllegalTransition) Error() string {
	return fmt.Sprintf("非法状态转移 %s→%s（会话 %s）", e.From, e.To, e.SessionID)
}

// Machine 是单会话状态机。转移串行化在单点（会话级 mutex），避免空闲回收与
// 复用产生竞态（design 风险项）。每次成功转移输出含
// session_id/from/to/reason 的结构化日志；非法转移拒绝且记 error 日志、状态不变。
type Machine struct {
	mu        sync.Mutex
	sessionID string
	state     State
	logger    *slog.Logger
}

// NewMachine 创建一个初始处于 Idle 的状态机。logger 为 nil 时用 slog.Default。
func NewMachine(sessionID string, logger *slog.Logger) *Machine {
	if logger == nil {
		logger = slog.Default()
	}
	return &Machine{
		sessionID: sessionID,
		state:     StateIdle,
		logger:    logger.With("component", "browser-lifecycle", "session_id", sessionID),
	}
}

// State 返回当前状态（并发安全）。
func (m *Machine) State() State {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.state
}

// To 尝试转移到 to：合法则更新状态并记 info 日志，非法则保持状态不变、记 error
// 日志并返回 *ErrIllegalTransition。reason 是转移触发原因，进入结构化日志。
func (m *Machine) To(to State, reason string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	from := m.state
	if !legalTransitions[from][to] {
		m.logger.Error("illegal state transition",
			"from", string(from), "to", string(to), "reason", reason)
		return &ErrIllegalTransition{SessionID: m.sessionID, From: from, To: to}
	}
	m.state = to
	m.logger.Info("state transition",
		"from", string(from), "to", string(to), "reason", reason)
	return nil
}
