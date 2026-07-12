package batch

import (
	"context"
	"testing"
)

// TestRollbackShellComponent 锁定 Migration Plan 的回滚接缝：daemon 可把
// 真实 WithRuntime 装配还原为无 runtime 的组件外壳，Component 契约与名称
// 不变，既有 batch 表/导出文件不被删除或修改。
func TestRollbackShellComponent(t *testing.T) {
	svc := New()
	if svc.Name() != "batch" {
		t.Fatalf("Name=%q want batch", svc.Name())
	}
	if err := svc.Start(context.Background()); err != nil {
		t.Fatalf("rollback shell Start: %v", err)
	}
	if err := svc.Stop(context.Background()); err != nil {
		t.Fatalf("rollback shell Stop: %v", err)
	}
}

func TestPartiallyConfiguredRuntimeFailsFast(t *testing.T) {
	svc := New(WithRuntime(nil, nil, nil, nil, nil), WithAlert(func(string, error) {}))
	// 全 nil 等价无 runtime shell；该形态用于回滚。半装配则必须失败。
	if err := svc.Start(context.Background()); err != nil {
		t.Fatalf("all-nil rollback shell: %v", err)
	}
	svc = New(func(s *Service) { s.store = &componentStoreStub{} })
	if err := svc.Start(context.Background()); err == nil {
		t.Fatal("partially configured runtime should fail")
	}
}

type componentStoreStub struct{ Store }
