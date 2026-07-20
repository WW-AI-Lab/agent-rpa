// extract.go 实现 extract 字段级抽取与产出汇总（tasks 3.3，切片 C，spec
// 「抽取与输出汇总」）：按字段 schema（locator/type/regex/attr/scope）经契约
// Extract 抽取，regex 提取后按声明类型转换，累积进步输出与迭代收集缓冲/
// 顶层产出；回放结束按 io.output_schema 汇总（结构与探索期一致）。
// 线格式与探索期 orchestrator/extract.go 的 extractPayload 一致，
// 保证同一驱动同时服务探索与回放。
package interpreter

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"regexp"
	"sort"
	"strconv"

	browsernode "github.com/WW-AI-Lab/Agent-RPA/api/proto"
	"github.com/WW-AI-Lab/Agent-RPA/pkg/skillpkg"
)

// extractWire 与探索期 orchestrator 的 extraction DSL v1 同形：同一驱动
// 同时服务探索与回放，线格式不得漂移。orchestrator 侧类型未导出，此处本地
// 镜像；json.Marshal 对 map key 排序，同 schema 产同线格式（确定性）。
type extractWire struct {
	Version string                  `json:"version"`
	Type    string                  `json:"type"`
	Scope   string                  `json:"scope,omitempty"`
	Fields  map[string]extractField `json:"fields"`
}

type extractField struct {
	Type      string               `json:"type"`
	Scope     string               `json:"scope,omitempty"`
	Text      bool                 `json:"text,omitempty"`
	Attribute string               `json:"attribute,omitempty"`
	Regex     string               `json:"regex,omitempty"`
	Required  bool                 `json:"required,omitempty"`
	Locator   *skillpkg.LocatorRef `json:"locator,omitempty"`
}

// execExtract 执行 extract 节点。
func (e *engine) execExtract(ctx context.Context, id string, n skillpkg.Node) error {
	if len(n.Schema) == 0 {
		return fmt.Errorf("interpreter: 节点 %q 的 extract 缺少字段 schema", id)
	}

	// 只绑定定位相关字段（scope 与各字段 locator 的 value/scope）：${card}
	// 裸引用渲染为 LoopItem.Scope 定位表达（如 "ref=7"）；regex/type/attr
	// 是静态声明，原样过线。
	scope, err := e.bindString(id, n.Scope)
	if err != nil {
		return err
	}
	fields := make(map[string]extractField, len(n.Schema))
	for name, f := range n.Schema {
		if f.Locator.Value, err = e.bindString(id, f.Locator.Value); err != nil {
			return err
		}
		if f.Locator.Scope, err = e.bindString(id, f.Locator.Scope); err != nil {
			return err
		}
		fieldType, typeErr := extractionDSLType(f.Type)
		if typeErr != nil {
			return fmt.Errorf("interpreter: 节点 %q 字段 %q: %w", id, name, typeErr)
		}
		wire := extractField{Type: fieldType, Regex: f.Regex, Required: f.Required}
		if f.Attr == "" {
			wire.Text = true
		} else {
			wire.Attribute = f.Attr
		}
		if f.Locator.Kind == skillpkg.LocatorCSS {
			wire.Scope = f.Locator.Value
			if f.Locator.Scope != "" {
				wire.Scope = f.Locator.Scope + " " + wire.Scope
			}
		} else {
			// 保留技能包既有非 CSS locator 形状交给 BrowserNode 做能力判定；
			// driver-cdp 的受限 DSL 会诚实拒绝不支持的 locator kind。
			wire.Locator = &skillpkg.LocatorRef{Kind: f.Locator.Kind, Value: f.Locator.Value}
		}
		fields[name] = wire
	}

	payload, err := json.Marshal(extractWire{Version: "1", Type: "object", Scope: scope, Fields: fields})
	if err != nil {
		return fmt.Errorf("interpreter: 节点 %q 序列化抽取 schema 失败: %w", id, err)
	}
	resp, err := e.client.Extract(ctx, &browsernode.ExtractRequest{
		Session: e.session,
		Page:    e.page,
		Schema:  string(payload),
	})
	if err != nil {
		return fmt.Errorf("interpreter: 节点 %q 抽取执行失败: %w", id, err)
	}

	data := map[string]any{}
	if raw := resp.GetData().GetJson(); raw != "" {
		if err := json.Unmarshal([]byte(raw), &data); err != nil {
			return fmt.Errorf("interpreter: 节点 %q 的抽取结果不是合法 JSON: %w", id, err)
		}
	}

	// 字段名排序处理：多字段同时转换失败时报错字段确定，存储副作用顺序
	// 与 map 遍历顺序无关（确定性回放的可复现要求）。
	names := make([]string, 0, len(n.Schema))
	for name := range n.Schema {
		names = append(names, name)
	}
	sort.Strings(names)

	for _, name := range names {
		v, err := refineField(id, name, n.Schema[name], data[name])
		if err != nil {
			return err
		}
		e.rc.SetStepOutput(id, name, v)
		if e.collect != nil {
			// 活跃 loop 内：进迭代收集缓冲，由 execLoop 在轮末快照追加，
			// 不直接污染顶层产出。
			e.collect.buf[name] = v
		} else {
			e.rc.SetOutput(name, v)
		}
	}
	return nil
}

