// monitor.go 实现健康告警与审批可见性（tasks 5.3，spec「自愈频发与被拦
// 升档告警」「审批点可见性」）：自愈频率与升档次数的阈值判定、待处理
// ESCALATION 列举与处置审计回查。数据一律来自 runmodel.Store 只读消费
// （design D2：run-model 是数据中枢，本包不建并行事件存储）；升档事件
// 无 runmodel 载体（隐身档位归 M3），经 RecordTierEscalation 进程内采集。
package observability

import (
	"context"
	"fmt"
	"sync"
	"time"

	"github.com/WW-AI-Lab/Agent-RPA/internal/runmodel"
)

// Monitor 监测两类健康异常并提供审批可见性。
type Monitor struct {
	store runmodel.Store
	opts  Options

	// now 可注入以便测试控制滑动窗口；零值用 time.Now。
	now func() time.Time

	mu sync.Mutex
	// tierEvents 按域记录升档时刻（进程内滑动窗口）。升档是低频运维信号，
	// 进程重启丢失窗口只会推迟告警、不会误报，无需持久化。
	tierEvents map[string][]time.Time
}

// NewMonitor 构造 Monitor。opts 零值字段按保守默认生效。
func NewMonitor(store runmodel.Store, opts Options) *Monitor {
	return &Monitor{
		store:      store,
		opts:       opts.normalized(),
		now:        time.Now,
		tierEvents: map[string][]time.Time{},
	}
}

// CheckHealFrequency 判定某技能滑动窗口内的自愈频率是否超阈值，超则返回
// 结构化告警（附 skill_ref 与频率原始数据），否则返回 nil。
// 最小样本门槛避免单次自愈被误报为"频发"。
func (m *Monitor) CheckHealFrequency(ctx context.Context, skillRef string, now time.Time) (*Alert, error) {
	freq, err := m.store.HealFrequencyWindow(ctx, skillRef, m.opts.HealFrequencyWindow, now)
	if err != nil {
		return nil, fmt.Errorf("observability: 查询自愈频率: %w", err)
	}
	if freq.HealEvents < m.opts.HealFrequencyMinEvents {
		return nil, nil
	}
	// 窗口内无回放 Run 却有自愈事件：频率视为无穷大，直接判超阈。
	if freq.ReplayRuns > 0 {
		rate := float64(freq.HealEvents) / float64(freq.ReplayRuns)
		if rate <= m.opts.HealFrequencyThreshold {
			return nil, nil
		}
	}
	return &Alert{
		Kind:          AlertHealFrequency,
		At:            now,
		SkillRef:      skillRef,
		HealFrequency: &freq,
		Threshold:     m.opts.HealFrequencyThreshold,
		Message: fmt.Sprintf(
			"技能 %s 在 %s 窗口内自愈 %d 次（回放 %d 次），超过阈值 %.2f：建议重探索或人工复核",
			skillRef, freq.Window, freq.HealEvents, freq.ReplayRuns, m.opts.HealFrequencyThreshold),
	}, nil
}

// RecordTierEscalation 记录某域一次被拦升档（如 T1→T2），并做阈值判定：
// 滑动窗口内升档次数达到阈值即返回告警（附域与次数），否则返回 nil。
func (m *Monitor) RecordTierEscalation(domain string) *Alert {
	m.mu.Lock()
	defer m.mu.Unlock()

	now := m.now()
	cutoff := now.Add(-m.opts.TierEscalationWindow)
	kept := m.tierEvents[domain][:0]
	for _, at := range m.tierEvents[domain] {
		if at.After(cutoff) {
			kept = append(kept, at)
		}
	}
	kept = append(kept, now)
	m.tierEvents[domain] = kept

	if len(kept) < m.opts.TierEscalationThreshold {
		return nil
	}
	return &Alert{
		Kind:            AlertTierEscalation,
		At:              now,
		Domain:          domain,
		EscalationCount: len(kept),
		Threshold:       float64(m.opts.TierEscalationThreshold),
		Message: fmt.Sprintf(
			"域 %s 在 %s 窗口内被拦升档 %d 次（阈值 %d）：反自动化压力升高，需排查",
			domain, m.opts.TierEscalationWindow, len(kept), m.opts.TierEscalationThreshold),
	}
}

// PendingEscalations 列举全部待处理 ESCALATION（NeedsHuman/NeedsApproval
// 审批点可见性）：含 run_id/类型/原因/产生时刻，供人类或 Agent 发现并处置。
func (m *Monitor) PendingEscalations(ctx context.Context) ([]*runmodel.Escalation, error) {
	escs, err := m.store.ListEscalations(ctx, runmodel.EscalationFilter{
		Disposition: runmodel.DispositionPending,
	})
	if err != nil {
		return nil, fmt.Errorf("observability: 列举待处理 escalation: %w", err)
	}
	return escs, nil
}

// EscalationAudit 按 run_id 回查其全部 ESCALATION（含已处置的结果与时刻），
// 供审批闭环审计。处置写路径归 orchestrator（SetEscalationDisposition），
// 本方法只读。
func (m *Monitor) EscalationAudit(ctx context.Context, runID string) ([]*runmodel.Escalation, error) {
	escs, err := m.store.ListEscalations(ctx, runmodel.EscalationFilter{RunID: runID})
	if err != nil {
		return nil, fmt.Errorf("observability: 审计查询 escalation: %w", err)
	}
	return escs, nil
}
