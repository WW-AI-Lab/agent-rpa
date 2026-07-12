// denoise.go 实现 ① 去噪（任务 4.2，spec「① 去噪回溯最短成功路径」）：
// 基于 Agent 提交的步级判定剔除试错/回退步，合并等价相邻步（重复重试去重），
// 再做抽取依赖闭包——留存步经 from_step_id 引用的前置步必须回到留存集合。
package crystallizer

import "github.com/WW-AI-Lab/Agent-RPA/internal/recorder"

// denoise 返回按原始轨迹顺序排列的留存条目；全部被剔除时返回 *EmptyTraceError。
func denoise(entries []recorder.Entry) ([]recorder.Entry, error) {
	byID := make(map[string]recorder.Entry, len(entries))
	for _, e := range entries {
		byID[e.StepID] = e
	}

	// 剔除 Agent 标记的试错/回退步（思考在 Agent 侧，底座只承接标记，I-6）。
	var pass []recorder.Entry
	for _, e := range entries {
		if e.Verdict == recorder.VerdictDeadEnd {
			continue
		}
		pass = append(pass, e)
	}

	// 合并等价相邻步：与"最近一条留存步"等价的条目视为重复重试，只保留首条。
	kept := make(map[string]bool, len(pass))
	var prev *recorder.Entry
	for i := range pass {
		if prev != nil && equivalentSteps(*prev, pass[i]) {
			continue
		}
		kept[pass[i].StepID] = true
		prev = &pass[i]
	}

	// 抽取依赖闭包（传递处理）。权衡：被引用的前置步即使被标 dead_end
	// 或被相邻合并去重也要保回来——依赖断裂产出的技能必然回放失败，
	// 依赖完整性优先于最短路径（design Risks：去噪误删有效步的兜底）。
	// map 迭代序不影响结果：闭包是集合并集的不动点，与遍历顺序无关。
	for changed := true; changed; {
		changed = false
		for id := range kept {
			e := byID[id]
			if e.Input == nil || e.Input.Source != recorder.SourceStepOutput {
				continue
			}
			dep := e.Input.FromStepID
			if dep == "" || kept[dep] {
				continue
			}
			if _, exists := byID[dep]; exists {
				kept[dep] = true
				changed = true
			}
		}
	}

	// 按原始轨迹顺序输出，保证确定性。
	var out []recorder.Entry
	for _, e := range entries {
		if kept[e.StepID] {
			out = append(out, e)
		}
	}
	if len(out) == 0 {
		return nil, &EmptyTraceError{}
	}
	return out, nil
}

// equivalentSteps 判定两步等价（action/intent/主输入全同）：
// 连续等价步视为同一动作的重复重试。定位器/断言候选差异不参与判定——
// 它们是采集视角的波动，不改变"做什么"。
func equivalentSteps(a, b recorder.Entry) bool {
	if a.Action != b.Action || a.Intent != b.Intent {
		return false
	}
	switch {
	case a.Input == nil && b.Input == nil:
		return true
	case a.Input == nil || b.Input == nil:
		return false
	default:
		return *a.Input == *b.Input
	}
}
