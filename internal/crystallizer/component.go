// Package crystallizer 负责把探索录制轨迹经确定性四步流水线（去噪→参数化→
// 定位器生成→断言固化）结晶为符合 skill-package schema 的 draft 技能包。
package crystallizer

import (
	"context"

	"github.com/WW-AI-Lab/Agent-RPA/internal/daemon"
)

// Service 是 crystallizer 组件：生命周期外壳复用 bootstrap 骨架，运行态只有
// 无状态流水线实例（对单条轨迹是纯函数式处理，无需 Start/Stop 语义）。
type Service struct {
	pipeline *Pipeline
}

var _ daemon.Component = (*Service)(nil)

// NewComponent 创建 crystallizer 组件实例，流水线走确定性默认路径（I-6：
// 无认知驱动亦可结晶）。认知辅助（AssistFunc）的装配待 cognition Router
// 在 daemon 侧成型（M5 agent-driver-adapters）后经 Options 注入。
// 注：原名 New 让位给流水线入口 New(Options)（explore-record-crystallize
// 任务 4.1 冻结签名）。
func NewComponent() *Service { return &Service{pipeline: New(Options{})} }

// Pipeline 暴露流水线实例，供 orchestrator 探索侧装配（cmd/praxisd 组装点）。
func (s *Service) Pipeline() *Pipeline { return s.pipeline }

func (s *Service) Name() string { return "crystallizer" }

func (s *Service) Start(ctx context.Context) error { return nil }

func (s *Service) Stop(ctx context.Context) error { return nil }
