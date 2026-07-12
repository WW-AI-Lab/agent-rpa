// primitives.go 把 explore 三原语暴露为低层工具（mcp-agent-interface 任务 4.2，
// spec「低层工具 observe、act 与 extract（explore 原语 inbound 暴露）」）：
// 薄封装 ExploreService，暴露层零决策零加工、不修改原语本体；observe/extract
// 0 Token（I-4），act 白名单外拒绝、机密只经 secretRef（I-5）。
package agenttools

import (
	"context"
	"encoding/base64"

	"github.com/WW-AI-Lab/Agent-RPA/internal/orchestrator"
	"github.com/WW-AI-Lab/Agent-RPA/internal/recorder"
)

func registerPrimitives(reg *Registry, deps Deps) error {
	tools := []Tool{
		{
			Name: "observe",
			Description: "采集会话当前页面的多模态上下文（截图 + AX-tree 含稳定 ref + DOM 摘要）与候选动作列表；" +
				"候选中的可变输入以 %变量% 占位呈现。采集本身 0 Token——推理发生在 Agent 侧。",
			InputSchema: objectSchema(map[string]any{
				"session":     map[string]any{"type": "string", "description": "open_session 返回的会话引用"},
				"instruction": map[string]any{"type": "string", "description": "可选：观察意图说明（只作留痕，不驱动底座决策）"},
				"modalities":  map[string]any{"type": "array", "items": map[string]any{"type": "string"}, "description": "可选：限定返回通道（screenshot/ax/dom）"},
			}, "session"),
			Handler: func(ctx context.Context, call *Call) (any, error) {
				return observeTool(ctx, deps, call)
			},
		},
		{
			Name: "act",
			Description: "在会话中执行单步拟人动作（navigate/click/type/select/scroll/wait 白名单）。" +
				"目标经 observe 返回的 ref 指定；机密文本必须经 secret_ref 传 %vault:...% 占位（明文机密被拒绝）。" +
				"返回页面新状态摘要，该步进入录制上下文。",
			InputSchema: objectSchema(map[string]any{
				"session":    map[string]any{"type": "string"},
				"action":     map[string]any{"type": "string", "enum": []any{"navigate", "click", "type", "select", "scroll", "wait"}},
				"intent":     map[string]any{"type": "string", "description": "该步意图（进录制，供结晶期理解语义）"},
				"ref":        map[string]any{"type": "integer", "description": "observe 返回的目标元素引用"},
				"text":       map[string]any{"type": "string", "description": "type 的明文输入（与 secret_ref 二选一）"},
				"secret_ref": map[string]any{"type": "string", "description": "机密输入的 %vault:<path>% 占位引用"},
				"url":        map[string]any{"type": "string", "description": "navigate 目标"},
				"option":     map[string]any{"type": "string", "description": "select 选项"},
				"condition":  map[string]any{"type": "string", "description": "wait 条件表达式"},
				"timeout_ms": map[string]any{"type": "integer", "description": "wait 失败边界毫秒数"},
			}, "session", "action"),
			Handler: func(ctx context.Context, call *Call) (any, error) {
				return actTool(ctx, deps, call)
			},
		},
		{
			Name: "extract",
			Description: "按字段 schema 从会话当前页面确定性抽取结构化数据（定位+取值，0 Token），" +
				"字段定位与 schema 进录制作为结晶原料。",
			InputSchema: objectSchema(map[string]any{
				"session": map[string]any{"type": "string"},
				"schema":  map[string]any{"type": "object", "description": "字段名 → {locator, type, regex?} 的抽取 schema"},
				"intent":  map[string]any{"type": "string"},
				"scope":   map[string]any{"type": "string", "description": "可选：限定抽取容器作用域"},
			}, "session", "schema"),
			Handler: func(ctx context.Context, call *Call) (any, error) {
				return extractTool(ctx, deps, call)
			},
		},
	}
	for _, t := range tools {
		if err := reg.Register(t); err != nil {
			return err
		}
	}
	return nil
}

// boxPayload / axNodePayload / candidatePayload 是原语产物的 JSON 投影
// （字段名即工具面契约，值全部原样透传）。
type boxPayload struct {
	X float64 `json:"x"`
	Y float64 `json:"y"`
	W float64 `json:"w"`
	H float64 `json:"h"`
}