func extractionDSLType(value string) (string, error) {
	switch value {
	case "string", "number":
		return value, nil
	case "int", "integer":
		return "integer", nil
	case "bool", "boolean":
		return "boolean", nil
	default:
		return "", fmt.Errorf("type %q 不受支持（仅 string/int/integer/number/bool/boolean）", value)
	}
}

// refineField 做 regex 提取与声明类型转换。spec scenario「按字段 schema
// 抽取并转换类型」把这两步放在解释器侧：驱动只负责定位取值，转换语义
// 跨驱动一致。
func refineField(nodeID, name string, f skillpkg.ExtractField, v any) (any, error) {
	if s, ok := v.(string); ok && f.Regex != "" {
		re, err := regexp.Compile(f.Regex)
		if err != nil {
			return nil, fmt.Errorf("interpreter: 节点 %q 字段 %q 的 regex 非法: %w", nodeID, name, err)
		}
		m := re.FindStringSubmatch(s)
		switch {
		case m == nil:
			// 不匹配 → 空字符串：诚实反映"没抽到"，交 nonempty 断言暴露，
			// 不回退原值掩盖提取失效。
			v = ""
		case len(m) > 1:
			v = m[1]
		default:
			v = m[0]
		}
	}
	return convertField(nodeID, name, f.Type, v)
}

// convertField 按 ExtractField.Type 转换字段值。
func convertField(nodeID, name, typ string, v any) (any, error) {
	// 驱动没抽到（nil）或 regex 未命中（空串）不做类型转换：保留空值让
	// nonempty 断言暴露"没抽到"这一真因，而不是误报为类型转换失败。
	if v == nil {
		return nil, nil
	}
	if s, ok := v.(string); ok && s == "" {
		return "", nil
	}

	switch typ {
	case "number":
		switch t := v.(type) {
		case float64:
			return t, nil
		case float32:
			return float64(t), nil
		case int:
			return float64(t), nil
		case int64:
			return float64(t), nil
		case json.Number:
			f, err := t.Float64()
			if err != nil {
				return nil, convErr(nodeID, name, typ)
			}
			return f, nil
		case string:
			f, err := strconv.ParseFloat(t, 64)
			if err != nil {
				return nil, convErr(nodeID, name, typ)
			}
			return f, nil
		}
		return nil, convErr(nodeID, name, typ)

	case "integer":
		switch t := v.(type) {
		case int:
			return int64(t), nil
		case int64:
			return t, nil
		case float64:
			// JSON 解码的整数以 float64 到达；带小数部分的值不能静默截断。
			if t != math.Trunc(t) {
				return nil, convErr(nodeID, name, typ)
			}
			return int64(t), nil
		case json.Number:
			n, err := t.Int64()
			if err != nil {
				return nil, convErr(nodeID, name, typ)
			}
			return n, nil
		case string:
			n, err := strconv.ParseInt(t, 10, 64)
			if err != nil {
				return nil, convErr(nodeID, name, typ)
			}
			return n, nil
		}
		return nil, convErr(nodeID, name, typ)

	case "boolean":
		switch t := v.(type) {
		case bool:
			return t, nil
		case string:
			b, err := strconv.ParseBool(t)
			if err != nil {
				return nil, convErr(nodeID, name, typ)
			}
			return b, nil
		}
		return nil, convErr(nodeID, name, typ)

	case "string":
		return stringify(v), nil

	default:
		// array/object 与未知类型透传：结构值由驱动组装，解释器不重构造；
		// 未知 type 宽进以免与契约演进脱节（与 inputs.go typeMatches 同策略）。
		return v, nil
	}
}

// convErr 不回显原始值：抽取值可能含页面回显的机密（I-5），错误只带
// 节点/字段/目标类型；strconv 错误串会内嵌输入值，同样不得包装透出。
func convErr(nodeID, name, typ string) error {
	return fmt.Errorf("interpreter: 节点 %q 的 extract 字段 %q 无法转换为声明类型 %s", nodeID, name, typ)
}

// summarizeOutputs 按顶层 io.output_schema 汇总产出（已脱敏，I-5）。
func (e *engine) summarizeOutputs() map[string]any {
	outputs := e.rc.Outputs()
	// output_schema 是自由形态（蓝图 07 §2 示例直接以字段名为键，无法与
	// JSON-Schema 关键字可靠区分）：只有显式声明 "properties" 时才有可靠的
	// 声明键集合可过滤，其余形态原样全量汇总，保证与探索期结构一致。
	if props, ok := e.pkg.IO.OutputSchema["properties"].(map[string]any); ok {
		filtered := make(map[string]any, len(props))
		for k := range props {
			if v, exists := outputs[k]; exists {
				filtered[k] = v
			}
		}
		outputs = filtered
	}
	// 产出出口统一过脱敏闸（I-5）：collect_into 路径已在轮末脱敏，此处
	// 兜底覆盖 SetOutput 直写路径与未来新增出口。
	return e.rc.RedactValue(outputs).(map[string]any)
}
