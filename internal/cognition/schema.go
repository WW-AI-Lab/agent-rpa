// schema.go 实现 ReturnValidator（port.go 冻结接口）：按 return_schema 对
// 适配器归一化返回做类型断言 + 最小结构校验。失败一律包装 ErrSchemaViolation
// 并指出具体违反点，绝不做自由文本兜底解析（design 决策 2）——这是
// "底座确定性回写技能"的前提，也是契约测试的判据来源。
package cognition

import "fmt"

// returnValidator 是无状态实现；校验规则只依赖冻结的六种返回类型形状。
type returnValidator struct{}

// NewReturnValidator 创建 return_schema 校验器。
func NewReturnValidator() ReturnValidator { return returnValidator{} }

var _ ReturnValidator = returnValidator{}

// Validate 按声明类型校验 value：必须是对应类型的非 nil 指针，且满足
// 最小结构约束。类型不匹配（字符串、map、错误的结构体指针）同样判失败。
func (returnValidator) Validate(schema ReturnSchema, value any) error {
	switch schema {
	case SchemaSubTasks:
		v, err := assertReturn[SubTasks](schema, value)
		if err != nil {
			return err
		}
		if len(v.Items) == 0 {
			return violationf(schema, "Items 不得为空")
		}
		for i, item := range v.Items {
			if item.Goal == "" {
				return violationf(schema, "Items[%d].Goal 不得为空", i)
			}
		}
		return nil

	case SchemaActionDecision:
		v, err := assertReturn[ActionDecision](schema, value)
		if err != nil {
			return err
		}
		if v.Action.Kind == "" {
			return violationf(schema, "Action.Kind 不得为空")
		}
		return nil

	case SchemaLocatorBundle:
		v, err := assertReturn[LocatorBundle](schema, value)
		if err != nil {
			return err
		}
		if len(v.Locators) == 0 {
			return violationf(schema, "Locators 不得为空")
		}
		for i, loc := range v.Locators {
			if loc.Strategy == "" {
				return violationf(schema, "Locators[%d].Strategy 不得为空", i)
			}
			if loc.Value == "" {
				return violationf(schema, "Locators[%d].Value 不得为空", i)
			}
		}
		return nil

	case SchemaActionGraphPatch:
		v, err := assertReturn[ActionGraphPatch](schema, value)
		if err != nil {
			return err
		}
		if len(v.Ops) == 0 {
			return violationf(schema, "Ops 不得为空")
		}
		for i, op := range v.Ops {
			switch op.Op {
			case "replace", "insert", "delete":
			default:
				return violationf(schema, "Ops[%d].Op 取值非法：%q（合法取值 replace|insert|delete）", i, op.Op)
			}
		}
		return nil

	case SchemaVerdictWithReason:
		// VerdictWithReason 无必填字段约束（Pass 零值合法、Reason 可空），
		// 只做类型断言。
		_, err := assertReturn[VerdictWithReason](schema, value)
		return err

	case SchemaNamingAndAssertions:
		v, err := assertReturn[NamingAndAssertions](schema, value)
		if err != nil {
			return err
		}
		if v.SkillName == "" {
			return violationf(schema, "SkillName 不得为空")
		}
		return nil

	default:
		return fmt.Errorf("%w: 未知的 return_schema %q", ErrSchemaViolation, schema)
	}
}

// assertReturn 统一"非 nil 指针 + 类型匹配"断言：typed-nil 指针（接口
// 非 nil 但底层指针为 nil）与类型不符都必须报出具体违反点。
func assertReturn[T any](schema ReturnSchema, value any) (*T, error) {
	if value == nil {
		return nil, violationf(schema, "返回值为 nil")
	}
	v, ok := value.(*T)
	if !ok {
		return nil, violationf(schema, "类型不匹配：期望 *%T，实际 %T", *new(T), value)
	}
	if v == nil {
		return nil, violationf(schema, "返回值为 nil 指针")
	}
	return v, nil
}

func violationf(schema ReturnSchema, format string, args ...any) error {
	return fmt.Errorf("%w: schema=%s: %s", ErrSchemaViolation, schema, fmt.Sprintf(format, args...))
}
