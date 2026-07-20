// extract.go 实现 extract 原语（explore-record-crystallize 任务 2.4）：
// 按调用方 schema 经 BrowserNode.Extract 确定性抽取结构化数据（定位+取值，
// 零 LLM），字段定位与 schema 即时进录制，作为结晶期 extract 节点原料。
package orchestrator

import (
	"context"
	"encoding/json"
	"fmt"
	"sort"

	browsernode "github.com/WW-AI-Lab/Agent-RPA/api/proto"
	"github.com/WW-AI-Lab/Agent-RPA/internal/recorder"
	"github.com/WW-AI-Lab/Agent-RPA/internal/sensing"
	"github.com/WW-AI-Lab/Agent-RPA/pkg/skillpkg"
)

// ExtractCallRequest 是 extract 原语请求：字段 schema 复用 skill-package 的
// ExtractField（字段名→定位/类型/可选正则），保证录制原料与技能包契约不漂移。
type ExtractCallRequest struct {
	// StepID 缺省时由 Run 自增生成。
	StepID string
	Intent string
	Schema map[string]skillpkg.ExtractField
	// Scope 可选：限定抽取的容器作用域（定位表达）。
	Scope string
	// ResultType 可选 object/list，缺省 object。list 把 Schema 解释为每个
	// 容器项的字段定义，Scope 是列表项容器 CSS selector。
	ResultType string
	// SnapshotID/Epoch 可显式指定 observe 返回的快照。两者均缺省时
	// 绑定 Run 最近一次可验证快照；driver 仍是 epoch 单一权威。
	SnapshotID string
	Epoch      uint64
}

// ExtractCallResult 是按 schema 抽取的结构化数据。
type ExtractCallResult struct {
	StepID      string
	Data        any
	Status      browsernode.ExtractionStatus
	Diagnostics []*browsernode.ExtractionDiagnostic
	Provenance  []*browsernode.FieldProvenance
	PageState   *browsernode.PageState
	// TokenCost 冻结为 0：extract 只调用 BrowserNode 及纯规则归一化。
	TokenCost uint64
}

// extractionDSL* 是传给 driver 的 version 1 受限线格式。调用方继续复用
// skillpkg.ExtractField；orchestrator 只做确定性、可审计的语法投影。
type extractionDSL struct {
	Version string                     `json:"version"`
	Type    string                     `json:"type"`
	Scope   string                     `json:"scope,omitempty"`
	Fields  map[string]extractionField `json:"fields,omitempty"`
	Items   *extractionObject          `json:"items,omitempty"`
}

type extractionObject struct {
	Type   string                     `json:"type"`
	Fields map[string]extractionField `json:"fields"`
}

type extractionField struct {
	Type      string `json:"type"`
	Scope     string `json:"scope,omitempty"`
	Text      bool   `json:"text,omitempty"`
	Attribute string `json:"attribute,omitempty"`
	Regex     string `json:"regex,omitempty"`
	Required  bool   `json:"required,omitempty"`
}

// Extract 执行 schema 抽取并即时录制（recorder spec：抽取动作记录字段 schema）。
func (s *ExploreService) Extract(ctx context.Context, runID string, req ExtractCallRequest) (*ExtractCallResult, error) {
	if len(req.Schema) == 0 {
		return nil, fmt.Errorf("orchestrator: extract 缺少字段 schema")
	}

	run, err := s.get(runID)
	if err != nil {
		return nil, err
	}
	run.mu.Lock()
	defer run.mu.Unlock()
	if run.state != RunActive {
		return nil, fmt.Errorf("orchestrator: run %s 处于 %s 状态，不能 extract", runID, run.state)
	}

	stepID := req.StepID
	if stepID == "" {
		stepID = run.nextStepID()
	}

	resultType := req.ResultType
	if resultType == "" {
		resultType = "object"
	}
	payload, err := marshalExtractionDSL(resultType, req.Scope, req.Schema)
	if err != nil {
		return nil, fmt.Errorf("orchestrator: 构造抽取 schema 失败: %w", err)
	}
	snapshotID, epoch, err := run.resolveExtractionBinding(ctx, req.SnapshotID, req.Epoch)
	if err != nil {
		return nil, err
	}
	extractReq := &browsernode.ExtractRequest{
		Session:    run.session,
		Page:       run.page,
		Schema:     string(payload),
		SnapshotId: snapshotID,
		Epoch:      epoch,
	}
	rawResp, err := run.client.Extract(ctx, extractReq)
	if err != nil {
		return nil, fmt.Errorf("orchestrator: 抽取执行失败: %w", err)
	}
	resp := sensing.NormalizeExtractionResponse(extractReq, rawResp)

	var data any
	if raw := resp.GetData().GetJson(); raw != "" {
		if err := json.Unmarshal([]byte(raw), &data); err != nil {
			return nil, fmt.Errorf("orchestrator: 抽取结果不是合法 JSON: %w", err)
		}
	}

	// OutputFields 排序：步间数据流引用（${steps.<id>.out.*}）的依据必须与
	// map 遍历顺序无关。
	fields := make([]string, 0, len(req.Schema))
	for name := range req.Schema {
		fields = append(fields, name)
	}
	sort.Strings(fields)

	// 非空结果字段产 nonempty 断言候选（recorder spec：抽取步采集非空断言）。
	var asserts []recorder.AssertionCandidate
	objectData, _ := data.(map[string]any)
	for _, name := range fields {
		if nonemptyValue(objectData[name]) {
			asserts = append(asserts, recorder.NonemptyAssertion(name))
		}
	}

	entry := recorder.Entry{
		StepID:            stepID,
		Action:            recorder.ActionExtract,
		Intent:            req.Intent,
		ExtractResultType: resultType,
		ExtractScope:      req.Scope,
		ExtractSchema:     req.Schema,
		ExtractSnapshotID: resp.GetPageState().GetSnapshotId(),
		ExtractEpoch:      resp.GetPageState().GetEpoch(),
		ExtractProvenance: recorderExtractionProvenance(resp.GetProvenance()),
		OutputFields:      fields,
		Assertions:        asserts,
	}
	if err := run.trace.Append(entry); err != nil {
		return nil, fmt.Errorf("orchestrator: 录制条目追加失败: %w", err)
	}

	return &ExtractCallResult{
		StepID:      stepID,
		Data:        data,
		Status:      resp.GetStatus(),
		Diagnostics: append([]*browsernode.ExtractionDiagnostic(nil), resp.GetDiagnostics()...),
		Provenance:  append([]*browsernode.FieldProvenance(nil), resp.GetProvenance()...),
		PageState:   clonePageState(resp.GetPageState()),
		TokenCost:   0,
	}, nil
}

