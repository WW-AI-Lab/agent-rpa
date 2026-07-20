// runcontext.go 实现回放运行期状态 RunContext（tasks 1.1，design「Boundaries
// and Ownership」）：绑定变量、迭代变量、步输出、抽取累积、token_cost、断言
// 结果与机密内存全部由进程内 RunContext 拥有，回放结束即释放且机密清零（I-5）。
// 跨回放实例互不共享 RunContext；单次回放内顺序执行，无并发访问。
package interpreter

import (
	"encoding/json"
	"strings"

	browsernode "github.com/WW-AI-Lab/Agent-RPA/api/proto"
	"github.com/WW-AI-Lab/Agent-RPA/pkg/skillpkg"
	"google.golang.org/protobuf/proto"
)

// Secret 包装机密明文（I-5）：任何格式化/序列化出口（String/GoString/JSON）
// 只输出 %vault:...% 占位；明文只经 Reveal 在传输边界或断言比对时消费。
// 明文以 []byte 存放以便 Close 时清零（Go 字符串不可变，[]byte 是可清零的
// 最深防线；Reveal 产生的临时副本生命周期由调用方约束在单次调用内）。
type Secret struct {
	ref   string
	value []byte
}

// Ref 返回 %vault:...% 占位。
func (s *Secret) Ref() string { return s.ref }

// Reveal 返回机密明文。仅供传输边界（contract oneof secret_ref 不可用时）
// 与断言比对消费；禁止进入日志、报告、产出。
func (s *Secret) Reveal() string { return string(s.value) }

// String/GoString/MarshalJSON 用值接收者：Secret 值形态（*sec 解引用后）的
// 方法集不含指针接收者方法，指针接收者会让 fmt %s/%v 回退到原始结构打印、
// 泄漏明文字节。值接收者让值与指针两种形态的一切出口都只见占位（I-5）。
func (s Secret) String() string   { return s.ref }
func (s Secret) GoString() string { return s.ref }

// MarshalJSON 保证机密被意外序列化时只见占位。
func (s Secret) MarshalJSON() ([]byte, error) { return json.Marshal(s.ref) }

func (s *Secret) zero() {
	for i := range s.value {
		s.value[i] = 0
	}
	s.value = nil
}

// NodeStatus 是节点执行结局（journal 记录用）。
type NodeStatus string

const (
	NodeStatusOK      NodeStatus = "ok"
	NodeStatusSkipped NodeStatus = "skipped"
	NodeStatusHealed  NodeStatus = "healed"
	NodeStatusFailed  NodeStatus = "failed"
)

// LocatorAttempt 记录一次定位器尝试（失败报告的"尝试过的定位器"原料）。
type LocatorAttempt struct {
	Kind  skillpkg.LocatorKind
	Value string
	Rank  float64
	Hit   bool
}

// AssertionOutcome 记录一次断言判定；Expr 已脱敏（只见占位）。
type AssertionOutcome struct {
	Kind   skillpkg.AssertionKind
	Expr   string
	Passed bool
	OnFail skillpkg.OnFail
}

// NodeRecord 是单节点执行档案：命中定位器、断言判定、结局。供影子回放失败
// 报告与后续 M4 审计消费（design「Quality Attributes」可观测性）。
type NodeRecord struct {
	NodeID          string
	Type            skillpkg.NodeType
	Intent          string
	LocatorAttempts []LocatorAttempt
	Assertions      []AssertionOutcome
	ActionOutcome   *browsernode.ActionOutcome
	Status          NodeStatus
}

// RunContext 是单次回放的运行期状态容器。所有字段进程内持有，不落任何
// 持久化（RUN/HEAL_EVENT 持久化属 M4 orchestration-governance）。
type RunContext struct {
	inputs   map[string]any
	secrets  map[string]*Secret
	loopVars map[string]any
	stepOut  map[string]map[string]any
	outputs  map[string]any

	tokenCost int64
	journal   []NodeRecord
	cur       *NodeRecord
	closed    bool
}

// newRunContext 以校验后的输入绑定构造 RunContext。
func newRunContext(inputs map[string]any) *RunContext {
	if inputs == nil {
		inputs = map[string]any{}
	}
	return &RunContext{
		inputs:   inputs,
		secrets:  map[string]*Secret{},
		loopVars: map[string]any{},
		stepOut:  map[string]map[string]any{},
		outputs:  map[string]any{},
	}
}

// Close 结束回放并清零全部机密内存（design：RunContext 结束清零）。幂等。
func (rc *RunContext) Close() {
	if rc.closed {
		return
	}
	for _, s := range rc.secrets {
		s.zero()
	}
	rc.secrets = map[string]*Secret{}
	rc.closed = true
}

// ---- 输入与机密 ----

// Input 返回绑定后的输入值。
func (rc *RunContext) Input(name string) (any, bool) {
	v, ok := rc.inputs[name]
	return v, ok
}

// StoreSecret 把解引用后的机密明文注入运行内存（仅此一处入口，I-5）。
func (rc *RunContext) StoreSecret(ref, plaintext string) {
	rc.secrets[ref] = &Secret{ref: ref, value: []byte(plaintext)}
}

// SecretByRef 按 %vault:...% 占位取机密包装。
func (rc *RunContext) SecretByRef(ref string) (*Secret, bool) {
	s, ok := rc.secrets[ref]
	return s, ok
}

// ---- 迭代变量（loop 作用域）----

// PushLoopVar 绑定迭代变量并返回恢复函数（嵌套 loop 用恢复函数还原外层绑定）。
func (rc *RunContext) PushLoopVar(name string, v any) (restore func()) {
	prev, had := rc.loopVars[name]
	rc.loopVars[name] = v
	return func() {
		if had {
			rc.loopVars[name] = prev
		} else {
			delete(rc.loopVars, name)
		}
	}
}

