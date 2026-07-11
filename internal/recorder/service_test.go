// service_test.go 验证 Run→Trace 索引的激活与隔离语义
// （design：多探索 Run 可并发，录制上下文按 run_id 隔离）。
package recorder

import "testing"

func TestStoreCreateAndGet(t *testing.T) {
	s := NewStore()

	tr, err := s.Create(TraceMeta{RunID: "run-1", Site: "example.com", Intent: "搜索商品"})
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	if got := tr.Meta().RunID; got != "run-1" {
		t.Errorf("Meta().RunID = %q, want run-1", got)
	}

	got, ok := s.Get("run-1")
	if !ok || got != tr {
		t.Errorf("Get 未命中已创建的录制上下文: ok=%v", ok)
	}
	if _, ok := s.Get("run-missing"); ok {
		t.Error("Get 对不存在的 run 误报命中")
	}
}

func TestStoreCreateRejections(t *testing.T) {
	s := NewStore()
	if _, err := s.Create(TraceMeta{RunID: ""}); err == nil {
		t.Error("空 run_id 未被拒绝")
	}
	if _, err := s.Create(TraceMeta{RunID: "run-1"}); err != nil {
		t.Fatalf("首次 Create: %v", err)
	}
	// run_id 重复意味着装配错误：两个探索 Run 共用轨迹会破坏上下文隔离。
	if _, err := s.Create(TraceMeta{RunID: "run-1"}); err == nil {
		t.Error("重复 run_id 未被拒绝")
	}
}