func marshalExtractionDSL(resultType, scope string, schema map[string]skillpkg.ExtractField) ([]byte, error) {
	if resultType != "object" && resultType != "list" {
		return nil, fmt.Errorf("result_type %q 不受支持（仅 object/list）", resultType)
	}
	if resultType == "list" && scope == "" {
		return nil, fmt.Errorf("list extraction 必须提供 scope")
	}
	fields := make(map[string]extractionField, len(schema))
	for name, field := range schema {
		if field.Locator.Kind != skillpkg.LocatorCSS {
			return nil, fmt.Errorf("字段 %q 的 locator kind %q 不受受限 DSL 支持（仅 css）", name, field.Locator.Kind)
		}
		typeName, err := extractionScalarType(field.Type)
		if err != nil {
			return nil, fmt.Errorf("字段 %q: %w", name, err)
		}
		scopeValue := field.Locator.Value
		if field.Locator.Scope != "" {
			scopeValue = field.Locator.Scope + " " + scopeValue
		}
		wire := extractionField{
			Type: typeName, Scope: scopeValue, Regex: field.Regex, Required: field.Required,
		}
		if field.Attr == "" {
			wire.Text = true
		} else {
			wire.Attribute = field.Attr
		}
		fields[name] = wire
	}
	wire := extractionDSL{Version: "1", Type: resultType, Scope: scope}
	if resultType == "list" {
		wire.Items = &extractionObject{Type: "object", Fields: fields}
	} else {
		wire.Fields = fields
	}
	return json.Marshal(wire)
}

func extractionScalarType(value string) (string, error) {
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

// resolveExtractionBinding 决定 extract 的不可变快照身份。旧调用方未显式
// 传入身份时，优先复用最近 observe/act 状态；若尚未观察，先做一次
// 默认感知快照。控制面不生成 snapshot_id/epoch，只消费 driver 事实。
// 调用方须持有 run.mu。
func (r *exploreRun) resolveExtractionBinding(ctx context.Context, snapshotID string, epoch uint64) (string, uint64, error) {
	if (snapshotID == "") != (epoch == 0) {
		return "", 0, fmt.Errorf("orchestrator: extract 的 snapshot_id 与 epoch 必须同时提供")
	}
	if snapshotID != "" {
		return snapshotID, epoch, nil
	}
	if state := r.latestPageState; state != nil && state.GetSnapshotId() != "" && state.GetEpoch() != 0 {
		return state.GetSnapshotId(), state.GetEpoch(), nil
	}

	snapshotReq, snapshotResp, err := r.snapshotResponse(ctx, defaultObserveChannels, nil)
	if err != nil {
		return "", 0, fmt.Errorf("orchestrator: extract 前采集页面状态失败: %w", err)
	}
	evaluation := sensing.EvaluateSnapshot(snapshotReq, snapshotResp, sensing.EvaluationOptions{})
	r.rememberPageState(evaluation.PageState)
	return evaluation.PageState.GetSnapshotId(), evaluation.PageState.GetEpoch(), nil
}

func recorderExtractionProvenance(items []*browsernode.FieldProvenance) []recorder.ExtractionProvenance {
	out := make([]recorder.ExtractionProvenance, 0, len(items))
	for _, item := range items {
		if item == nil {
			continue
		}
		out = append(out, recorder.ExtractionProvenance{
			SchemaPointer: item.GetFieldPath(),
			SourceLocator: item.GetSourceLocator(),
			Ref:           item.GetRef().GetId(),
			SourceChannel: item.GetSourceChannel().String(),
			SourceKind:    item.GetSourceKind().String(),
			Attribute:     item.GetAttribute(),
			Conversion:    item.GetConversion(),
			SnapshotID:    item.GetSnapshotId(),
			Epoch:         item.GetEpoch(),
		})
	}
	return out
}

// nonemptyValue 判定抽取字段值是否非空（nonempty 断言候选的采集判据）。
func nonemptyValue(v any) bool {
	switch t := v.(type) {
	case nil:
		return false
	case string:
		return t != ""
	case []any:
		return len(t) > 0
	case map[string]any:
		return len(t) > 0
	default:
		return true
	}
}
