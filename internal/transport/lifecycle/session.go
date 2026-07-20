package lifecycle

import (
	"context"
	"fmt"
	"sync"

	"github.com/WW-AI-Lab/Agent-RPA/internal/transport/core"
)

// session 是 core.Session 的具体实现：持有单会话状态机、驱动契约句柄与恢复所需的
// 身份/档位/代理上下文。转移一律经 machine（core.Machine）串行化，句柄与恢复元数据
// 用会话级 mutex 保护（恢复会替换句柄，与其它读者并发）。
type session struct {
	machine *core.Machine
	node    core.BrowserNode
	cfg     core.RuntimeConfig

	identity core.Identity
	tier     core.Tier
	proxy    *core.ProxySpec

	mu     sync.Mutex
	handle core.SessionHandle

	// 恢复上下文：最近一次 Recover 消费的检查点与"从检查点续跑"的落点。
	// resumedURL/resumedProgress 供测试断言"从 cp 续跑而非从头"（导出方法暴露）。
	checkpoint      core.Checkpoint
	resumedURL      string
	resumedProgress string
}

var _ core.Session = (*session)(nil)

func (s *session) ID() string              { return s.currentHandle().ID }
func (s *session) State() core.State       { return s.machine.State() }
func (s *session) Identity() core.Identity { return s.identity }
func (s *session) Tier() core.Tier         { return s.tier }

// Node 暴露会话底层的 BrowserNode 契约句柄（D1 接缝）：回放消费方经会话池
// 租约取得此句柄借用真实浏览器客户端，不新建旁路连接（守 I-3）。返回的是
// 本会话所辖 BrowserNode（真实驱动时为 client→core 适配器）。
func (s *session) Node() core.BrowserNode { return s.node }

// Handle 返回当前会话句柄（domain 不透明引用）；恢复会替换句柄，故经锁读取。
func (s *session) Handle() core.SessionHandle { return s.currentHandle() }

// Page 从底层 BrowserNode 的可选页面跟踪接缝读取当前页面。生命周期层不执行
// Navigate，故页面状态由完整契约客户端在动作响应处更新；不支持跟踪的 fake/
// 其它驱动返回零值，保持 core.BrowserNode 最小接口不扩张。
func (s *session) Page() core.PageRef {
	tracker, ok := s.node.(interface {
		CurrentPage(core.SessionHandle) core.PageRef
	})
	if !ok {
		return core.PageRef{}
	}
	return tracker.CurrentPage(s.currentHandle())
}

func (s *session) currentHandle() core.SessionHandle {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.handle
}

func (s *session) setHandle(h core.SessionHandle) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.handle = h
}

// MarkBusy 执行 Ready→Busy（动作开始）。
func (s *session) MarkBusy(ctx context.Context) error {
	return s.machine.To(core.StateBusy, "action_started")
}

// Complete 执行 Busy→Ready（动作完成）。
func (s *session) Complete(ctx context.Context) error {
	return s.machine.To(core.StateReady, "action_completed")
}

// Recover 处理 Busy→Recovering：从 checkpoint（持久化 cookies/URL/进度引用）重建会话
// 并**再次经 Warming 自检门**（I-3，恢复不设跳过自检的后门）。最多重试
// cfg.Recovery.MaxRetries 次：任一次重建 + 自检通过即 Recovering→Ready 并从 cp 落点续跑，
// 返回 nil；全部失败则 Recovering→Failed 返回错误。
//
// "从检查点续跑而非从头"：成功时记录 resumedURL=cp.URL、resumedProgress=cp.Progress，
// 由导出方法 ResumedURL/ResumedProgress 暴露，供上层解释器从该落点之后继续。
func (s *session) Recover(ctx context.Context, cp core.Checkpoint) error {
	if err := s.machine.To(core.StateRecovering, "crash_detected"); err != nil {
		return err
	}
	s.mu.Lock()
	s.checkpoint = cp
	s.mu.Unlock()

	var lastErr error
	for attempt := 1; attempt <= s.cfg.Recovery.MaxRetries; attempt++ {
		// 重建前先关掉上一句柄（崩溃残留或上次重建的半成品），避免句柄泄漏。
		s.closeHandle(ctx)

		// 从身份/档位/代理重建进程；持久化 cookies/URL 经该身份的 StateDir 与 cp 引用恢复
		// （由驱动侧消费 cp.State 的不透明引用，本包不解析明文，守 I-5）。
		handle, err := s.node.LaunchSession(ctx, s.identity, s.tier, s.proxy)
		if err != nil {
			lastErr = fmt.Errorf("重建启动失败: %w", err)
			continue
		}
		s.setHandle(handle)

		// 恢复路径的自检门：与冷启动同一判定逻辑，报告不自洽/地理矛盾则本次重试作废。
		report, err := s.node.SelfCheck(ctx, handle)
		if err != nil {
			lastErr = fmt.Errorf("恢复自检失败: %w", err)
			continue
		}
		if reject := evaluateReport(report); reject != nil {
			lastErr = reject
			continue
		}

		s.mu.Lock()
		s.resumedURL = cp.URL
		s.resumedProgress = cp.Progress
		s.mu.Unlock()
		return s.machine.To(core.StateReady, "recovered")
	}

	// 重试超限：关掉残留句柄并判 Failed（reason 为静态标识，不含 cp 明文，守 I-5）。
	s.closeHandle(ctx)
	if err := s.machine.To(core.StateFailed, "recovery_exhausted"); err != nil {
		return err
	}
	return fmt.Errorf("崩溃恢复重试超限（上限 %d）: %w", s.cfg.Recovery.MaxRetries, lastErr)
}

