// errors.go 定义契约面的哨兵错误：调用方（M2 自愈 / M1 探索）以
// errors.Is 判定失败类别，路由器以此收敛重试与降级决策。
package cognition

import "errors"

var (
	// ErrSchemaViolation：适配器返回未通过 return_schema 校验；
	// 视为该次认知请求失败，不做自由文本兜底解析（design 决策 2）。
	ErrSchemaViolation = errors.New("cognition: return value violates declared return_schema")

	// ErrWriteActionBlocked：allow_write_actions=false 时返回中含写动作建议，
	// 被护栏拦截并转 NeedsHuman。
	ErrWriteActionBlocked = errors.New("cognition: write action blocked by allow_write_actions=false")

	// ErrNoAdapter：路由目标适配器未配置或无法解析（无驱动降级的触发条件之一）。
	ErrNoAdapter = errors.New("cognition: no adapter available for request")

	// ErrAdapterIncapable：适配器能力声明不满足请求要求
	// （如需要结构化输出而 structured_output=false），路由器拒选并降级。
	ErrAdapterIncapable = errors.New("cognition: adapter capabilities insufficient for request")

	// ErrInvalidEnvelope：信封形状非法（request_type/return_schema/payload 不一致）。
	ErrInvalidEnvelope = errors.New("cognition: invalid envelope")
)
