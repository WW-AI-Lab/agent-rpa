// dwell.go 实现重要性缩放停顿（控制面 macro dwell，change 任务 2.2，design D3，
// spec「重要性缩放停顿」）。
//
// D3：高风险动作（submit/pay/confirm 类，behavior_hint.importance 高档位）在发起
// 原语前插入比普通档位更长的人类式迟疑。停顿在控制面以 sleep 实现（不新增任何
// BehaviorParams 契约字段、不携带数值时序进契约，守 I-2 的契约红线），每次重新
// 采样（非固定值），且只影响宏观时序——不影响断言结果与控制流（那些在解释器主体）。
package behavior

import (
	"context"
	"time"

	"github.com/WW-AI-Lab/Agent-RPA/internal/interpreter"
)

// dwell 在动作前插入一次 macro 停顿。档位决定采样区间：高重要性显著更长。停顿时长
// 用新鲜熵采样（每次不同），记录到观测口供守护测试断言"高档更久 + 每次重采样"。
func (s *Synthesizer) dwell(ctx context.Context, high bool) error {
	return s.dwellForAction(ctx, high, interpreter.Action{}, interpreter.Target{})
}

func (s *Synthesizer) dwellForAction(ctx context.Context, high bool, act interpreter.Action, target interpreter.Target) error {
	loMs, hiMs := dwellNormalLoMs, dwellNormalHiMs
	if high {
		loMs, hiMs = dwellHighLoMs, dwellHighHiMs
	}
	// 完整 semantic intent 与目标共同调制宏观停顿，但只在保守小范围内
	// 改变采样域，不改写 option、scroll 目标、控制流或 postcondition。
	scale := semanticSamplingScale(act, target)
	loMs *= scale
	hiMs *= scale

	s.mu.Lock()
	ms := loMs + s.rng.Float64()*(hiMs-loMs)
	d := time.Duration(ms * float64(time.Millisecond))
	s.dwells = append(s.dwells, d)
	s.mu.Unlock()

	return s.sleep(ctx, d)
}

// Dwells 返回动作前 macro 停顿时长序列副本（守护测试观测口）。
func (s *Synthesizer) Dwells() []time.Duration {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]time.Duration, len(s.dwells))
	copy(out, s.dwells)
	return out
}
