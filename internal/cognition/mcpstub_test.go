package cognition

import (
	"context"
	"reflect"
	"testing"

	"github.com/WW-AI-Lab/Agent-RPA/internal/daemon"
)

// TestMCPStubRegistryLifecycle：桩可注册进 daemon.Registry 并随
// StartAll/StopAll 正常启停。cmd/praxisd 的 main.go 尚未由
// bootstrap-praxisd-skeleton 写出（其任务 4.2 未完成），故以本测试
// 代替"praxisd 启动正常"的验证。
func TestMCPStubRegistryLifecycle(t *testing.T) {
	reg := daemon.NewRegistry(nil)
	stub := NewMCPServerStub()
	if stub.Name() != "mcp-server" {
		t.Fatalf("组件名应为 mcp-server，got %q", stub.Name())
	}
	if err := reg.Register(stub); err != nil {
		t.Fatalf("注册失败: %v", err)
	}
	ctx := context.Background()
	if err := reg.StartAll(ctx); err != nil {
		t.Fatalf("StartAll 失败: %v", err)
	}
	for _, st := range reg.Statuses() {
		if st.Name == "mcp-server" && st.State != string(daemon.StateRunning) {
			t.Errorf("启动后状态应为 running，got %q", st.State)
		}
	}
	if err := reg.StopAll(ctx); err != nil {
		t.Fatalf("StopAll 失败: %v", err)
	}
	for _, st := range reg.Statuses() {
		if st.Name == "mcp-server" && st.State != string(daemon.StateStopped) {
			t.Errorf("停止后状态应为 stopped，got %q", st.State)
		}
	}
}

// TestMCPStubSessionNotFound：桩无会话表，任意 runID 恒返回零值与 false。
func TestMCPStubSessionNotFound(t *testing.T) {
	var src CallerSessionSource = NewMCPServerStub()
	sess, ok := src.SessionForRun("run-anything")
	if ok {
		t.Error("桩不应报告任何在场会话")
	}
	if sess != (CallerSession{}) {
		t.Errorf("会话应为零值: %+v", sess)
	}
	if _, ok := src.SessionForRun(""); ok {
		t.Error("空 runID 也不应命中会话")
	}
}

// TestMCPStubNoBusinessToolSurface：导出方法面锁定为 Component 三方法 +
// SessionForRun——桩若长出 explore_task/run_skill 之类的业务工具符号，
// 即侵入 M5 mcp-agent-interface 的范围。
func TestMCPStubNoBusinessToolSurface(t *testing.T) {
	allowed := map[string]bool{
		"Name": true, "Start": true, "Stop": true, "SessionForRun": true,
	}
	typ := reflect.TypeOf(NewMCPServerStub())
	for i := 0; i < typ.NumMethod(); i++ {
		name := typ.Method(i).Name
		if !allowed[name] {
			t.Errorf("桩暴露了超出占位范围的导出方法: %s", name)
		}
	}
	if typ.NumMethod() != len(allowed) {
		t.Errorf("导出方法数应为 %d，got %d", len(allowed), typ.NumMethod())
	}
}
