// mcpserver_session_contract_test.go 是 attached 会话表与双接口契约测试
// （mcp-agent-interface tasks 7.5，spec「真实会话表与 attached 在场性」
// 「会话对象满足 inbound 与 outbound 双接口」、cognition-port MODIFIED delta）：
//   - SessionForRun 三态：在场 / 会话关闭回落 detached / 程序化 not found；
//   - 无会话时与 M0 MCPServerStub 行为逐一等价（I-6）；
//   - 容量逐出后同 Run 按 detached 处理（安全侧偏移）；
//   - 同一会话对象过 CallerSessionSource + CallbackSessionSource 两组契约
//     断言；client 无反向能力时结构化降级（等价不在场，不阻塞不崩溃）。
package invariants

import (
	"context"
	"fmt"
	"testing"

	"github.com/WW-AI-Lab/Agent-RPA/internal/cognition"
	"github.com/WW-AI-Lab/Agent-RPA/internal/cognition/adapters"
	"github.com/WW-AI-Lab/Agent-RPA/internal/mcpserver"
)

func newContractTable(t *testing.T, maxSessions, maxRuns int) *mcpserver.SessionTable {
	t.Helper()
	return mcpserver.NewSessionTable(mcpserver.Config{
		Enabled:     true,
		MaxSessions: maxSessions,
		MaxRuns:     maxRuns,
		AdapterName: "mcp-inbound",
	})
}

// TestSessionForRunThreeStates：在场 / 会话关闭 / 程序化三态。
func TestSessionForRunThreeStates(t *testing.T) {
	table := newContractTable(t, 4, 16)
	if err := table.AddSession("s1", "cursor-agent"); err != nil {
		t.Fatalf("AddSession: %v", err)
	}
	table.RegisterRun("run-present", "s1")

	// 在场：Present true + CallerID/AdapterName 可路由。
	got, ok := table.SessionForRun("run-present")
	if !ok || !got.Present {
		t.Fatalf("在场 Run 应返回 Present:true, got (%+v, %v)", got, ok)
	}
	if got.CallerID != "cursor-agent" || got.AdapterName != "mcp-inbound" {
		t.Errorf("CallerSession = %+v，CallerID/AdapterName 不可路由", got)
	}

	// 会话关闭：同 Run 回落 detached（not found 语义）。
	table.RemoveSession("s1")
	if _, ok := table.SessionForRun("run-present"); ok {
		t.Error("会话关闭后同 Run 必须回落 detached（not found）")
	}

	// 程序化：未登记 Run 恒 not found。
	if _, ok := table.SessionForRun("run-programmatic"); ok {
		t.Error("程序化/未登记 Run 必须返回 not found")
	}
}

// TestEmptyTableEquivalentToM0Stub：无任何 MCP 会话时，会话表与 M0 骨架桩
// 的可观察行为逐一等价（cognition-port MODIFIED delta 的等价语义 scenario）。
func TestEmptyTableEquivalentToM0Stub(t *testing.T) {
	table := newContractTable(t, 4, 16)
	stub := cognition.NewMCPServerStub()

	for _, runID := range []string{"", "run-1", "run_abc", "batch-row-9"} {
		gotS, okS := stub.SessionForRun(runID)
		gotT, okT := table.SessionForRun(runID)
		if okS != okT || gotS != gotT {
			t.Errorf("run %q: 表 (%+v,%v) 与桩 (%+v,%v) 行为不等价",
				runID, gotT, okT, gotS, okS)
		}
	}
}

// TestRunEvictionFallsBackDetached：容量逐出后同 Run 按 detached 处理
// （安全侧偏移，不失败）。
func TestRunEvictionFallsBackDetached(t *testing.T) {
	table := newContractTable(t, 2, 3)
	if err := table.AddSession("s1", "agent-a"); err != nil {
		t.Fatalf("AddSession: %v", err)
	}
	for i := 0; i < 4; i++ {
		table.RegisterRun(fmt.Sprintf("run-%d", i), "s1")
	}
	// 容量 3：run-0 被 FIFO 逐出。
	if _, ok := table.SessionForRun("run-0"); ok {
		t.Error("被逐出的 Run 必须按 detached 处理（not found）")
	}
	for i := 1; i < 4; i++ {
		if _, ok := table.SessionForRun(fmt.Sprintf("run-%d", i)); !ok {
			t.Errorf("run-%d 不应被逐出", i)
		}
	}
}

// fakeCallbackSession 是反向通道句柄 fake：支持面可配置。
type fakeCallbackSession struct {
	supports bool
	calls    int
}

