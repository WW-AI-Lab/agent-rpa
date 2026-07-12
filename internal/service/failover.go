// failover.go 实现节点选择层与失联故障转移（tasks 3.3，spec service-mode
// 「多执行节点注册、健康心跳与故障转移」故障转移 scenario、design D9）。
//
// 分层取舍（D9）：session-pool 的会话调度契约是每宿主语义（暖复用/LRU+TTL/
// 按域护栏/代理），本文件的节点选择是其上一层——控制面先选一台形状一致
// 且心跳存活的节点，再把 Run 委派给该节点本地的 session-pool。委派以
// NodeSessionDelegate 接口建模而非 import internal/transport/pool：既守
// session-pool 契约零改动，也让真实跨节点委派随节点运行时落地时只换实现。
//
// 幂等边界（design Risks「网络分区/节点失联」、orchestrator spec「崩溃恢复
// 续跑」）：重调度只对 resumable 的 Run 安全——即其副作用受 Work Queue
// 业务键幂等 + 步进度检查点保护、换节点续跑不会重复已完成的副作用步；
// 不可幂等步在途的 Run 保守收尾为失败升级人工，绝不盲目重放，也绝不
// 静默丢失（每个受影响 Run 要么被重调度、要么经 SafeFinisher 显式收尾）。
package service

import (
	"context"
	"fmt"
	"log/slog"
	"sort"
	"sync"
)

// NodeLoad 报告某节点当前在途 Run 数，供节点选择做负载感知。
// FailoverCoordinator.InFlight 结构性满足本接口。
type NodeLoad interface {
	InFlight(id NodeID) int
}

// NodeSessionDelegate 是"控制面→节点本地 session-pool"的委派接缝（D9）：
// 控制面选定节点后，把 Run 交给该节点本地的会话调度执行。本切片只定义
// 接缝并在 FailoverCoordinator 中消费；经 mTLS+TCP 承载的真实跨节点委派
// 随节点运行时（传输切片）落地。
type NodeSessionDelegate interface {
	Delegate(ctx context.Context, node NodeInfo, runID string) error
}

// SafeFinisher 是未完成 Run 的安全收尾接缝：把无法重调度的 Run 标记为
// 失败并升级人工（orchestrator「不可恢复 Run 安全收尾」语义），不重复
// 副作用、不留幽灵运行态。
type SafeFinisher interface {
	FinishSafely(ctx context.Context, runID, reason string)
}

// NodeSelector 从可调度集合中确定性选择一台节点。
//
// 策略：最少在途 Run 数优先、同负载按 NodeID 字典序破平。选最少负载而非
// 轮询/随机，是因为故障转移会把失联节点的 Run 成批转移——负载感知让转移
// 目标自然摊开而不是全部压到同一节点；两级排序均为全序，给定同一注册表
// 快照与负载状态选择结果唯一，测试与审计可复现（不引入随机性）。
type NodeSelector struct {
	registry NodeRegistry
	load     NodeLoad
}

// NewNodeSelector 构造节点选择器。load 为 nil 时视为零负载（退化为
// NodeID 字典序，仍是确定性全序）。
func NewNodeSelector(registry NodeRegistry, load NodeLoad) *NodeSelector {
	if registry == nil {
		panic("service: NodeSelector 必须注入 NodeRegistry")
	}
	return &NodeSelector{registry: registry, load: load}
}

// SelectNode 返回选中的节点；无形状一致且存活的候选时返回 ErrNoEligibleNode。
// 候选只来自 NodeRegistry.Schedulable——已准入且心跳存活；准入门在注册表
// 的接入路径上强制（I-3/R7），选择层不重复判定也无法绕过。
func (s *NodeSelector) SelectNode(ctx context.Context) (NodeInfo, error) {
	candidates := s.registry.Schedulable(ctx)
	if len(candidates) == 0 {
		return NodeInfo{}, ErrNoEligibleNode
	}
	// 本地排序不依赖注册表实现的返回序，确定性由选择层自己保证。
	sortNodeInfos(candidates)
	best := candidates[0]
	bestLoad := s.inFlight(best.ID)
	for _, c := range candidates[1:] {
		if l := s.inFlight(c.ID); l < bestLoad {
			best, bestLoad = c, l
		}
	}
	return best, nil
}

func (s *NodeSelector) inFlight(id NodeID) int {
	if s.load == nil {
		return 0
	}
	return s.load.InFlight(id)
}

// failoverAssignment 是 Run 的节点归属与幂等边界标记。
type failoverAssignment struct {
	runID     string
	node      NodeID
	resumable bool
}

// FailoverCoordinator 实现 NodeLostHandler：跟踪 Run→节点归属，节点失联时
// 把其上未完成 Run 按幂等边界分流——resumable 的重调度到其它形状一致节点，
// 不可 resumable 的（以及无节点可去的）经 SafeFinisher 安全收尾。
//
// 归属跟踪放在控制面进程内（与节点注册表同属运行态）：控制面重启场景由
// orchestrator 的崩溃恢复检查点覆盖（run-model spec），本协调器只负责
// "控制面存活、节点失联"这一维度的故障转移。
type FailoverCoordinator struct {
	selector *NodeSelector
	delegate NodeSessionDelegate
	finisher SafeFinisher
	logger   *slog.Logger

	mu   sync.Mutex
	runs map[string]*failoverAssignment
}

