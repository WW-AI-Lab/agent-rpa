// codec_decode.go 是共享 envelope codec 的解码侧（tasks 1.3，R10 单源）：
// Agent 文本输出 → 六种 return_schema 返回类型的严格 JSON 解码。
// 契约（design D6 / spec「共享信封翻译与返回归一化单源」）：
//   - 严格解码：非 JSON、未知字段、形状不符即返回包装 ErrDecode 的结构化
//     错误，绝不做启发式修补或自由文本兜底；
//   - 判据单源：解码产物必过 cognition.NewReturnValidator（与 Router、
//     contracttest 同一校验器），字段缺失（如 LocatorBundle 空 locators）
//     在此拦下；
//   - 解码失败不在适配器内重试（重试与降级归 Router）。
package adapters

import (
	"bytes"
	"encoding/json"
	"fmt"

	"github.com/WW-AI-Lab/Agent-RPA/internal/cognition"
)

// decodeValidator 与生产 Router 同款校验器：判据不双轨。
var decodeValidator = cognition.NewReturnValidator()

// DecodeReturn 把 Agent 的原始文本输出严格解码为 schema 声明的返回类型
// （六种之一的非 nil 指针），并经生产同款 ReturnValidator 校验。
func DecodeReturn(schema cognition.ReturnSchema, raw string) (any, error) {
	value, err := decodeWire(schema, raw)
	if err != nil {
		return nil, err
	}
	if verr := decodeValidator.Validate(schema, value); verr != nil {
		return nil, fmt.Errorf("%w: %v", ErrDecode, verr)
	}
	return value, nil
}

// decodeWire 按 schema 选择 wire 形状做严格 JSON 解码。
// DisallowUnknownFields：未知字段视为形状不符——宽容解析会掩盖 Agent 侧
// schema 漂移，且是"启发式修补"的第一步，契约禁止。
func decodeWire(schema cognition.ReturnSchema, raw string) (any, error) {
	switch schema {
	case cognition.SchemaSubTasks:
		var w subTasksWire
		if err := strictUnmarshal(raw, &w); err != nil {
			return nil, err
		}
		return w.toDomain(), nil
	case cognition.SchemaActionDecision:
		var w actionDecisionWire
		if err := strictUnmarshal(raw, &w); err != nil {
			return nil, err
		}
		return w.toDomain(), nil
	case cognition.SchemaLocatorBundle:
		var w locatorBundleWire
		if err := strictUnmarshal(raw, &w); err != nil {
			return nil, err
		}
		return w.toDomain(), nil
	case cognition.SchemaActionGraphPatch:
		var w actionGraphPatchWire
		if err := strictUnmarshal(raw, &w); err != nil {
			return nil, err
		}
		return w.toDomain(), nil
	case cognition.SchemaVerdictWithReason:
		var w verdictWire
		if err := strictUnmarshal(raw, &w); err != nil {
			return nil, err
		}
		return w.toDomain(), nil
	case cognition.SchemaNamingAndAssertions:
		var w namingWire
		if err := strictUnmarshal(raw, &w); err != nil {
			return nil, err
		}
		return w.toDomain(), nil
	default:
		return nil, fmt.Errorf("%w: 未知 return_schema %q", ErrDecode, schema)
	}
}

// strictUnmarshal 严格解码单个 JSON 对象：拒绝未知字段与对象后的尾随内容
// （自由文本前后缀正是"需要修补"的形态，一律拒绝）。
func strictUnmarshal(raw string, v any) error {
	dec := json.NewDecoder(bytes.NewReader([]byte(raw)))
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil {
		return fmt.Errorf("%w: %v", ErrDecode, err)
	}
	if dec.More() {
		return fmt.Errorf("%w: JSON 对象后存在尾随内容", ErrDecode)
	}
	return nil
}

// ---- wire 形状：与 codec_render.go schemaSpecs 声明的 JSON key 同源 ----

type subTaskWire struct {
	ID   string `json:"id"`
	Goal string `json:"goal"`
}

type subTasksWire struct {
	Items []subTaskWire `json:"items"`
}

func (w subTasksWire) toDomain() *cognition.SubTasks {
	out := &cognition.SubTasks{}
	for _, it := range w.Items {
		out.Items = append(out.Items, cognition.SubTask{ID: it.ID, Goal: it.Goal})
	}
	return out
}

type actionWire struct {
	Kind          string `json:"kind"`
	TargetRef     string `json:"target_ref"`
	Value         string `json:"value"`
	IsWriteAction bool   `json:"is_write_action"`
}

func (w actionWire) toDomain() cognition.Action {
	return cognition.Action{
		Kind:          w.Kind,
		TargetRef:     w.TargetRef,
		Value:         w.Value,
		IsWriteAction: w.IsWriteAction,
	}
}

type actionDecisionWire struct {
	Action    actionWire `json:"action"`
	Rationale string     `json:"rationale"`
}

func (w actionDecisionWire) toDomain() *cognition.ActionDecision {
	return &cognition.ActionDecision{Action: w.Action.toDomain(), Rationale: w.Rationale}
}

type locatorWire struct {
	Strategy   string  `json:"strategy"`
	Value      string  `json:"value"`
	Confidence float64 `json:"confidence"`
}

type locatorBundleWire struct {
	Locators []locatorWire `json:"locators"`
}

func (w locatorBundleWire) toDomain() *cognition.LocatorBundle {
	out := &cognition.LocatorBundle{}
	for _, l := range w.Locators {
		out.Locators = append(out.Locators, cognition.Locator{
			Strategy: l.Strategy, Value: l.Value, Confidence: l.Confidence,
		})
	}
	return out
}

type patchOpWire struct {
	Op      string     `json:"op"`
	StepIdx int        `json:"step_idx"`
	Action  actionWire `json:"action"`
}

type actionGraphPatchWire struct {
	Ops []patchOpWire `json:"ops"`
}

func (w actionGraphPatchWire) toDomain() *cognition.ActionGraphPatch {
	out := &cognition.ActionGraphPatch{}
	for _, op := range w.Ops {
		out.Ops = append(out.Ops, cognition.PatchOp{
			Op: op.Op, StepIdx: op.StepIdx, Action: op.Action.toDomain(),
		})
	}
	return out
}

type verdictWire struct {
	Pass   bool   `json:"pass"`
	Reason string `json:"reason"`
}

func (w verdictWire) toDomain() *cognition.VerdictWithReason {
	return &cognition.VerdictWithReason{Pass: w.Pass, Reason: w.Reason}
}

type assertionWire struct {
	Kind   string `json:"kind"`
	Target string `json:"target"`
	Expect string `json:"expect"`
}

type namingWire struct {
	SkillName      string          `json:"skill_name"`
	ParameterNames []string        `json:"parameter_names"`
	Assertions     []assertionWire `json:"assertions"`
}

func (w namingWire) toDomain() *cognition.NamingAndAssertions {
	out := &cognition.NamingAndAssertions{
		SkillName:      w.SkillName,
		ParameterNames: w.ParameterNames,
	}
	for _, a := range w.Assertions {
		out.Assertions = append(out.Assertions, cognition.Assertion{
			Kind: a.Kind, Target: a.Target, Expect: a.Expect,
		})
	}
	return out
}
