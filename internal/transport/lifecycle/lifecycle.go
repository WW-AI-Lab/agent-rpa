// Package lifecycle 实现 browser-lifecycle 切片：单会话生命周期状态机的驱动方
// （启动、Warming 一致性自检门、崩溃恢复、空闲回收）。它是 core.Launcher 与
// core.Session 的具体实现，只经 core.BrowserNode 接口与浏览器交互（守 I-1），
// 不 import 任何具体驱动库；驱动替换只需换 BrowserNode 适配层，本包零改动。
//
// 状态转移一律经 core.Machine 驱动：合法/非法判定与 session_id/from/to/reason
// 结构化日志集中在 core.Machine.To 单点，本包不另造转移日志（避免同源漂移）。
//
// I-3：进入 Ready 的唯一关口是 Warming 自检门（SelfCheck 报告须指纹自洽 + 地理
// 一致）；崩溃恢复重建后必须再次经此门校验，不设跳过自检的快路径。
// I-5：机密只经 %vault:...% 占位与不透明引用流转；本包不把凭据/检查点明文写入
// 状态引用或日志（reason 用静态标识串，proxy 凭据引用不入日志）。
package lifecycle

import (
	"context"
	"fmt"
	"log/slog"
	"strings"
	"sync/atomic"

	"github.com/WW-AI-Lab/Agent-RPA/internal/transport/core"
)

// Manager 是 browser-lifecycle 的冷启动入口（实现 core.Launcher）。它持有共享的
// BrowserNode 契约句柄与运行时配置，为每次 Launch 构造一个独立的会话状态机。
type Manager struct {
	node   core.BrowserNode
	cfg    core.RuntimeConfig
	logger *slog.Logger

	// launchSeq 仅用于"LaunchSession 尚未分配句柄即失败"的临时 session_id（见 Launch）；
	// 成功路径的 session_id 一律用驱动分配的 SessionHandle.ID。
	launchSeq atomic.Int64
}

var _ core.Launcher = (*Manager)(nil)

// New 创建生命周期管理器。logger 为 nil 时用 slog.Default；不在此处附加 component
// 属性，交由 core.NewMachine 统一附加，避免结构化日志出现重复的 component 键。
func New(node core.BrowserNode, cfg core.RuntimeConfig, logger *slog.Logger) *Manager {
	if logger == nil {
		logger = slog.Default()
	}
	return &Manager{node: node, cfg: cfg, logger: logger}
}

// Launch 执行 Idle→Launching→Warming(自检门)→Ready，返回处于 Ready 的会话。
// 会话与其全部转移日志以驱动分配的 SessionHandle.ID 为 session_id：该 ID 由
// LaunchSession 返回，故状态机在句柄可知后创建，Launching 转移随之记录（"Launching"
// 语义即"正在起进程"，此顺序不改变状态合法性）。
//
// 失败语义：
//   - LaunchSession 失败：无句柄，走 Launching→Warming→LaunchFailed→Idle 清理并返回原始错误
//     （LaunchFailed 在转移表中仅从 Warming 出，故必经 Warming）。
//   - 自检拒启：Warming→LaunchFailed，CloseSession 释放进程后 LaunchFailed→Idle 清理，
//     返回 *core.LaunchError（携带 RejectReason 供池换身份/出口重试）。
func (m *Manager) Launch(ctx context.Context, id core.Identity, tier core.Tier, proxy *core.ProxySpec) (core.Session, error) {
	handle, launchErr := m.node.LaunchSession(ctx, id.Spec, tier, proxy)

	sid := handle.ID
	if sid == "" {
		// LaunchSession 未分配句柄（失败），用临时 ID 仅为记录失败路径的转移日志；
		// 该会话不对外返回，临时 ID 不会成为任何存活会话的对外 ID。
		sid = fmt.Sprintf("pending-launch-%d", m.launchSeq.Add(1))
	}

	machine := core.NewMachine(sid, m.logger)
	if err := machine.To(core.StateLaunching, "session_requested"); err != nil {
		return nil, err
	}

	if launchErr != nil {
		// 无存活句柄，无需 CloseSession；经 Warming 抵达 LaunchFailed 后清理回 Idle。
		_ = machine.To(core.StateWarming, "launch_attempt")
		_ = machine.To(core.StateLaunchFailed, "launch_error")
		_ = machine.To(core.StateIdle, "launch_failed_cleanup")
		return nil, fmt.Errorf("启动会话失败: %w", launchErr)
	}

	s := &session{
		machine:  machine,
		node:     m.node,
		cfg:      m.cfg,
		handle:   handle,
		identity: id,
		tier:     tier,
		proxy:    proxy,
	}

	if err := machine.To(core.StateWarming, "process_up"); err != nil {
		return nil, err
	}
	if err := s.warmingGate(ctx); err != nil {
		return nil, err
	}
	return s, nil
}

// warmingGate 是进入 Ready 的唯一关口（I-3）：调用 SelfCheck 取一致性报告，
// 通过则 Warming→Ready；不通过则 Warming→LaunchFailed，关闭底层进程并清理回 Idle，
// 返回结构化拒启错误。调用前状态须已处于 Warming。
func (s *session) warmingGate(ctx context.Context) error {
	report, err := s.node.SelfCheck(ctx, s.currentHandle())
	if err != nil {
		// 无法完成自检即无法确认自洽，按拒启处理，绝不带疑进入 Ready。
		s.failLaunch(ctx, "selfcheck_error")
		return fmt.Errorf("Warming 自检失败: %w", err)
	}
	if reject := evaluateReport(report); reject != nil {
		s.failLaunch(ctx, string(reject.Reason))
		return reject
	}
	return s.machine.To(core.StateReady, "coherence_ok")
}

// failLaunch 执行 Warming→LaunchFailed→(CloseSession)→Idle 的拒启清理，
// 保证被拒会话不残留存活进程/句柄（守无泄漏）。清理转移与关闭为 best-effort：
// 即便个别步骤失败也不改变"向调用方返回拒启原因"这一主结果。
func (s *session) failLaunch(ctx context.Context, reason string) {
	_ = s.machine.To(core.StateLaunchFailed, reason)
	if h := s.currentHandle(); h.ID != "" {
		_ = s.node.CloseSession(ctx, h)
		s.setHandle(core.SessionHandle{})
	}
	_ = s.machine.To(core.StateIdle, "launch_failed_cleanup")
}

// evaluateReport 是自检门的纯判定逻辑（I-3）：指纹面不自洽（!Coherent 或检出
// webdriver/headless 痕迹）判 CoherenceFail；自洽但地理不一致判 GeoMismatch；
// 全部通过返回 nil。返回 nil *LaunchError 表示放行。
func evaluateReport(r core.CoherenceReport) *core.LaunchError {
	if !r.Coherent || r.WebdriverTrace || r.HeadlessTrace {
		return &core.LaunchError{Reason: core.RejectCoherenceFail, Detail: joinNotes(r.Notes)}
	}
	if !r.GeoConsistent {
		return &core.LaunchError{Reason: core.RejectGeoMismatch, Detail: joinNotes(r.Notes)}
	}
	return nil
}

// joinNotes 拼接自检诊断备注作为拒启 Detail。Notes 是驱动侧一致性诊断（非机密），
// 机密一律经 %vault:...% 占位不会出现在此（I-5）。
func joinNotes(notes []string) string {
	return strings.Join(notes, "; ")
}
