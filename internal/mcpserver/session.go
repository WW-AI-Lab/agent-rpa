// session.go 实现真实会话表（mcp-agent-interface 任务 1.2/2.2，design D5，
// spec「真实会话表与 attached 在场性」）：MCP 会话登记/注销 + 工具调用直接
// 发起的 Run 的 `run_id → 会话` 归属映射，落地 M0 冻结的
// cognition.CallerSessionSource（internal/cognition/session.go 零修改）。
//
// 进程内状态、并发安全、容量有界、不持久化（持久化制造假在场，design D5）；
// 清理三路径：Run 终态释放、会话关闭连带释放、容量上界 FIFO 逐出——逐出仅
// 意味着该 Run 后续认知按 detached 处理（安全侧偏移，不失败）。
package mcpserver

import (
	"fmt"
	"sync"

	"github.com/WW-AI-Lab/Agent-RPA/internal/cognition"
	"github.com/WW-AI-Lab/Agent-RPA/internal/cognition/adapters"
)

// ErrSessionCapacity 表示在场会话数已达容量上界，新会话被拒绝。
var ErrSessionCapacity = fmt.Errorf("mcpserver: 在场 MCP 会话数已达容量上界")

// callerSession 是一条在场 MCP 会话的登记项。callback 是该会话的反向请求
// 通道句柄（outbound 双接口的执行面，session_callback.go），可为 nil
// （client 未声明能力或协议面未挂接）。
type callerSession struct {
	id       string
	callerID string
	callback adapters.CallbackSession
}

// SessionTable 是会话表本体。同一实例同时服务两个消费面：
// inbound 路由查询（cognition.CallerSessionSource）与 outbound 回调执行
// （agent-driver-adapters 的 CallbackSessionSource，接线 gate 见 tasks 5.3）。
type SessionTable struct {
	mu          sync.Mutex
	adapterName string
	maxSessions int
	maxRuns     int

	sessions map[string]*callerSession
	// runs 是 run_id → session_id 归属映射；runOrder 维护 FIFO 逐出序。
	runs     map[string]string
	runOrder []string
}

var _ cognition.CallerSessionSource = (*SessionTable)(nil)

// NewSessionTable 构造会话表。
func NewSessionTable(cfg Config) *SessionTable {
	return &SessionTable{
		adapterName: cfg.AdapterName,
		maxSessions: cfg.MaxSessions,
		maxRuns:     cfg.MaxRuns,
		sessions:    make(map[string]*callerSession),
		runs:        make(map[string]string),
	}
}

// AddSession 登记一条新建立的 MCP 会话；容量满时拒绝（保护长驻进程内存，
// client 收到连接失败可重试）。
func (t *SessionTable) AddSession(sessionID, callerID string) error {
	t.mu.Lock()
	defer t.mu.Unlock()
	if len(t.sessions) >= t.maxSessions {
		return ErrSessionCapacity
	}
	t.sessions[sessionID] = &callerSession{id: sessionID, callerID: callerID}
	return nil
}

// RemoveSession 注销一条已关闭的 MCP 会话，并连带清理其全部 Run 归属
// （会话关闭路径：同 Run 后续认知需求回落 detached）。
func (t *SessionTable) RemoveSession(sessionID string) {
	t.mu.Lock()
	defer t.mu.Unlock()
	delete(t.sessions, sessionID)
	kept := t.runOrder[:0]
	for _, runID := range t.runOrder {
		if t.runs[runID] == sessionID {
			delete(t.runs, runID)
			continue
		}
		kept = append(kept, runID)
	}
	t.runOrder = kept
}

// RegisterRun 登记一个由该会话的工具调用直接发起的 Run。
// run_batch 的行 Run 经队列消费创建、MUST NOT 经此登记（spec：批量行自愈
// 按 batch 契约走 detached）。容量上界满时 FIFO 逐出最旧归属。
func (t *SessionTable) RegisterRun(runID, sessionID string) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if _, ok := t.sessions[sessionID]; !ok {
		return // 会话已关闭：不登记，等价 detached。
	}
	if _, dup := t.runs[runID]; dup {
		return
	}
	for len(t.runs) >= t.maxRuns && len(t.runOrder) > 0 {
		oldest := t.runOrder[0]
		t.runOrder = t.runOrder[1:]
		delete(t.runs, oldest)
	}
	t.runs[runID] = sessionID
	t.runOrder = append(t.runOrder, runID)
}

// ReleaseRun 清理一个已到达终态的 Run 归属（Run 终态路径）。
func (t *SessionTable) ReleaseRun(runID string) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if _, ok := t.runs[runID]; !ok {
		return
	}
	delete(t.runs, runID)
	for i, id := range t.runOrder {
		if id == runID {
			t.runOrder = append(t.runOrder[:i], t.runOrder[i+1:]...)
			break
		}
	}
}

// SessionForRun 实现 cognition.CallerSessionSource：在场会话发起的 Run 返回
// Present: true 的 CallerSession；会话已关闭/程序化调用/未登记（含被逐出）
// 一律 not found——与 M0 骨架桩的"无会话"语义逐一等价（I-6）。
func (t *SessionTable) SessionForRun(runID string) (cognition.CallerSession, bool) {
	t.mu.Lock()
	defer t.mu.Unlock()
	sessionID, ok := t.runs[runID]
	if !ok {
		return cognition.CallerSession{}, false
	}
	sess, ok := t.sessions[sessionID]
	if !ok {
		return cognition.CallerSession{}, false
	}
	return cognition.CallerSession{
		CallerID:    sess.callerID,
		AdapterName: t.adapterName,
		Present:     true,
	}, true
}

// Counts 返回在场会话数与登记 Run 数（REST 状态查询消费，脱敏）。
func (t *SessionTable) Counts() (sessions, runs int) {
	t.mu.Lock()
	defer t.mu.Unlock()
	return len(t.sessions), len(t.runs)
}

// RunIDs 返回当前登记的全部 run_id 快照（组件 Stop 收尾消费：未关闭的
// 低层会话按放弃语义收尾）。
func (t *SessionTable) RunIDs() []string {
	t.mu.Lock()
	defer t.mu.Unlock()
	out := make([]string, len(t.runOrder))
	copy(out, t.runOrder)
	return out
}

// Clear 清空会话表（组件 Stop 语义：终结全部在场会话）。
func (t *SessionTable) Clear() {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.sessions = make(map[string]*callerSession)
	t.runs = make(map[string]string)
	t.runOrder = nil
}
