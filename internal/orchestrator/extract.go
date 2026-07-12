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
}

// ExtractCallResult 是按 schema 抽取的结构化数据。
type ExtractCallResult struct {
	StepID string
	Data   map[string]any
}

// extractPayload 是传给驱动的 schema 线格式。json.Marshal 对 map key 排序，
// 同一 schema 产同一线格式（确定性）。
type extractPayload struct {
	Scope  string                           `json:"scope,omitempty"`
	Fields map[string]skillpkg.ExtractField `json:"fields"`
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

	payload, err := json.Marshal(extractPayload{Scope: req.Scope, Fields: req.Schema})
	if err != nil {
		return nil, fmt.Errorf("orchestrator: 序列化抽取 schema 失败: %w", err)
	}
	resp, err := run.client.Extract(ctx, &browsernode.ExtractRequest{
		Session: run.session,
		Page:    run.page,
		Schema:  string(payload),
	})
	if err != nil {
		return nil, fmt.Errorf("orchestrator: 抽取执行失败: %w", err)
	}

	data := map[string]any{}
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
	for _, name := range fields {
		if nonemptyValue(data[name]) {
			asserts = append(asserts, recorder.NonemptyAssertion(name))
		}
	}

	entry := recorder.Entry{
		StepID:        stepID,
		Action:        recorder.ActionExtract,
		Intent:        req.Intent,
		ExtractSchema: req.Schema,
		OutputFields:  fields,
		Assertions:    asserts,
	}
	if err := run.trace.Append(entry); err != nil {
		return nil, fmt.Errorf("orchestrator: 录制条目追加失败: %w", err)
	}

	return &ExtractCallResult{StepID: stepID, Data: data}, nil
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