var _ NodeLostHandler = (*FailoverCoordinator)(nil)
var _ NodeLoad = (*FailoverCoordinator)(nil)

// NewFailoverCoordinator 构造故障转移协调器。三个依赖均必填：缺 delegate
// 无法重调度、缺 finisher 会让 Run 静默丢失，都属装配错误宁可尽早 panic。
// 选择器由协调器自建并以自身为负载源——在途 Run 归属本就记在这里，
// 负载感知与归属跟踪共用同一份状态，不另设平行计数。logger 为 nil 时
// 用 slog.Default()。
func NewFailoverCoordinator(registry NodeRegistry, delegate NodeSessionDelegate, finisher SafeFinisher, logger *slog.Logger) *FailoverCoordinator {
	if delegate == nil || finisher == nil {
		panic("service: FailoverCoordinator 必须注入 NodeSessionDelegate 与 SafeFinisher")
	}
	if logger == nil {
		logger = slog.Default()
	}
	c := &FailoverCoordinator{
		delegate: delegate,
		finisher: finisher,
		logger:   logger.With("component", "service.failover"),
		runs:     make(map[string]*failoverAssignment),
	}
	c.selector = NewNodeSelector(registry, c)
	return c
}

// Selector 返回负载感知的节点选择器，供控制面派发新 Run 时选节点
// （选定后 Assign 记录归属，负载计数随之更新）。
func (c *FailoverCoordinator) Selector() *NodeSelector { return c.selector }

// Assign 记录一个 Run 派发到某节点。resumable 表达该 Run 当前的幂等边界：
// true = 其副作用受业务键幂等 + 检查点保护、可安全换节点续跑；false =
// 存在不可幂等的在途步，失联时只能保守收尾。同 runID 重复 Assign 刷新
// 归属（Run 在执行过程中跨过幂等边界时，调用方据此更新标记）。
func (c *FailoverCoordinator) Assign(runID string, nodeID NodeID, resumable bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.runs[runID] = &failoverAssignment{runID: runID, node: nodeID, resumable: resumable}
}

// Complete 移除一个已到终态的 Run 的归属跟踪。对未跟踪的 runID 为无害
// 空操作（故障转移收尾与正常完成可能竞争同一 Run）。
func (c *FailoverCoordinator) Complete(runID string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	delete(c.runs, runID)
}

// InFlight 返回某节点当前在途 Run 数（NodeLoad 实现，供节点选择）。
func (c *FailoverCoordinator) InFlight(id NodeID) int {
	c.mu.Lock()
	defer c.mu.Unlock()
	n := 0
	for _, a := range c.runs {
		if a.node == id {
			n++
		}
	}
	return n
}

// NodeLost 处理节点失联（NodeLostHandler 实现）。调用方（组件心跳巡检）
// 保证此时该节点已被 ExpireStale 移出可调度集合，因此后续 SelectNode
// 不会再选中它。受影响 Run 先整体摘出归属表：它们已不在任何节点上在途，
// 不应再计入负载；重调度成功者重新记归属，收尾者就此离表——这也保证
// 对同一失联事件重入 NodeLost 时不会重复收尾（FinishSafely 恰好一次）。
func (c *FailoverCoordinator) NodeLost(ctx context.Context, node NodeInfo) {
	affected := c.takeRunsOn(node.ID)
	if len(affected) == 0 {
		return
	}
	c.logger.Warn("node lost, failing over its in-flight runs",
		"node", node.ID, "runs", len(affected))
	for _, run := range affected {
		if !run.resumable {
			c.finish(ctx, run.runID, fmt.Sprintf(
				"节点 %s 失联且 Run 存在不可幂等在途步，保守收尾升级人工（不重复副作用）", node.ID))
			continue
		}
		target, err := c.selector.SelectNode(ctx)
		if err != nil {
			// 无形状一致节点可去时同样显式收尾：宁可失败升级人工，
			// 不静默丢失、不放宽准入门找"凑合"节点（R7）。
			c.finish(ctx, run.runID, fmt.Sprintf(
				"节点 %s 失联且无其它形状一致节点可重调度: %v", node.ID, err))
			continue
		}
		if err := c.delegate.Delegate(ctx, target, run.runID); err != nil {
			c.finish(ctx, run.runID, fmt.Sprintf(
				"节点 %s 失联，重调度到节点 %s 失败: %v", node.ID, target.ID, err))
			continue
		}
		c.Assign(run.runID, target.ID, run.resumable)
		c.logger.Info("run rescheduled after node loss",
			"run", run.runID, "from", node.ID, "to", target.ID)
	}
}

// takeRunsOn 摘出并返回归属于 id 的全部 Run，按 runID 排序保证处理序
// 确定（重调度目标的负载演化因此可复现）。
func (c *FailoverCoordinator) takeRunsOn(id NodeID) []failoverAssignment {
	c.mu.Lock()
	defer c.mu.Unlock()
	var out []failoverAssignment
	for runID, a := range c.runs {
		if a.node == id {
			out = append(out, *a)
			delete(c.runs, runID)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].runID < out[j].runID })
	return out
}

func (c *FailoverCoordinator) finish(ctx context.Context, runID, reason string) {
	c.finisher.FinishSafely(ctx, runID, reason)
	c.logger.Warn("run safely finished after node loss", "run", runID, "reason", reason)
}
