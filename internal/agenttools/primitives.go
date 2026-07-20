// primitives.go 把 explore 三原语暴露为低层工具（mcp-agent-interface 任务 4.2，
// spec「低层工具 observe、act 与 extract（explore 原语 inbound 暴露）」）：
// 薄封装 ExploreService，暴露层零决策零加工、不修改原语本体；observe/extract
// 0 Token（I-4），act 白名单外拒绝、机密只经 secretRef（I-5）。
package agenttools

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"strings"

	browsernode "github.com/WW-AI-Lab/Agent-RPA/api/proto"
	"github.com/WW-AI-Lab/Agent-RPA/internal/orchestrator"
	"github.com/WW-AI-Lab/Agent-RPA/internal/recorder"
	"github.com/WW-AI-Lab/Agent-RPA/internal/sensing"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"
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
				"modalities":  map[string]any{"type": "array", "items": map[string]any{"type": "string"}, "description": "可选：声明采集通道（screenshot/ax/dom/ocr/network）"},
				"channels":    map[string]any{"type": "array", "items": map[string]any{"type": "string"}, "description": "modalities 的等价别名；两者并存时取并集"},
			}, "session"),
			Handler: func(ctx context.Context, call *Call) (any, error) {
				return observeTool(ctx, deps, call)
			},
		},
		{
			Name: "act",
			Description: "在会话中执行带页面租约的单步安全语义动作（navigate/click/type/select/scroll/wait 白名单）。" +
				"目标经 observe 返回的 ref 指定；机密文本必须经 secret_ref 传 %vault:...% 占位（明文机密被拒绝）。" +
				"返回分阶段 ActionOutcome 与新的可信 PageState；input complete 不等于业务成功。",
			InputSchema: semanticActionInputSchema(),
			Handler: func(ctx context.Context, call *Call) (any, error) {
				return actTool(ctx, deps, call)
			},
		},
		{
			Name: "extract",
			Description: "按字段 schema 从会话当前页面确定性抽取结构化数据（定位+取值，0 Token），" +
				"字段定位与 schema 进录制作为结晶原料。",
			InputSchema: objectSchema(map[string]any{
				"session":     map[string]any{"type": "string"},
				"schema":      map[string]any{"type": "object", "description": "字段名 → {locator, type, regex?} 的抽取 schema"},
				"result_type": map[string]any{"type": "string", "enum": []any{"object", "list"}, "description": "结果根类型，缺省 object"},
				"intent":      map[string]any{"type": "string"},
				"scope":       map[string]any{"type": "string", "description": "可选：限定抽取容器作用域"},
				"snapshot_id": map[string]any{"type": "string", "description": "可选：observe 返回的不可变快照标识，须与 epoch 同时提供"},
				"epoch":       map[string]any{"type": "integer", "description": "可选：observe 返回的 epoch，须与 snapshot_id 同时提供"},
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
	Ref            int64      `json:"ref"`
	Role           string     `json:"role"`
	Name           string     `json:"name"`
	Box            boxPayload `json:"box"`
	SnapshotID     string     `json:"snapshot_id,omitempty"`
	Epoch          uint64     `json:"epoch,omitempty"`
	SourceChannels []string   `json:"source_channels,omitempty"`
	Safety         string     `json:"safety,omitempty"`
}

type candidatePayload struct {
	Action         string   `json:"action"`
	Ref            int64    `json:"ref"`
	SnapshotID     string   `json:"snapshot_id"`
	Epoch          uint64   `json:"epoch"`
	SourceChannels []string `json:"source_channels"`
	Safety         string   `json:"safety"`
	// Input 原样透传原语的 %变量% 占位（占位语义在原语层已保证，本层不加工）。
	Input string `json:"input,omitempty"`
}

func axNodePayloads(views []orchestrator.AxNodeView) []axNodePayload {
	out := make([]axNodePayload, 0, len(views))
	for _, v := range views {
		out = append(out, axNodePayload{
			Ref:            v.Ref,
			Role:           v.Role,
			Name:           v.Name,
			Box:            boxPayload{X: v.Box.X, Y: v.Box.Y, W: v.Box.Width, H: v.Box.Height},
			SnapshotID:     v.SnapshotID,
			Epoch:          v.Epoch,
			SourceChannels: channelNames(v.SourceChannels),
			Safety:         candidateSafetyName(v.Safety),
		})
	}
	return out
}

// observeModalities 是 modalities 入参的白名单（返回通道裁剪，非采集决策）。
var observeModalities = map[string]bool{
	"screenshot": true,
	"ax":         true,
	"dom":        true,
	"ocr":        true,
	"network":    true,
}

// argObserveChannels 解析 modalities/channels 等价参数；两者并存取并集。
// 缺省（nil）表示默认 AX+screenshot+DOM。AX 是 BrowserNode 恒必含通道，
// 显式选择其它通道时也会自动加入。
func argObserveChannels(args map[string]any) (map[string]bool, []browsernode.SnapshotChannel, error) {
	selected := map[string]bool{}
	present := false
	for _, param := range []string{"modalities", "channels"} {
		v, ok := args[param]
		if !ok || v == nil {
			continue
		}
		present = true
		list, ok := v.([]any)
		if !ok {
			return nil, nil, badArg(param, "必须是字符串数组")
		}
		for _, item := range list {
			s, ok := item.(string)
			if !ok {
				return nil, nil, badArg(param, "必须是字符串数组")
			}
			if !observeModalities[s] {
				return nil, nil, badArg(param, "含非法通道 %q（可选 screenshot/ax/dom/ocr/network）", s)
			}
			selected[s] = true
		}
	}
	if !present || len(selected) == 0 {
		return nil, nil, nil
	}
	selected["ax"] = true
	channels := make([]browsernode.SnapshotChannel, 0, len(selected))
	for _, name := range []string{"ax", "screenshot", "dom", "ocr", "network"} {
		if selected[name] {
			channels = append(channels, observeChannel(name))
		}
	}
	return selected, channels, nil
}

// observeToolResult 是 observe 的成功 payload。通道字段按 modalities 裁剪
// 后置零值即被 omitempty 省略；candidates 是候选动作列表而非采集通道，
// 恒随 payload 返回。
type observeToolResult struct {
	ScreenshotB64   string                        `json:"screenshot_b64,omitempty"`
	ScreenshotMime  string                        `json:"screenshot_mime,omitempty"`
	AxTree          []axNodePayload               `json:"ax_tree,omitempty"`
	DomSummary      string                        `json:"dom_summary,omitempty"`
	OCR             []ocrTextPayload              `json:"ocr,omitempty"`
	Network         []networkSignalPayload        `json:"network,omitempty"`
	PageState       map[string]any                `json:"page_state"`
	SafeCandidates  []axNodePayload               `json:"safe_candidates"`
	MissingChannels []missingChannelPayload       `json:"missing_channels"`
	Diagnostics     []perceptionDiagnosticPayload `json:"diagnostics"`
	Candidates      []candidatePayload            `json:"candidates,omitempty"`
	TokenCost       uint64                        `json:"token_cost"`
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
	selected, channels, err := argObserveChannels(call.Args)
	if err != nil {
		return nil, err
	}
	if deps.Explore == nil {
		return nil, Errf(CodeUnavailable, "observe 依赖 explore 能力未装配")
	}

	var res *orchestrator.ObserveResult
	if perception, ok := deps.Explore.(PerceptionExploreService); ok {
		res, err = perception.ObserveWithRequest(ctx, session, orchestrator.ObserveRequest{Channels: channels})
	} else if selected == nil {
		// 旧测试/适配器只支持默认 Observe 时保留兼容；显式 channel 不能
		// 伪装为已下发，必须诚实拒绝。
		res, err = deps.Explore.Observe(ctx, session)
	} else {
		return nil, Errf(CodeUnavailable, "observe channels 请求需要可信感知接口")
	}
	if err != nil {
		return nil, err
	}
	if res.NeedsHuman {
		return nil, needsHumanFromObservation(session, res)
	}

	include := func(ch string) bool { return selected == nil || selected[ch] }
	out := observeToolResult{
		PageState:       pageStateProjection(res.PageState),
		SafeCandidates:  axNodePayloads(res.SafeCandidates),
		MissingChannels: missingChannelPayloads(res.MissingChannels),
		Diagnostics:     perceptionDiagnosticPayloads(res.Diagnostics),
		Candidates:      make([]candidatePayload, 0, len(res.Candidates)),
		TokenCost:       res.TokenCost,
	}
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
	if include("ocr") {
		out.OCR = ocrTextPayloads(res.OCR)
	}
	if include("network") {
		out.Network = networkSignalPayloads(res.Network)
	}
	for _, c := range res.Candidates {
		out.Candidates = append(out.Candidates, candidatePayload{
			Action: string(c.Action), Ref: c.Ref, Input: c.Input,
			SnapshotID: c.SnapshotID, Epoch: c.Epoch,
			SourceChannels: channelNames(c.SourceChannels), Safety: candidateSafetyName(c.Safety),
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

// actToolResult 是 act 的成功 payload。Outcome 只投影阶段名称和汇总状态，
// 不暴露逐事件时序、轨迹、输入文本、secretRef 或原始 evidence（I-2/I-5）。
type actToolResult struct {
	StepID string `json:"step_id"`
	// AxTree/DomSummary 保留为包内旧调用兼容，但绝不序列化到工具 payload：
	// 动作后原始 evidence 可能反射刚输入的机密值，Agent 应通过新 observe 获取。
	AxTree          []axNodePayload    `json:"-"`
	DomSummary      string             `json:"-"`
	PageFingerprint string             `json:"page_fingerprint"`
	PageState       map[string]any     `json:"page_state"`
	Outcome         *ActionOutcomeView `json:"outcome,omitempty"`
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
	parsed, err := parseCompleteSemanticActArgs(call.Args)
	if err != nil {
		return nil, err
	}
	if err := validateCompleteActInboundSecrets(actionType, text, secretRef); err != nil {
		return nil, err
	}
	// 白名单和 I-5 守卫均在本 inbound 通过后才显式批准。共享 executor 对
	// nil/false 均 fail closed；新调用路径不得依赖 orchestrator 的旧兼容默认。
	policyApproved := parsed.PolicyApproved

	res, err := deps.Explore.Act(ctx, session, orchestrator.ActRequest{
		ActionID:           parsed.ActionID,
		Action:             actionType,
		Intent:             intent,
		ExpectedSnapshotID: parsed.SnapshotID,
		ExpectedEpoch:      parsed.Epoch,
		DeadlineUnixMS:     parsed.DeadlineUnixMS,
		WaitPolicy:         parsed.WaitPolicy,
		Postcondition:      parsed.Postcondition,
		RequireFocus:       parsed.RequireFocus,
		Focused:            parsed.Focused,
		Importance:         parsed.Importance,
		PolicyApproved:     &policyApproved,
		TargetRef:          ref,
		Text:               text,
		SecretRef:          secretRef,
		URL:                url,
		Option:             parsed.LegacyOption,
		Delta:              int(parsed.LegacyDelta),
		Condition:          condition,
		TimeoutMS:          int(timeoutMS),
		Select:             parsed.Select,
		Scroll:             parsed.Scroll,
	})
	if res != nil {
		// Driver 的最终 TOCTOU 门禁可能比共享 executor 更晚拒绝动作；这类
		// outcome 未必自带 PageState，但 orchestrator 仍持有最近可信 lease。
		// 在统一 mapper 前补入只读状态，Agent 才能可靠决定重观察或停止。
		res.Outcome = actionOutcomeWithPageState(res.Outcome, res.PageState)
	}
	if err != nil {
		if res != nil {
			if mapped := ActionToolError(session, res.Outcome); mapped != nil {
				return nil, mapped
			}
		}
		return nil, err
	}
	if mapped := ActionToolError(session, res.Outcome); mapped != nil {
		return nil, mapped
	}
	state := res.PageState
	if state == nil && res.Outcome != nil {
		state = res.Outcome.GetPageState()
	}
	return actToolResult{
		StepID:          res.StepID,
		AxTree:          axNodePayloads(res.AxTree),
		DomSummary:      res.DomSummary,
		PageFingerprint: res.PageFingerprint,
		PageState:       actionPageStateProjection(state),
		Outcome:         ProjectActionOutcome(res.Outcome),
	}, nil
}

func actionOutcomeWithPageState(outcome *browsernode.ActionOutcome, state *browsernode.PageState) *browsernode.ActionOutcome {
	if outcome == nil || state == nil || outcome.GetPageState() != nil {
		return outcome
	}
	cloned := proto.Clone(outcome).(*browsernode.ActionOutcome)
	cloned.PageState = proto.Clone(state).(*browsernode.PageState)
	if cloned.GetObservedEpoch() == 0 {
		cloned.ObservedEpoch = state.GetEpoch()
	}
	return cloned
}

// extractToolResult 是 extract 的成功 payload。
type extractToolResult struct {
	StepID      string                        `json:"step_id"`
	Data        any                           `json:"data"`
	Status      string                        `json:"status"`
	Diagnostics []extractionDiagnosticPayload `json:"diagnostics"`
	Provenance  []fieldProvenancePayload      `json:"provenance"`
	PageState   map[string]any                `json:"page_state"`
	TokenCost   uint64                        `json:"token_cost"`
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
	resultType, err := argString(call.Args, "result_type")
	if err != nil {
		return nil, err
	}
	if resultType == "" {
		resultType = "object"
	}
	if resultType != "object" && resultType != "list" {
		return nil, badArg("result_type", "仅支持 object/list")
	}
	snapshotID, err := argString(call.Args, "snapshot_id")
	if err != nil {
		return nil, err
	}
	epoch, err := argInt64(call.Args, "epoch")
	if err != nil {
		return nil, err
	}
	if epoch < 0 {
		return nil, badArg("epoch", "不能为负数")
	}
	if (snapshotID == "") != (epoch == 0) {
		return nil, badArg("snapshot_id", "必须与 epoch 同时提供")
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
		Intent: intent, Schema: schema, Scope: scope, ResultType: resultType,
		SnapshotID: snapshotID, Epoch: uint64(epoch),
	})
	if err != nil {
		return nil, err
	}
	out := extractToolResult{
		StepID: res.StepID, Data: res.Data, Status: extractionStatusName(res.Status),
		Diagnostics: extractionDiagnosticPayloads(res.Diagnostics),
		Provenance:  fieldProvenancePayloads(res.Provenance),
		PageState:   pageStateProjection(res.PageState), TokenCost: res.TokenCost,
	}
	if res.Status != browsernode.ExtractionStatus_EXTRACTION_STATUS_SUCCEEDED {
		return nil, extractionToolError(session, res, out)
	}
	if blocked, reason := projectionNeedsHuman(res.PageState); blocked {
		return nil, &ToolError{
			Code: CodeNeedsHuman, Message: fmt.Sprintf("页面状态阻断，需要人工处理: %s", reason),
			RunID: session, SessionID: session, Reason: semanticPerceptionReason(reason, nil, res.PageState),
			SnapshotID: res.PageState.GetSnapshotId(), Epoch: res.PageState.GetEpoch(),
			Details: []map[string]any{{
				"page_state": out.PageState, "diagnostics": out.Diagnostics,
				"provenance": out.Provenance, "token_cost": out.TokenCost,
			}},
		}
	}
	return out, nil
}

func extractionToolError(session string, res *orchestrator.ExtractCallResult, out extractToolResult) *ToolError {
	code := CodeExtractionFailed
	reason := "extraction_failed"
	if len(res.Diagnostics) > 0 && res.Diagnostics[0] != nil {
		code = extractionDiagnosticCode(res.Diagnostics[0].GetCode())
		reason = extractionDiagnosticName(res.Diagnostics[0].GetCode())
	}
	return &ToolError{
		Code: code, Message: fmt.Sprintf("确定性抽取失败: %s", reason),
		RunID: session, SessionID: session, Reason: reason,
		SnapshotID: res.PageState.GetSnapshotId(), Epoch: res.PageState.GetEpoch(),
		Details: []map[string]any{{
			"data": out.Data, "status": out.Status, "page_state": out.PageState,
			"diagnostics": out.Diagnostics, "provenance": out.Provenance, "token_cost": out.TokenCost,
		}},
	}
}

func extractionDiagnosticCode(value browsernode.ExtractionDiagnosticCode) Code {
	switch value {
	case browsernode.ExtractionDiagnosticCode_EXTRACTION_DIAGNOSTIC_CODE_REQUIRED_FIELD_MISSING:
		return CodeRequiredFieldMissing
	case browsernode.ExtractionDiagnosticCode_EXTRACTION_DIAGNOSTIC_CODE_TYPE_CONVERSION_FAILED:
		return CodeTypeConversionFailed
	case browsernode.ExtractionDiagnosticCode_EXTRACTION_DIAGNOSTIC_CODE_SCHEMA_UNSUPPORTED:
		return CodeSchemaUnsupported
	case browsernode.ExtractionDiagnosticCode_EXTRACTION_DIAGNOSTIC_CODE_DOM_MISSING:
		return CodeDOMMissing
	case browsernode.ExtractionDiagnosticCode_EXTRACTION_DIAGNOSTIC_CODE_SNAPSHOT_UNSTABLE:
		return CodeSnapshotUnstable
	case browsernode.ExtractionDiagnosticCode_EXTRACTION_DIAGNOSTIC_CODE_STALE_SNAPSHOT:
		return CodeStaleSnapshot
	case browsernode.ExtractionDiagnosticCode_EXTRACTION_DIAGNOSTIC_CODE_SIZE_LIMIT:
		return CodeSizeLimit
	default:
		return CodeExtractionFailed
	}
}

type missingChannelPayload struct {
	Channel      string `json:"channel"`
	Availability string `json:"availability"`
	ErrorCode    string `json:"error_code,omitempty"`
}

type ocrTextPayload struct {
	Text       string     `json:"text"`
	Box        boxPayload `json:"box"`
	SnapshotID string     `json:"snapshot_id"`
	Epoch      uint64     `json:"epoch"`
}

type networkSignalPayload struct {
	URL         string `json:"url"`
	Kind        string `json:"kind"`
	Phase       string `json:"phase"`
	Method      string `json:"method,omitempty"`
	Status      uint32 `json:"status,omitempty"`
	RequestID   string `json:"request_id,omitempty"`
	TimestampMS int64  `json:"timestamp_ms,omitempty"`
	SnapshotID  string `json:"snapshot_id"`
	Epoch       uint64 `json:"epoch"`
}

type perceptionDiagnosticPayload struct {
	Code    string `json:"code"`
	Channel string `json:"channel,omitempty"`
}

type extractionDiagnosticPayload struct {
	Code      string `json:"code"`
	FieldPath string `json:"field_path,omitempty"`
	Message   string `json:"message,omitempty"`
}

type fieldProvenancePayload struct {
	FieldPath     string `json:"field_path"`
	SourceLocator string `json:"source_locator,omitempty"`
	Ref           int64  `json:"ref,omitempty"`
	SourceChannel string `json:"source_channel"`
	SourceKind    string `json:"source_kind"`
	Attribute     string `json:"attribute,omitempty"`
	Conversion    string `json:"conversion,omitempty"`
	SnapshotID    string `json:"snapshot_id"`
	Epoch         uint64 `json:"epoch"`
}

func missingChannelPayloads(items []sensing.MissingChannel) []missingChannelPayload {
	out := make([]missingChannelPayload, 0, len(items))
	for _, item := range items {
		out = append(out, missingChannelPayload{Channel: channelName(item.Channel), Availability: availabilityName(item.Availability), ErrorCode: item.ErrorCode})
	}
	return out
}

func perceptionDiagnosticPayloads(items []sensing.PerceptionDiagnostic) []perceptionDiagnosticPayload {
	out := make([]perceptionDiagnosticPayload, 0, len(items))
	for _, item := range items {
		out = append(out, perceptionDiagnosticPayload{Code: item.Code, Channel: channelName(item.Channel)})
	}
	return out
}

func ocrTextPayloads(items []*browsernode.OcrText) []ocrTextPayload {
	out := make([]ocrTextPayload, 0, len(items))
	for _, item := range items {
		if item == nil {
			continue
		}
		box := item.GetBox()
		out = append(out, ocrTextPayload{
			Text:       item.GetText(),
			Box:        boxPayload{X: box.GetX(), Y: box.GetY(), W: box.GetWidth(), H: box.GetHeight()},
			SnapshotID: item.GetSnapshotId(), Epoch: item.GetEpoch(),
		})
	}
	return out
}

func networkSignalPayloads(items []*browsernode.NetworkSignal) []networkSignalPayload {
	out := make([]networkSignalPayload, 0, len(items))
	for _, item := range items {
		if item == nil {
			continue
		}
		out = append(out, networkSignalPayload{
			URL: item.GetUrl(), Kind: item.GetKind(), Phase: networkPhaseName(item.GetPhase()),
			Method: item.GetMethod(), Status: item.GetStatus(), RequestID: item.GetRequestId(), TimestampMS: item.GetTimestampMs(),
			SnapshotID: item.GetSnapshotId(), Epoch: item.GetEpoch(),
		})
	}
	return out
}

func extractionDiagnosticPayloads(items []*browsernode.ExtractionDiagnostic) []extractionDiagnosticPayload {
	out := make([]extractionDiagnosticPayload, 0, len(items))
	for _, item := range items {
		if item == nil {
			continue
		}
		out = append(out, extractionDiagnosticPayload{
			Code: extractionDiagnosticName(item.GetCode()), FieldPath: item.GetFieldPath(), Message: item.GetMessage(),
		})
	}
	return out
}

func fieldProvenancePayloads(items []*browsernode.FieldProvenance) []fieldProvenancePayload {
	out := make([]fieldProvenancePayload, 0, len(items))
	for _, item := range items {
		if item == nil {
			continue
		}
		out = append(out, fieldProvenancePayload{
			FieldPath: item.GetFieldPath(), SourceLocator: item.GetSourceLocator(), Ref: item.GetRef().GetId(),
			SourceChannel: channelName(item.GetSourceChannel()), SourceKind: extractionSourceName(item.GetSourceKind()),
			Attribute: item.GetAttribute(), Conversion: item.GetConversion(), SnapshotID: item.GetSnapshotId(), Epoch: item.GetEpoch(),
		})
	}
	return out
}

func pageStateProjection(state *browsernode.PageState) map[string]any {
	if state == nil {
		return map[string]any{"status": "unknown", "blocked": true, "primary_reason": "unknown"}
	}
	raw, err := (protojson.MarshalOptions{UseProtoNames: true}).Marshal(state)
	if err != nil {
		return map[string]any{"status": "unknown", "blocked": true, "primary_reason": "projection_error"}
	}
	out := map[string]any{}
	if err := json.Unmarshal(raw, &out); err != nil {
		return map[string]any{"status": "unknown", "blocked": true, "primary_reason": "projection_error"}
	}
	// protojson 默认输出 PAGE_STATE_STATUS_READY 这类内部枚举全名；工具面其余
	// 枚举均投影为小写稳定语义名，PageState 也必须保持同一外部契约。
	out["status"] = pageStateStatusName(state.GetStatus())
	return out
}

func pageStateStatusName(value browsernode.PageStateStatus) string {
	return strings.TrimPrefix(strings.ToLower(value.String()), "page_state_status_")
}

func projectionNeedsHuman(state *browsernode.PageState) (bool, string) {
	if state != nil && !state.GetBlocked() && state.GetStatus() == browsernode.PageStateStatus_PAGE_STATE_STATUS_READY {
		return false, ""
	}
	reason := "unknown"
	if state != nil && state.GetPrimaryReason() != "" {
		reason = state.GetPrimaryReason()
	}
	return true, reason
}

func needsHumanFromObservation(runID string, res *orchestrator.ObserveResult) *ToolError {
	reason := semanticPerceptionReason(res.Reason, res.MissingChannels, res.PageState)
	detail := map[string]any{
		"page_state":       pageStateProjection(res.PageState),
		"safe_candidates":  axNodePayloads(res.SafeCandidates),
		"missing_channels": missingChannelPayloads(res.MissingChannels),
		"diagnostics":      perceptionDiagnosticPayloads(res.Diagnostics),
		"token_cost":       res.TokenCost,
	}
	err := &ToolError{
		Code: CodeNeedsHuman, Message: fmt.Sprintf("页面状态阻断，需要人工处理: %s", reason),
		RunID: runID, SessionID: runID, Reason: reason, Details: []map[string]any{detail},
	}
	if res.PageState != nil {
		err.SnapshotID = res.PageState.GetSnapshotId()
		err.Epoch = res.PageState.GetEpoch()
	}
	return err
}

func semanticPerceptionReason(reason string, missing []sensing.MissingChannel, state *browsernode.PageState) string {
	if reason == "conflict" {
		return "multimodal_conflict"
	}
	if reason != "" && reason != "unknown" {
		return reason
	}
	if state != nil && len(state.GetConflicts()) > 0 {
		return "multimodal_conflict"
	}
	if len(missing) > 0 {
		return "channel_missing"
	}
	return "unknown"
}

func observeChannel(name string) browsernode.SnapshotChannel {
	switch name {
	case "screenshot":
		return browsernode.SnapshotChannel_SNAPSHOT_CHANNEL_SCREENSHOT
	case "dom":
		return browsernode.SnapshotChannel_SNAPSHOT_CHANNEL_DOM_SUMMARY
	case "ocr":
		return browsernode.SnapshotChannel_SNAPSHOT_CHANNEL_OCR
	case "network":
		return browsernode.SnapshotChannel_SNAPSHOT_CHANNEL_NETWORK
	default:
		return browsernode.SnapshotChannel_SNAPSHOT_CHANNEL_AX_TREE
	}
}

func channelNames(channels []browsernode.SnapshotChannel) []string {
	out := make([]string, 0, len(channels))
	for _, channel := range channels {
		out = append(out, channelName(channel))
	}
	return out
}

func channelName(channel browsernode.SnapshotChannel) string {
	if channel == browsernode.SnapshotChannel_SNAPSHOT_CHANNEL_UNSPECIFIED {
		return ""
	}
	return strings.TrimPrefix(strings.ToLower(channel.String()), "snapshot_channel_")
}

func availabilityName(value browsernode.SnapshotChannelAvailability) string {
	return strings.TrimPrefix(strings.ToLower(value.String()), "snapshot_channel_availability_")
}

func candidateSafetyName(value browsernode.CandidateSafety) string {
	return strings.TrimPrefix(strings.ToLower(value.String()), "candidate_safety_")
}

func extractionStatusName(value browsernode.ExtractionStatus) string {
	return strings.TrimPrefix(strings.ToLower(value.String()), "extraction_status_")
}

func extractionDiagnosticName(value browsernode.ExtractionDiagnosticCode) string {
	return strings.TrimPrefix(strings.ToLower(value.String()), "extraction_diagnostic_code_")
}

func extractionSourceName(value browsernode.ExtractionSourceKind) string {
	return strings.TrimPrefix(strings.ToLower(value.String()), "extraction_source_kind_")
}

func networkPhaseName(value browsernode.NetworkSignal_Phase) string {
	return strings.TrimPrefix(strings.ToLower(value.String()), "phase_")
}