// Reuse 执行 Parked→Ready（暖复用命中）。复用不是全新会话，仍须经自检门复检
// （I-3，Parked 会话可能已被站点失效或地理漂移）：自检在 Parked 内进行，通过才
// Parked→Ready；不通过则丢弃冷启动——关闭进程并 Parked→Idle，返回拒启原因。
func (s *session) Reuse(ctx context.Context) error {
	report, err := s.node.SelfCheck(ctx, s.currentHandle())
	if err != nil {
		s.discardParked(ctx)
		return fmt.Errorf("复用自检失败: %w", err)
	}
	if reject := evaluateReport(report); reject != nil {
		s.discardParked(ctx)
		return reject
	}
	return s.machine.To(core.StateReady, "warm_reuse_hit")
}

// discardParked 在复用复检不过时丢弃该 Parked 会话：关闭进程并 Parked→Idle。
func (s *session) discardParked(ctx context.Context) {
	s.closeHandle(ctx)
	_ = s.machine.To(core.StateIdle, "reuse_recheck_failed")
}

// Drain 执行 Ready→Draining→Parked：Draining 中经 SaveState 持久化会话状态。
// SaveState 返回的是不透明状态引用（StateRef.Path），机密只经该引用/Vault 占位，
// 不明文落盘（I-5）。持久化引用留存供 Close 前观察与 checkpoint 复用。
func (s *session) Drain(ctx context.Context) error {
	if err := s.machine.To(core.StateDraining, "idle_timeout"); err != nil {
		return err
	}
	ref, err := s.node.SaveState(ctx, s.currentHandle())
	if err != nil {
		// 保存失败仍需推进到 Parked（转移表中 Draining 唯一出边是 Parked），
		// 由上层据错误决定是否立即 Close 回收；此处不吞错，回传给调用方。
		_ = s.machine.To(core.StateParked, "save_state_failed")
		return fmt.Errorf("持久化会话状态失败: %w", err)
	}
	s.mu.Lock()
	s.checkpoint.State = ref
	s.mu.Unlock()
	return s.machine.To(core.StateParked, "state_saved")
}

// Close 关闭底层浏览器进程（CloseSession）并把状态归 Idle，释放进程/句柄。
// 合法起点为 Parked/Failed/LaunchFailed（转移表中通向 Idle 的三条边）；据当前
// 状态选择对应 reason。关闭进程与状态转移串行在会话单点，避免与回收竞态泄漏。
func (s *session) Close(ctx context.Context) error {
	s.closeHandle(ctx)

	from := s.machine.State()
	switch from {
	case core.StateParked, core.StateFailed, core.StateLaunchFailed:
		return s.machine.To(core.StateIdle, "closed")
	case core.StateIdle:
		// 已在 Idle（例如恢复超限已清理），关闭进程幂等即可，无需再转移。
		return nil
	default:
		return fmt.Errorf("Close 非法起点状态 %s：仅 Parked/Failed/LaunchFailed 可关闭", from)
	}
}

// closeHandle 关闭当前句柄（若存在）并清空，best-effort：关闭失败不阻断上层流程，
// 但会释放本地句柄引用。幂等：无句柄时空操作。
func (s *session) closeHandle(ctx context.Context) {
	h := s.currentHandle()
	if h.ID == "" {
		return
	}
	_ = s.node.CloseSession(ctx, h)
	s.setHandle(core.SessionHandle{})
}

// ---- 供测试断言的导出观察点（不改变对外 core.Session 契约）----

// ResumedURL 返回最近一次成功恢复的续跑落点 URL（== 消费的 Checkpoint.URL），
// 用于断言"从检查点续跑而非从头"。
func (s *session) ResumedURL() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.resumedURL
}

// ResumedProgress 返回最近一次成功恢复的续跑进度引用（== Checkpoint.Progress）。
func (s *session) ResumedProgress() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.resumedProgress
}

// Checkpoint 返回会话当前保存的检查点（含 Drain 后写入的持久化状态引用）。
func (s *session) Checkpoint() core.Checkpoint {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.checkpoint
}
