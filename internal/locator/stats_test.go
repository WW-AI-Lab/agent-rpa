package locator

import "testing"

// TestWindowEviction 覆盖 spec「滑动窗口淘汰旧样本」scenario：
// 超容量时最旧样本被淘汰，命中率仅由窗口内样本计算。
func TestWindowEviction(t *testing.T) {
	w := &Window{}
	// 先灌满 WindowSize 个 hit。
	for i := 0; i < WindowSize; i++ {
		w.Push(true)
	}
	if s := w.Snapshot(); s.Hits != WindowSize || s.Attempts != WindowSize {
		t.Fatalf("灌满后 Snapshot = %+v, want {%d %d}", s, WindowSize, WindowSize)
	}
	// 再压入 5 个 miss：总量保持 WindowSize，最旧 5 个 hit 被淘汰。
	for i := 0; i < 5; i++ {
		w.Push(false)
	}
	s := w.Snapshot()
	if s.Attempts != WindowSize {
		t.Errorf("Attempts = %d, want 容量上限 %d", s.Attempts, WindowSize)
	}
	if s.Hits != WindowSize-5 {
		t.Errorf("Hits = %d, want 淘汰最旧 5 个 hit 后的 %d", s.Hits, WindowSize-5)
	}
}

// TestWindowEncodeDecodeRoundtrip 守护窗口编码往返：存储层持久化依赖此单源语义。
func TestWindowEncodeDecodeRoundtrip(t *testing.T) {
	w := &Window{}
	pattern := []bool{true, false, true, true, false}
	for _, hit := range pattern {
		w.Push(hit)
	}
	enc := EncodeWindow(w)
	if enc != "10110" {
		t.Errorf("EncodeWindow = %q, want %q", enc, "10110")
	}
	back := DecodeWindow(enc)
	if got, want := back.Snapshot(), w.Snapshot(); got != want {
		t.Errorf("往返 Snapshot = %+v, want %+v", got, want)
	}
}

// TestDecodeWindowOverlong 守护超长编码只保留最新 WindowSize 个样本（坏数据退化不放大）。
func TestDecodeWindowOverlong(t *testing.T) {
	long := make([]byte, WindowSize+7)
	for i := range long {
		long[i] = '0'
	}
	// 最新 3 个是 hit。
	for i := len(long) - 3; i < len(long); i++ {
		long[i] = '1'
	}
	s := DecodeWindow(string(long)).Snapshot()
	if s.Attempts != WindowSize {
		t.Errorf("Attempts = %d, want %d", s.Attempts, WindowSize)
	}
	if s.Hits != 3 {
		t.Errorf("Hits = %d, want 3（最新样本保留）", s.Hits)
	}
}
