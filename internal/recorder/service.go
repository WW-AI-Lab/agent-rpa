// service.go 提供探索 Run 级的录制上下文索引：每个 Run 一条隔离的 Trace
// （design：多探索 Run 可并发，录制上下文隔离；轨迹由 Recorder 拥有）。
package recorder

import (
	"fmt"
	"sync"
)

// Store 按 run_id 索引录制轨迹。放弃/完成的 Run 轨迹保留在内存供审计查询；
// 持久化归档属后续 observability/governance 变更，不在本切片。
type Store struct {
	mu     sync.Mutex
	traces map[string]*Trace
}

// NewStore 创建空索引。
func NewStore() *Store {
	return &Store{traces: make(map[string]*Trace)}
}

// Create 为一个探索 Run 激活录制上下文；run_id 重复视为装配错误。
func (s *Store) Create(meta TraceMeta) (*Trace, error) {
	if meta.RunID == "" {
		return nil, fmt.Errorf("recorder: 录制上下文缺少 run_id")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, exists := s.traces[meta.RunID]; exists {
		return nil, fmt.Errorf("recorder: run %q 的录制上下文已存在", meta.RunID)
	}
	t := NewTrace(meta)
	s.traces[meta.RunID] = t
	return t, nil
}

// Get 返回指定 Run 的录制轨迹。
func (s *Store) Get(runID string) (*Trace, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	t, ok := s.traces[runID]
	return t, ok
}