func (f *fakeCallbackSession) SupportsCallback() bool { return f.supports }

func (f *fakeCallbackSession) Callback(ctx context.Context, req adapters.CallbackRequest) (*adapters.CallbackResponse, error) {
	f.calls++
	return &adapters.CallbackResponse{Text: `{"pass": true, "reason": "ok"}`}, nil
}

// TestSessionObjectSatisfiesBothInterfaces：同一会话对象（SessionTable）
// 同时满足 inbound CallerSessionSource 与 outbound CallbackSessionSource，
// 在场性查询与回调通道句柄指向同一条 inbound 会话。
func TestSessionObjectSatisfiesBothInterfaces(t *testing.T) {
	table := newContractTable(t, 4, 16)

	// 编译期双接口断言（M0 冻结类型零修改的实现侧证据）。
	var _ cognition.CallerSessionSource = table
	var _ adapters.CallbackSessionSource = table

	if err := table.AddSession("s1", "cursor-agent"); err != nil {
		t.Fatalf("AddSession: %v", err)
	}
	cb := &fakeCallbackSession{supports: true}
	table.SetCallback("s1", cb)
	table.RegisterRun("run-1", "s1")

	// inbound 面：路由查询在场。
	caller, ok := table.SessionForRun("run-1")
	if !ok || !caller.Present {
		t.Fatalf("CallerSessionSource 断言失败: (%+v, %v)", caller, ok)
	}
	// outbound 面：回调通道可取得且指向同一会话。
	session, ok := table.CallbackSessionForRun("run-1")
	if !ok || session == nil {
		t.Fatal("CallbackSessionSource 断言失败：在场会话必须能取得回调通道")
	}
	if !session.SupportsCallback() {
		t.Error("通道句柄能力声明丢失")
	}
	if _, err := session.Callback(context.Background(), adapters.CallbackRequest{Prompt: "x"}); err != nil {
		t.Errorf("Callback: %v", err)
	}
	if cb.calls != 1 {
		t.Errorf("回调必须落到挂接的同一条 inbound 会话通道, calls=%d", cb.calls)
	}

	// 会话关闭后两面同步失效。
	table.RemoveSession("s1")
	if _, ok := table.SessionForRun("run-1"); ok {
		t.Error("关闭后 inbound 面仍在场")
	}
	if _, ok := table.CallbackSessionForRun("run-1"); ok {
		t.Error("关闭后 outbound 面仍可取得通道")
	}
}

// TestCallbackDegradesWithoutClientCapability：client 未声明反向请求能力/
// 未挂接通道时，outbound 消费方（CursorCallbackAdapter）得到结构化错误——
// 等价"会话不在场"，Router 按既有语义降级，不阻塞不崩溃。
func TestCallbackDegradesWithoutClientCapability(t *testing.T) {
	table := newContractTable(t, 4, 16)
	if err := table.AddSession("s1", "plain-client"); err != nil {
		t.Fatalf("AddSession: %v", err)
	}
	table.RegisterRun("run-1", "s1")

	adapter := adapters.NewCursorCallbackAdapter(table)
	if err := adapter.Configure(cognition.AdapterConfig{
		Name: "mcp-inbound", Type: cognition.AdapterMCPServerInbound,
	}); err != nil {
		t.Fatalf("Configure: %v", err)
	}
	env := &cognition.Envelope{
		RequestType:  cognition.RequestValidate,
		RunID:        "run-1",
		ReturnSchema: cognition.SchemaVerdictWithReason,
		Validate:     &cognition.ValidateInput{GoalOrStep: "g"},
	}

	// 无通道句柄（client 未协商能力）：结构化错误。
	if _, err := adapter.Invoke(context.Background(), env); err == nil {
		t.Fatal("无回调通道必须结构化失败而非阻塞")
	}

	// 有通道但未声明能力：同样结构化降级。
	table.SetCallback("s1", &fakeCallbackSession{supports: false})
	if _, err := adapter.Invoke(context.Background(), env); err == nil {
		t.Fatal("client 未声明反向能力必须结构化失败")
	}

	// 声明能力后同一会话对象即可完成回调闭环（fake client 能力协商用例）。
	table.SetCallback("s1", &fakeCallbackSession{supports: true})
	res, err := adapter.Invoke(context.Background(), env)
	if err != nil {
		t.Fatalf("能力就绪后 Invoke: %v", err)
	}
	if _, ok := res.Value.(*cognition.VerdictWithReason); !ok {
		t.Errorf("回调返回未按 return_schema 解码: %T", res.Value)
	}
}
