package transport

import (
	"context"
	"io"
	"log/slog"
	"testing"

	"github.com/WW-AI-Lab/Agent-RPA/internal/daemon"
	"github.com/WW-AI-Lab/Agent-RPA/internal/transport/core"
)

func discardLogger() *slog.Logger {
	return slog.New(slog.NewTextHandler(io.Discard, nil))
}

// TestComponentImplementsContract 断言 Service 满足 daemon.Component 且组件名为 transport
// （tasks.md 1.2：接入 transport 装配位）。
func TestComponentImplementsContract(t *testing.T) {
	var _ daemon.Component = New(core.DefaultRuntimeConfig(), discardLogger())
	if got := New(core.DefaultRuntimeConfig(), discardLogger()).Name(); got != "transport" {
		t.Fatalf("Name() = %q, want transport", got)
	}
}

// TestComponentStartStopEmptyPool 断言无驱动装配时组件以空池启停：Start 初始化空池、
// Stop Drain 空池返回无残留（tasks.md 1.2 完成标准 + 6.7 回滚形态）。
func TestComponentStartStopEmptyPool(t *testing.T) {
	s := New(core.DefaultRuntimeConfig(), discardLogger())
	ctx := context.Background()
	if err := s.Start(ctx); err != nil {
		t.Fatalf("Start = %v, want nil", err)
	}
	if s.pool == nil {
		t.Fatal("Start 后 pool 应已初始化（空池）")
	}
	if err := s.Stop(ctx); err != nil {
		t.Fatalf("Stop = %v, want nil", err)
	}
}

// TestComponentStopBeforeStart 断言未 Start 直接 Stop 是无害空转（daemon 装配失败
// 回滚路径可能在 Start 前触发 Stop）。
func TestComponentStopBeforeStart(t *testing.T) {
	s := New(core.DefaultRuntimeConfig(), discardLogger())
	if err := s.Stop(context.Background()); err != nil {
		t.Fatalf("Stop（未 Start）= %v, want nil", err)
	}
}
