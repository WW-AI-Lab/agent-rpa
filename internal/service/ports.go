// ports.go 冻结服务化装配的依赖注入接口面（tasks 1.1/1.2 共享 gate）：
// 节点注册表 / 形状一致准入门 / 故障转移入口 / 机密解引用。三个切面切片
// （传输 A / 多节点 B / 存储 C）只依赖本文件与既有接口，互不依赖。
//
// 后端抽象接缝清单（tasks 1.2，不新建并行接口，design D2/D4/D5）：
//   - 承载切换点：internal/transport 的 DialFunc——控制面 BrowserNode 客户端
//     的 UDS dialer 与 mTLS+TCP dialer 实现同一签名，上层不感知承载（I-1）。
//   - 控制面存储切换点：registry.Registry（internal/registry/registry.go）与
//     locator.Store（internal/locator/store.go）两个既有 Go 接口——Postgres
//     后端在接口之下新增实现，schema 逐字复用 SQLite 版本（D4）。
//   - artifacts 切换点：sensing.ArtifactStore（internal/sensing/sensing.go）
//     既有接口——对象存储后端在接口之下新增实现，
//     artifact://run_<id>/step<N>.png URI 契约逐字不变（D5）。
package service

import (
	"context"
	"time"

	"github.com/WW-AI-Lab/Agent-RPA/internal/transport/core"
)

// NodeID 唯一标识一台执行节点。
type NodeID string

// NodeStatus 是控制面视角的节点状态。
type NodeStatus string

const (
	// NodeAlive：已通过准入门且心跳存活，可调度。
	NodeAlive NodeStatus = "alive"
	// NodeLost：心跳超时失联，已移出可调度集合。
	NodeLost NodeStatus = "lost"
)

// NodeInfo 是节点注册/健康状态的可查询快照（供观测/审计）。
type NodeInfo struct {
	ID   NodeID
	Addr string // mTLS+TCP 承载地址（host:port）
	// Report 是准入时的形状一致性自检报告快照（守 I-3/R7）。
	Report        core.CoherenceReport
	Status        NodeStatus
	RegisteredAt  time.Time
	LastHeartbeat time.Time
}

// NodeRegistry 是节点注册表契约（切片 B 实现，spec「多执行节点注册、健康
// 心跳与故障转移」）：注册须先过形状一致性准入门（AdmissionGate），
// usable=false 的节点 MUST 被拒绝、不进入可调度集合。
type NodeRegistry interface {
	// Register 把节点纳入集群：先经准入门判定形状一致性，拒绝时返回
	// *AdmissionError；通过后纳入可调度集合。重复注册同 ID 刷新其信息。
	Register(ctx context.Context, id NodeID, addr string, report core.CoherenceReport) error
	// Heartbeat 记录一次节点心跳；未注册节点返回 ErrNodeNotFound。
	Heartbeat(ctx context.Context, id NodeID) error
	// Nodes 返回全部已注册节点的状态快照（含失联节点，供观测/审计）。
	Nodes(ctx context.Context) []NodeInfo
	// Schedulable 返回可调度节点集合（已准入且心跳存活）。
	Schedulable(ctx context.Context) []NodeInfo
	// ExpireStale 把心跳超过 timeout 的节点移出可调度集合并返回本次
	// 新失联的节点（心跳巡检消费；幂等，已失联节点不重复返回）。
	ExpireStale(ctx context.Context, timeout time.Duration) ([]NodeInfo, error)
}

// AdmissionGate 是形状一致性节点准入门契约（守 I-3/R7，design D7）：
// 复用 stealth-selfcheck 的 CoherenceReport 判定，usable=false（webdriver/
// headless 痕迹、指纹面不自洽）一律拒绝，门禁不因容量紧张放宽。
type AdmissionGate interface {
	// Admit 判定节点自检报告是否形状一致；拒绝时返回 *AdmissionError。
	Admit(ctx context.Context, id NodeID, report core.CoherenceReport) error
}

// NodeLostHandler 是节点失联的故障转移入口（切片 B 实现，design D9）：
// 未完成 Run 重调度到其它形状一致节点或按幂等边界安全收尾。
type NodeLostHandler interface {
	NodeLost(ctx context.Context, node NodeInfo)
}

// SecretResolver 是机密解引用接缝（守 I-5，design D8）：把 %vault:...%
// 占位解为明文、明文仅驻进程内存。vault.Broker 结构性满足本接口；
// service 包自带定义以避免依赖 interpreter 的接口宿主。
type SecretResolver interface {
	Resolve(ctx context.Context, ref string) (string, error)
}
