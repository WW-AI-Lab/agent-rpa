// state.go 实现 Run 内分级自愈状态机（tasks 1.2，切片 A；design D1/D10，
// spec「成本递增与预算护栏」）：严格 L1→L2→L3→人工推进、禁止跳级/并行/
// 重入（同一步修复后再失败直接升级），每步进入与退出的作用域语义。
// HealStep/Records/newRunState 的签名为 1.1 冻结 seam，切片不得变更。
package selfheal

import (
	"context"
	"errors"
	"time"
)

// runState 是 Run 内自愈状态：当前累计量与每步修复记录（进程内，Run 结束
// 即释放；解释器对其无感知）。
type runState struct {
	healTokens  int64
	l3Count     int
	healedSteps map[string]bool
	records     []StepRecord
}

func newRunState() *runState {
	return &runState{healedSteps: map[string]bool{}}
}

// LevelAttempt 记录某级一次尝试的结局（结构化，供 M4 HEAL_EVENT 采集）。
// Level 为空表示尚未进入任何级（防振荡直升/护栏在该级入口拦截时的档案）。
type LevelAttempt struct {
	Level   Level
	Err     string // 空 = 本级修复成功
	Elapsed time.Duration
}

// StepRecord 是一个失败步的自愈档案。
type StepRecord struct {
	NodeID     string
	Attempts   []LevelAttempt
	FixedBy    Level // 空 = 未修复
	NewVersion string
}

// Records 返回本 Run 全部自愈档案（副本，调用方不可回写状态）。
func (c *Coordinator) Records() []StepRecord {
	out := make([]StepRecord, len(c.state.records))
	copy(out, c.state.records)
	return out
}

// HealStep 是自愈唯一入口：按 L1→L2→L3 严格推进（禁止跳级；单 Run 内
// 顺序执行天然无并行），任一级成功即回写并返回修复；全级失败、护栏超限
// 或防振荡直升走升级人工并返回 *HealFailedError。
func (c *Coordinator) HealStep(ctx context.Context, f *StepFailure) (*StepFix, error) {
	rec := StepRecord{NodeID: f.NodeID}
	tokensAtEntry := c.state.healTokens

	// 防振荡（design D10）：同一步本 Run 内修复后再失败，说明页面处于
	// 自愈无法收敛的状态，重入只会烧预算——直接升级人工。
	if c.state.healedSteps[f.NodeID] {
		return nil, c.failStep(ctx, f, &rec, []LevelFailure{{Err: ErrStepAlreadyHealed}})
	}

	levels := []struct {
		lvl       Level
		run       func(context.Context, *StepFailure) (*levelOutcome, error)
		cognitive bool // 发起认知请求前须过护栏检查
	}{
		{LevelL1, c.engine.runL1, false},
		{LevelL2, c.engine.runL2, true},
		{LevelL3, c.engine.runL3, true},
	}

	var failures []LevelFailure
	for _, step := range levels {
		if step.cognitive {
			// 超限跳过认知请求直接升级人工（蓝图风险 R3，spec「成本递增
			// 与预算护栏」）；检查前置于任何 Router.Dispatch。
			if err := c.precheckCognition(step.lvl); err != nil {
				failures = append(failures, LevelFailure{Level: step.lvl, Err: err})
				rec.Attempts = append(rec.Attempts, LevelAttempt{Level: step.lvl, Err: err.Error()})
				return nil, c.failStep(ctx, f, &rec, failures)
			}
			if step.lvl == LevelL3 {
				c.noteL3()
			}
		}

		start := c.now()
		out, err := step.run(ctx, f)
		elapsed := c.now().Sub(start)
		if err != nil {
			failures = append(failures, LevelFailure{Level: step.lvl, Err: err})
			rec.Attempts = append(rec.Attempts, LevelAttempt{Level: step.lvl, Err: err.Error(), Elapsed: elapsed})
			if errors.Is(err, ErrNeedsHuman) {
				// 路由已判定需人工（无驱动降级/护栏拦截）：更高级只会撞上
				// 同一堵墙，直接升级人工（I-6，不逐级空转烧预算）。
				return nil, c.failStep(ctx, f, &rec, failures)
			}
			continue // 本级失败才允许下一级（严格逐级推进）
		}
		rec.Attempts = append(rec.Attempts, LevelAttempt{Level: step.lvl, Elapsed: elapsed})

		// 修复必回写；回写失败不回滚已成功的修复执行（design Risks：
		// 本 Run 产出不受影响，降级为"修复未沉淀"告警）。
		version, werr := c.engine.writeBack(ctx, f, step.lvl, out)
		fix := &StepFix{
			Level:        step.lvl,
			Locators:     out.Locators,
			Assertion:    out.Assertion,
			HealTokens:   c.state.healTokens - tokensAtEntry,
			NewVersion:   version,
			WritebackErr: werr,
		}
		c.state.healedSteps[f.NodeID] = true
		rec.FixedBy = step.lvl
		rec.NewVersion = version
		c.state.records = append(c.state.records, rec)
		return fix, nil
	}

	return nil, c.failStep(ctx, f, &rec, failures)
}

// failStep 收尾一次失败的自愈：升级人工、归档步记录、构造结构化错误。
func (c *Coordinator) failStep(ctx context.Context, f *StepFailure, rec *StepRecord, failures []LevelFailure) *HealFailedError {
	herr := &HealFailedError{
		RunID:     c.runID,
		NodeID:    f.NodeID,
		Attempts:  failures,
		Escalated: true,
	}
	c.engine.escalate(ctx, f, herr.Unwrap())
	if len(rec.Attempts) == 0 && len(failures) > 0 {
		// 防振荡直升：未进入任何级，档案记录直升原因。
		rec.Attempts = append(rec.Attempts, LevelAttempt{Err: failures[len(failures)-1].Err.Error()})
	}
	c.state.records = append(c.state.records, *rec)
	return herr
}