type axNodePayload struct {
	Ref  int64      `json:"ref"`
	Role string     `json:"role"`
	Name string     `json:"name"`
	Box  boxPayload `json:"box"`
}

type candidatePayload struct {
	Action string `json:"action"`
	Ref    int64  `json:"ref"`
	// Input 原样透传原语的 %变量% 占位（占位语义在原语层已保证，本层不加工）。
	Input string `json:"input,omitempty"`
}

func axNodePayloads(views []orchestrator.AxNodeView) []axNodePayload {
	out := make([]axNodePayload, 0, len(views))
	for _, v := range views {
		out = append(out, axNodePayload{
			Ref:  v.Ref,
			Role: v.Role,
			Name: v.Name,
			Box:  boxPayload{X: v.Box.X, Y: v.Box.Y, W: v.Box.Width, H: v.Box.Height},
		})
	}
	return out
}

// observeModalities 是 modalities 入参的白名单（返回通道裁剪，非采集决策）。
var observeModalities = map[string]bool{
	"screenshot": true,
	"ax":         true,
	"dom":        true,
}

// argModalities 解析可选 modalities 数组；缺省（nil）表示全通道。
func argModalities(args map[string]any) (map[string]bool, error) {
	v, ok := args["modalities"]
	if !ok || v == nil {
		return nil, nil
	}
	list, ok := v.([]any)
	if !ok {
		return nil, badArg("modalities", "必须是字符串数组")
	}
	selected := map[string]bool{}
	for _, item := range list {
		s, ok := item.(string)
		if !ok {
			return nil, badArg("modalities", "必须是字符串数组")
		}
		if !observeModalities[s] {
			return nil, badArg("modalities", "含非法通道 %q（可选 screenshot/ax/dom）", s)
		}
		selected[s] = true
	}
	if len(selected) == 0 {
		return nil, nil
	}
	return selected, nil
}

// observeToolResult 是 observe 的成功 payload。通道字段按 modalities 裁剪
// 后置零值即被 omitempty 省略；candidates 是候选动作列表而非采集通道，
// 恒随 payload 返回。
type observeToolResult struct {
	ScreenshotB64  string             `json:"screenshot_b64,omitempty"`
	ScreenshotMime string             `json:"screenshot_mime,omitempty"`
	AxTree         []axNodePayload    `json:"ax_tree,omitempty"`
	DomSummary     string             `json:"dom_summary,omitempty"`
	Candidates     []candidatePayload `json:"candidates,omitempty"`
}

func observeTool(ctx context.Context, deps Deps, call *Call) (any, error) {
	session, err := requireString(call.Args, "session")
	if err != nil {
		return nil, err
	}
	// instruction 只作留痕参数：当前 Observe 原语无该通道，类型校验后忽略
	// （spec 允许——采集是确定性的，观察意图不驱动底座任何决策）。
	if _, err := argString(call.Args, "instruction"); err != nil {
		return nil, err
	}
	selected, err := argModalities(call.Args)
	if err != nil {
		return nil, err
	}
	if deps.Explore == nil {
		return nil, Errf(CodeUnavailable, "observe 依赖 explore 能力未装配")
	}

	res, err := deps.Explore.Observe(ctx, session)
	if err != nil {
		return nil, err
	}

	include := func(ch string) bool { return selected == nil || selected[ch] }
	out := observeToolResult{Candidates: make([]candidatePayload, 0, len(res.Candidates))}
	if include("screenshot") && len(res.Screenshot) > 0 {
		out.ScreenshotB64 = base64.StdEncoding.EncodeToString(res.Screenshot)
		out.ScreenshotMime = res.ScreenshotMime
	}
	if include("ax") {
		out.AxTree = axNodePayloads(res.AxTree)
	}
	if include("dom") {
		out.DomSummary = res.DomSummary
	}
	for _, c := range res.Candidates {
		out.Candidates = append(out.Candidates, candidatePayload{
			Action: string(c.Action),
			Ref:    c.Ref,
			Input:  c.Input,
		})
	}
	return out, nil
}

