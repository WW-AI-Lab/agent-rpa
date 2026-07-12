// Package recorder 负责探索期确定性录制：对每个成功的 act/extract 即时采集
// "做什么"原料（语义动作/定位器候选/断言候选/输入来源/页面指纹/抽取 schema），
// 零时序零轨迹（I-2）。字段白名单见 trace.go / guard.go。
package recorder

import (
	"context"

	"github.com/WW-AI-Lab/Agent-RPA/internal/daemon"
)

// Service 是 recorder 组件（explore-record-crystallize 任务 1.2）：
// 生命周期外壳复用 bootstrap 骨架，运行态只有 Run→Trace 索引。
type Service struct {
	store *Store
}

var _ daemon.Component = (*Service)(nil)

// New 创建 recorder 组件实例。
func New() *Service { return &Service{store: NewStore()} }

// Traces 暴露录制上下文索引，供 orchestrator 探索侧装配（cmd/praxisd 组装点）。
func (s *Service) Traces() *Store { return s.store }

func (s *Service) Name() string { return "recorder" }

func (s *Service) Start(ctx context.Context) error { return nil }

func (s *Service) Stop(ctx context.Context) error { return nil }
