// node_registry.go 实现 NodeRegistry 的进程内参考实现（tasks 3.1，spec
// service-mode「多执行节点注册、健康心跳与故障转移」）。
//
// 为什么是内存实现：节点注册/健康是控制面运行态而非领域数据（design
// 「数据/状态所有权」）——控制面重启后节点经重新注册即收敛，持久化只会
// 引入过期状态的对账负担；服务化的持久化边界留给存储切片的领域数据。
//
// 为什么时钟可注入：心跳超时判定是纯时间函数，注入 now 使超时/恢复路径
// 在测试里可确定性推进（不 sleep、不 flake），生产装配传 nil 用系统时钟。
package service

import (
	"context"
	"sort"
	"sync"
	"time"

	"github.com/WW-AI-Lab/Agent-RPA/internal/transport/core"
)

// MemoryNodeRegistry 是节点注册表的互斥锁保护内存实现。全部进入可调度
// 集合的路径（注册、失联恢复）都必须经 AdmissionGate——这是 I-3/R7 的
// 结构性守法点：不存在任何绕过准入门把节点标为 Alive 的代码路径。
type MemoryNodeRegistry struct {
	gate AdmissionGate
	now  func() time.Time

	mu    sync.Mutex
	nodes map[NodeID]*NodeInfo
}

var _ NodeRegistry = (*MemoryNodeRegistry)(nil)

// NewMemoryNodeRegistry 构造节点注册表。gate 必须非 nil：无准入门的注册表
// 等于把 R7 门禁整体旁路，这属于装配错误，宁可启动期 panic 也不带病运行。
// now 为 nil 时使用系统时钟。
func NewMemoryNodeRegistry(gate AdmissionGate, now func() time.Time) *MemoryNodeRegistry {
	if gate == nil {
		panic("service: MemoryNodeRegistry 必须注入 AdmissionGate——无准入门的注册即违反 I-3/R7")
	}
	if now == nil {
		now = time.Now
	}
	return &MemoryNodeRegistry{
		gate:  gate,
		now:   now,
		nodes: make(map[NodeID]*NodeInfo),
	}
}

// Register 先过准入门再入表：被拒节点不留任何痕迹（不入表、不入可调度
// 集合），拒绝原因以 *AdmissionError 上抛供观测/审计。同 ID 重复注册视为
// 一次全新接入——信息整体刷新且重新过准入门（节点可能在两次注册之间被
// 重装为非形状一致形态，不能沿用旧判定）。
func (r *MemoryNodeRegistry) Register(ctx context.Context, id NodeID, addr string, report core.CoherenceReport) error {
	if err := r.gate.Admit(ctx, id, report); err != nil {
		return err
	}
	now := r.now()
	r.mu.Lock()
	defer r.mu.Unlock()
	r.nodes[id] = &NodeInfo{
		ID:            id,
		Addr:          addr,
		Report:        nodeCloneReport(report),
		Status:        NodeAlive,
		RegisteredAt:  now,
		LastHeartbeat: now,
	}
	return nil
}

// Heartbeat 刷新节点存活。失联（NodeLost）节点恢复心跳时重新过准入门后
// 才转回 Alive：恢复进可调度集合与首次注册同属"接入"，必须走同一道门
// （守 I-3/R7 单一准入路径）；判定用注册时的报告快照——节点侧没有新自检
// 报告在手，形状变化的场景由节点重新注册（携新报告）覆盖。
func (r *MemoryNodeRegistry) Heartbeat(ctx context.Context, id NodeID) error {
	r.mu.Lock()
	info, ok := r.nodes[id]
	if !ok {
		r.mu.Unlock()
		return ErrNodeNotFound
	}
	if info.Status == NodeAlive {
		info.LastHeartbeat = r.now()
		r.mu.Unlock()
		return nil
	}
	report := nodeCloneReport(info.Report)
	r.mu.Unlock()

	// 准入判定在锁外执行：gate 是外部注入实现，不在持锁时调用以免其
	// 实现（如未来带 IO 的门禁）阻塞注册表全部操作。
	if err := r.gate.Admit(ctx, id, report); err != nil {
		return err
	}

	r.mu.Lock()
	defer r.mu.Unlock()
	info, ok = r.nodes[id]
	if !ok {
		return ErrNodeNotFound
	}
	info.Status = NodeAlive
	info.LastHeartbeat = r.now()
	return nil
}

// Nodes 返回全部节点（含失联）的快照，供观测/审计。
func (r *MemoryNodeRegistry) Nodes(ctx context.Context) []NodeInfo {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.snapshotLocked(func(*NodeInfo) bool { return true })
}

// Schedulable 只返回已准入且心跳存活（Alive）的节点快照。
func (r *MemoryNodeRegistry) Schedulable(ctx context.Context) []NodeInfo {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.snapshotLocked(func(n *NodeInfo) bool { return n.Status == NodeAlive })
}

// ExpireStale 把心跳距今超过 timeout 的 Alive 节点转为 NodeLost 并返回
// 本次新失联清单。幂等：已 Lost 的节点不重复出现在返回值里——心跳巡检
// 每个周期都会调用本方法，重复上报会让 NodeLostHandler 对同一节点重复
// 触发故障转移（重复收尾/重复重调度）。
func (r *MemoryNodeRegistry) ExpireStale(ctx context.Context, timeout time.Duration) ([]NodeInfo, error) {
	now := r.now()
	r.mu.Lock()
	defer r.mu.Unlock()
	var lost []NodeInfo
	for _, info := range r.nodes {
		if info.Status != NodeAlive {
			continue
		}
		if now.Sub(info.LastHeartbeat) > timeout {
			info.Status = NodeLost
			lost = append(lost, nodeCopyInfo(info))
		}
	}
	sortNodeInfos(lost)
	return lost, nil
}

// snapshotLocked 构造满足 keep 的节点副本清单，按 NodeID 字典序排列——
// map 遍历序不稳定，排序让快照可复现（观测输出与上层确定性选择都受益）。
// 调用方必须已持有 r.mu。
func (r *MemoryNodeRegistry) snapshotLocked(keep func(*NodeInfo) bool) []NodeInfo {
	out := make([]NodeInfo, 0, len(r.nodes))
	for _, info := range r.nodes {
		if keep(info) {
			out = append(out, nodeCopyInfo(info))
		}
	}
	sortNodeInfos(out)
	return out
}

// nodeCopyInfo 产出 NodeInfo 的值副本并断开 Report.Notes 的底层数组共享：
// 快照语义要求调用方改写返回值不得影响注册表内部状态。
func nodeCopyInfo(info *NodeInfo) NodeInfo {
	c := *info
	c.Report = nodeCloneReport(info.Report)
	return c
}

// nodeCloneReport 深拷贝 CoherenceReport 的切片字段（Notes），其余为值字段。
func nodeCloneReport(r core.CoherenceReport) core.CoherenceReport {
	if len(r.Notes) > 0 {
		r.Notes = append([]string(nil), r.Notes...)
	}
	return r
}

func sortNodeInfos(nodes []NodeInfo) {
	sort.Slice(nodes, func(i, j int) bool { return nodes[i].ID < nodes[j].ID })
}
