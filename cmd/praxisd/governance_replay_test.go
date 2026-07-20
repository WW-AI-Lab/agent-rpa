package main

import (
	"testing"

	browsernode "github.com/WW-AI-Lab/Agent-RPA/api/proto"
	"github.com/WW-AI-Lab/Agent-RPA/drivers/fake"
	"github.com/WW-AI-Lab/Agent-RPA/internal/selfheal"
)

// TestReplaySelfHealFactoryWiresRealHook 防止 daemon 真实回放装配只接 Vault、
// 遗漏 self-heal 挂载点。具体分级算法由 selfheal 包测试覆盖；这里锁定
// composition root 确实为每个 Run 产出真实 Hook。
func TestReplaySelfHealFactoryWiresRealHook(t *testing.T) {
	client := fake.NewHarness(t)
	factory := newReplaySelfHealFactory(nil)
	hook := factory(
		"run-wiring", "skill@example.com", "1.0.0", client,
		&browsernode.SessionHandle{Id: "session-1"},
		&browsernode.PageRef{Id: "page-1"},
	)
	if hook == nil {
		t.Fatal("self-heal factory 返回 nil hook")
	}
	if _, ok := hook.(*selfheal.Hook); !ok {
		t.Fatalf("hook 类型 = %T, want *selfheal.Hook", hook)
	}
}