// actToolWhitelist 把工具入参动作映射到 recorder 语义动作：与原语层白名单
// 同集（extract 是独立原语，白名单外拒绝由两层双重保证）。
var actToolWhitelist = map[string]recorder.ActionType{
	"navigate": recorder.ActionNavigate,
	"click":    recorder.ActionClick,
	"type":     recorder.ActionTypeText,
	"select":   recorder.ActionSelect,
	"scroll":   recorder.ActionScroll,
	"wait":     recorder.ActionWait,
}

// actToolResult 是 act 的成功 payload：页面新状态摘要原样透传。
type actToolResult struct {
	StepID          string          `json:"step_id"`
	AxTree          []axNodePayload `json:"ax_tree"`
	DomSummary      string          `json:"dom_summary,omitempty"`
	PageFingerprint string          `json:"page_fingerprint"`
}

func actTool(ctx context.Context, deps Deps, call *Call) (any, error) {
	session, err := requireString(call.Args, "session")
	if err != nil {
		return nil, err
	}
	action, err := requireString(call.Args, "action")
	if err != nil {
		return nil, err
	}
	actionType, ok := actToolWhitelist[action]
	if !ok {
		return nil, badArg("action", "%q 不在拟人原语白名单内（可选 navigate/click/type/select/scroll/wait）", action)
	}
	intent, err := argString(call.Args, "intent")
	if err != nil {
		return nil, err
	}
	ref, err := argInt64(call.Args, "ref")
	if err != nil {
		return nil, err
	}
	text, err := argString(call.Args, "text")
	if err != nil {
		return nil, err
	}
	secretRef, err := argString(call.Args, "secret_ref")
	if err != nil {
		return nil, err
	}
	url, err := argString(call.Args, "url")
	if err != nil {
		return nil, err
	}
	option, err := argString(call.Args, "option")
	if err != nil {
		return nil, err
	}
	condition, err := argString(call.Args, "condition")
	if err != nil {
		return nil, err
	}
	timeoutMS, err := argInt64(call.Args, "timeout_ms")
	if err != nil {
		return nil, err
	}
	if deps.Explore == nil {
		return nil, Errf(CodeUnavailable, "act 依赖 explore 能力未装配")
	}

	// 机密边界（text/secret_ref 互斥、secret_ref 格式、明文含 %vault: 拒绝）
	// 由原语层校验单源保证——错误原样透传，本层不重复实现、不回显入参值。
	res, err := deps.Explore.Act(ctx, session, orchestrator.ActRequest{
		Action:    actionType,
		Intent:    intent,
		TargetRef: ref,
		Text:      text,
		SecretRef: secretRef,
		URL:       url,
		Option:    option,
		Condition: condition,
		TimeoutMS: int(timeoutMS),
	})
	if err != nil {
		return nil, err
	}
	return actToolResult{
		StepID:          res.StepID,
		AxTree:          axNodePayloads(res.AxTree),
		DomSummary:      res.DomSummary,
		PageFingerprint: res.PageFingerprint,
	}, nil
}

// extractToolResult 是 extract 的成功 payload。
type extractToolResult struct {
	StepID string         `json:"step_id"`
	Data   map[string]any `json:"data"`
}

func extractTool(ctx context.Context, deps Deps, call *Call) (any, error) {
	session, err := requireString(call.Args, "session")
	if err != nil {
		return nil, err
	}
	schemaMap, err := argMap(call.Args, "schema")
	if err != nil {
		return nil, err
	}
	if len(schemaMap) == 0 {
		return nil, badArg("schema", "是必填参数且不能为空对象")
	}
	intent, err := argString(call.Args, "intent")
	if err != nil {
		return nil, err
	}
	scope, err := argString(call.Args, "scope")
	if err != nil {
		return nil, err
	}
	// schema JSON 往返换算复用 exploretask.go 的 toExtractSchema（同一
	// skillpkg.ExtractField 解码规则，单源）。
	schema, err := toExtractSchema(schemaMap)
	if err != nil {
		return nil, badArg("schema", "无法解析为字段抽取定义: %v", err)
	}
	if deps.Explore == nil {
		return nil, Errf(CodeUnavailable, "extract 依赖 explore 能力未装配")
	}

	res, err := deps.Explore.Extract(ctx, session, orchestrator.ExtractCallRequest{
		Intent: intent,
		Schema: schema,
		Scope:  scope,
	})
	if err != nil {
		return nil, err
	}
	return extractToolResult{StepID: res.StepID, Data: res.Data}, nil
}