// LoopVar 返回当前活跃的迭代变量。
func (rc *RunContext) LoopVar(name string) (any, bool) {
	v, ok := rc.loopVars[name]
	return v, ok
}

// ---- 步输出（${steps.<id>.out.*} 数据流）----

// SetStepOutput 记录节点输出字段。
func (rc *RunContext) SetStepOutput(nodeID, field string, v any) {
	m, ok := rc.stepOut[nodeID]
	if !ok {
		m = map[string]any{}
		rc.stepOut[nodeID] = m
	}
	m[field] = v
}

// StepOutput 读取已执行节点的输出字段；节点未执行或字段不存在时 ok=false。
func (rc *RunContext) StepOutput(nodeID, field string) (any, bool) {
	m, ok := rc.stepOut[nodeID]
	if !ok {
		return nil, false
	}
	v, ok := m[field]
	return v, ok
}

// ---- 产出累积（extract / collect_into）----

// SetOutput 写顶层产出字段（后写覆盖）。
func (rc *RunContext) SetOutput(name string, v any) { rc.outputs[name] = v }

// AppendOutput 向顶层产出集合追加一项（collect_into 语义）。
func (rc *RunContext) AppendOutput(name string, item any) {
	list, _ := rc.outputs[name].([]any)
	rc.outputs[name] = append(list, item)
}

// Output 读取顶层产出字段。
func (rc *RunContext) Output(name string) (any, bool) {
	v, ok := rc.outputs[name]
	return v, ok
}

// Outputs 返回顶层产出累积（引用，供汇总消费；调用方不得越过汇总直接外发）。
func (rc *RunContext) Outputs() map[string]any { return rc.outputs }

// ---- token 计量（I-4）----

// AddTokens 累计 token 消耗。0 Token 回放路径不会调用它；唯一合法来源是
// SelfHealHook 报告的外部 Agent 侧消耗（HealFix.TokenCost）。
func (rc *RunContext) AddTokens(n int64) {
	if n > 0 {
		rc.tokenCost += n
	}
}

// TokenCost 返回累计 token 消耗。
func (rc *RunContext) TokenCost() int64 { return rc.tokenCost }

// ---- 执行档案（journal）----

// BeginNode 开启一个节点档案（缺省结局 failed，执行成功后覆盖），返回档案
// 索引供结局回写。控制流节点（loop）在其循环体节点各自 BeginNode 之后才
// 定稿自身结局，"当前档案"指针已被移走，必须按索引回写而非按 cur。
func (rc *RunContext) BeginNode(nodeID string, n skillpkg.Node) int {
	rc.journal = append(rc.journal, NodeRecord{
		NodeID: nodeID,
		Type:   n.Type,
		Intent: rc.Redact(n.Intent),
		Status: NodeStatusFailed,
	})
	rc.cur = &rc.journal[len(rc.journal)-1]
	return len(rc.journal) - 1
}

// RecordLocatorAttempt 追加一次定位尝试到当前节点档案。
func (rc *RunContext) RecordLocatorAttempt(att LocatorAttempt) {
	if rc.cur == nil {
		return
	}
	att.Value = rc.Redact(att.Value)
	rc.cur.LocatorAttempts = append(rc.cur.LocatorAttempts, att)
}

// RecordAssertion 追加一次断言判定到当前节点档案（Expr 脱敏后入档）。
func (rc *RunContext) RecordAssertion(a AssertionOutcome) {
	if rc.cur == nil {
		return
	}
	a.Expr = rc.Redact(a.Expr)
	rc.cur.Assertions = append(rc.cur.Assertions, a)
}

// RecordActionOutcome 保存共享 executor 的结构化结局副本，供失败报告判断
// 是否允许重观察、是否必须停止。ActionOutcome 不含输入明文或逐帧轨迹。
func (rc *RunContext) RecordActionOutcome(out *browsernode.ActionOutcome) {
	if rc.cur == nil || out == nil {
		return
	}
	rc.cur.ActionOutcome = proto.Clone(out).(*browsernode.ActionOutcome)
}

// SetNodeStatusAt 按 BeginNode 返回的索引定稿节点结局。
func (rc *RunContext) SetNodeStatusAt(idx int, s NodeStatus) {
	if idx >= 0 && idx < len(rc.journal) {
		rc.journal[idx].Status = s
	}
}

// CurrentNode 返回当前节点档案（失败报告采集用）。
func (rc *RunContext) CurrentNode() *NodeRecord { return rc.cur }

// Journal 返回全部节点档案。
func (rc *RunContext) Journal() []NodeRecord { return rc.journal }

// ---- 脱敏（I-5 主动防线）----

// Redact 把字符串中出现的任何机密明文替换回其 %vault:...% 占位。
// 页面可能把输入的机密回显进抽取结果/断言表达，主动擦除是比"约定不记录"
// 更强的防线（design Risks：日志中间件意外记录）。
func (rc *RunContext) Redact(s string) string {
	if s == "" {
		return s
	}
	for ref, sec := range rc.secrets {
		if len(sec.value) == 0 {
			continue
		}
		s = strings.ReplaceAll(s, string(sec.value), ref)
	}
	return s
}

// RedactValue 深度脱敏任意 JSON 形值（产出/报告出口统一过此闸）。
func (rc *RunContext) RedactValue(v any) any {
	switch t := v.(type) {
	case string:
		return rc.Redact(t)
	case map[string]any:
		out := make(map[string]any, len(t))
		for k, e := range t {
			out[k] = rc.RedactValue(e)
		}
		return out
	case []any:
		out := make([]any, len(t))
		for i, e := range t {
			out[i] = rc.RedactValue(e)
		}
		return out
	default:
		return v
	}
}
