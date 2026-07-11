// router_guard.go 实现写动作护栏（spec「认知请求携带预算与写权限护栏」）：
// allow_write_actions=false 时含写动作建议的返回不得交给调用方执行。
// 完整审批流属 M4 orchestration-governance，本处只落 EscalationEvent 事件形状。
package cognition

import "fmt"

// detectWriteAction 检查返回值中是否含写动作建议，命中时给出可入审计的说明。
// 只有契约中定义了 IsWriteAction 语义的两种返回类型（ActionDecision /
// ActionGraphPatch）可能携带写动作；其余四种返回类型天然只读。
func detectWriteAction(value any) (bool, string) {
	switch v := value.(type) {
	case *ActionDecision:
		if v != nil && v.Action.IsWriteAction {
			return true, fmt.Sprintf("ActionDecision suggests write action kind=%q target=%q",
				v.Action.Kind, v.Action.TargetRef)
		}
	case *ActionGraphPatch:
		if v == nil {
			return false, ""
		}
		for i, op := range v.Ops {
			if op.Action.IsWriteAction {
				return true, fmt.Sprintf("ActionGraphPatch ops[%d] suggests write action kind=%q",
					i, op.Action.Kind)
			}
		}
	}
	return false, ""
}
