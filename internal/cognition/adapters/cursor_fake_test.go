// cursor_fake_test.go 提供 Cursor 回调适配器测试用的 fake 会话与会话源
// （tasks 5.1：真实会话表 gate 在 M5 mcp-agent-interface，本 change 全部
// 功能与测试以 fake 会话交付）。fake 只实现 adapters 包冻结的
// CallbackSession/CallbackSessionSource 接口面，零网络零 LLM。
package adapters

import (
	"context"
	"strings"
	"sync"
	"time"

	"github.com/WW-AI-Lab/Agent-RPA/internal/cognition"
)

// fakeCallbackSession 是可配置的在场会话 fake：记录收到的 CallbackRequest
// 供 prompt/预算断言，行为（应答/错误/延迟/阻塞/能力声明）经字段配置。
type fakeCallbackSession struct {
	// supports 是 SupportsCallback 的返回值：false 模拟发起客户端未声明
	// 反向认知请求能力的场景。
	supports bool
	// answer 按收到的请求构造应答；nil 且 err 为 nil 时用例配置错误，
	// 直接 panic 暴露而非静默返回空应答。
	answer func(req CallbackRequest) *CallbackResponse
	// err 非 nil 时 Callback 返回该错误（模拟会话侧传输/执行失败）。
	err error
	// delay 为 Callback 注入延迟，期间 select ctx.Done()——用于验证进行中
	// 的取消能被及时响应，而非只在入口检查一次。
	delay time.Duration
	// block 为 true 时 Callback 一直阻塞到 ctx 取消（取消响应用例专用）。
	block bool

	mu       sync.Mutex
	requests []CallbackRequest
}

var _ CallbackSession = (*fakeCallbackSession)(nil)

func (s *fakeCallbackSession) SupportsCallback() bool { return s.supports }

func (s *fakeCallbackSession) Callback(ctx context.Context, req CallbackRequest) (*CallbackResponse, error) {
	s.mu.Lock()
	s.requests = append(s.requests, req)
	s.mu.Unlock()

	if s.block {
		<-ctx.Done()
		return nil, ctx.Err()
	}
	if s.delay > 0 {
		timer := time.NewTimer(s.delay)
		defer timer.Stop()
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-timer.C:
		}
	}
	if s.err != nil {
		return nil, s.err
	}
	return s.answer(req), nil
}

// Requests 返回收到请求的快照副本。
func (s *fakeCallbackSession) Requests() []CallbackRequest {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]CallbackRequest(nil), s.requests...)
}

// fakeSessionSource 按 run_id 精确命中；wildcard 非 nil 时任意 run_id 都
// 返回该在场会话——契约套件的固定 runID（run-contract/run-cancel）经此覆盖。
type fakeSessionSource struct {
	byRun    map[string]CallbackSession
	wildcard CallbackSession
}

var _ CallbackSessionSource = (*fakeSessionSource)(nil)

func (s *fakeSessionSource) CallbackSessionForRun(runID string) (CallbackSession, bool) {
	if sess, ok := s.byRun[runID]; ok {
		return sess, true
	}
	if s.wildcard != nil {
		return s.wildcard, true
	}
	return nil, false
}

// wireAnswers 是六种 return_schema 的合法 wire 形状样本（与 codec_decode.go
// 的严格解码 key 一致），fake 会话据此扮演"能给出结构化答案的 Agent"。
var wireAnswers = map[cognition.ReturnSchema]string{
	cognition.SchemaSubTasks:            `{"items":[{"id":"t1","goal":"open the product page"}]}`,
	cognition.SchemaActionDecision:      `{"action":{"kind":"click","target_ref":"#submit","value":"","is_write_action":false},"rationale":"submit is the only actionable candidate"}`,
	cognition.SchemaLocatorBundle:       `{"locators":[{"strategy":"css","value":"#x","confidence":0.9}]}`,
	cognition.SchemaActionGraphPatch:    `{"ops":[{"op":"replace","step_idx":1,"action":{"kind":"click","target_ref":"#next","value":"","is_write_action":false}}]}`,
	cognition.SchemaVerdictWithReason:   `{"pass":true,"reason":"order confirmation visible"}`,
	cognition.SchemaNamingAndAssertions: `{"skill_name":"search-and-compare","parameter_names":["keyword"],"assertions":[{"kind":"url","target":"location","expect":"/results"}]}`,
}

// fakeSessionModel 与 fakeSessionUsage 是 fake 会话实报的模型与用量：
// 非零值才能区分"透传了实报值"与"实现恰好返回零值"。
const fakeSessionModel = "cursor-agent"

var fakeSessionUsage = cognition.TokenUsage{InputTokens: 42, OutputTokens: 7}

// newAutoAnswerSession 返回按 prompt 中 return_schema 声明自动应答合法
// wire JSON 的在场会话。从 prompt 反推 schema 而非另开旁路传参：fake 只
// 看得到 CallbackRequest 冻结接口面，恰好这也顺带断言了渲染产物确实携带
// return_schema 声明。
func newAutoAnswerSession() *fakeCallbackSession {
	return &fakeCallbackSession{
		supports: true,
		answer: func(req CallbackRequest) *CallbackResponse {
			for schema, body := range wireAnswers {
				if strings.Contains(req.Prompt, "## Return schema: "+string(schema)+"\n") {
					return &CallbackResponse{
						Text:         body,
						Model:        fakeSessionModel,
						InputTokens:  fakeSessionUsage.InputTokens,
						OutputTokens: fakeSessionUsage.OutputTokens,
					}
				}
			}
			// prompt 缺 schema 声明属渲染契约被破坏，返回必被严格解码
			// 拒绝的空对象让用例立即暴露。
			return &CallbackResponse{Text: "{}", Model: fakeSessionModel}
		},
	}
}
