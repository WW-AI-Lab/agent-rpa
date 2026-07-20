// Package skillpkg 定义技能包契约：JSON Schema、Go 类型、校验器、diff 与 semver 规则。
// 无状态、无 IO，可被 crystallizer/interpreter/registry 及外部工具 import（design.md 边界）。
//
// 契约双源（设计 D1）：schema/skill-package.schema.json 是规范源，
// 本文件的 Go 类型与之保持一致，由 contract 测试守护往返无损。
package skillpkg

import (
	"bytes"
	"encoding/json"
	"fmt"
)

// Status 是技能版本生命周期状态（蓝图 02 §7 / 07 §8）。
type Status string

const (
	StatusDraft      Status = "draft"
	StatusTrialing   Status = "trialing"
	StatusPublished  Status = "published"
	StatusDeprecated Status = "deprecated"
)

// NodeType 是动作图节点原语类型（蓝图 07 §3）。
type NodeType string

const (
	NodeNavigate NodeType = "navigate"
	NodeClick    NodeType = "click"
	NodeTypeText NodeType = "type"
	NodeSelect   NodeType = "select"
	NodeScroll   NodeType = "scroll"
	NodeWait     NodeType = "wait"
	NodeExtract  NodeType = "extract"
	NodeAssert   NodeType = "assert"
	NodeLoop     NodeType = "loop"
	NodeBranch   NodeType = "branch"
	NodeHTTP     NodeType = "http"
	NodeHuman    NodeType = "human"
)

// InteractiveNodeTypes 是必须携带 target_locators 的交互类节点。
var InteractiveNodeTypes = map[NodeType]bool{
	NodeClick: true, NodeTypeText: true, NodeSelect: true, NodeScroll: true,
}

// ActionNodeTypes 是必须携带 ≥1 断言的非控制流动作节点。
var ActionNodeTypes = map[NodeType]bool{
	NodeNavigate: true, NodeClick: true, NodeTypeText: true, NodeSelect: true,
	NodeScroll: true, NodeWait: true, NodeExtract: true,
}

// LocatorKind 是多模态定位器种类（蓝图 07 §4）。
type LocatorKind string

const (
	LocatorAX     LocatorKind = "ax"
	LocatorCSS    LocatorKind = "css"
	LocatorXPath  LocatorKind = "xpath"
	LocatorAttr   LocatorKind = "attr"
	LocatorVisual LocatorKind = "visual"
	LocatorText   LocatorKind = "text"
)

// AssertionKind 是断言判据种类（蓝图 07 §5）。
type AssertionKind string

const (
	AssertURLMatches     AssertionKind = "url_matches"
	AssertElementAppears AssertionKind = "element_appears"
	AssertElementVisible AssertionKind = "element_visible"
	AssertValueEquals    AssertionKind = "value_equals"
	AssertTextContains   AssertionKind = "text_contains"
	AssertNonempty       AssertionKind = "nonempty"
	AssertCountGTE       AssertionKind = "count_gte"
	AssertCustom         AssertionKind = "custom"
)

// OnFail 是断言失败策略；缺省解释为 OnFailHeal（断言是自愈触发器）。
type OnFail string

const (
	OnFailHeal OnFail = "heal"
	OnFailSkip OnFail = "skip"
	OnFailFail OnFail = "fail"
)

// 终止标记：next 除节点 id 外仅允许这两个哨兵值。
const (
	NextDone     = "done"      // 图正常终止
	NextLoopBack = "loop_back" // 循环体一轮结束，回到 loop 头（仅循环体内合法）
)

// SkillPackage 是技能包顶层四分层（蓝图 07 §1）。
type SkillPackage struct {
	Manifest    Manifest    `json:"manifest"`
	IO          IO          `json:"io"`
	ActionGraph ActionGraph `json:"action_graph"`
	Provenance  Provenance  `json:"provenance"`
}

// Manifest 是发现/描述/版本/信任清单。
type Manifest struct {
	SkillRef              string   `json:"skill_ref"`
	Version               string   `json:"version"`
	Site                  string   `json:"site"`
	Name                  string   `json:"name"`
	Description           string   `json:"description"`
	WhenToUse             string   `json:"when_to_use"`
	Status                Status   `json:"status"`
	TrustScore            *float64 `json:"trust_score,omitempty"`
	DefaultTier           string   `json:"default_tier,omitempty"`
	DefaultIdentityPolicy string   `json:"default_identity_policy,omitempty"`
}

// IO 是输入/机密引用/输出契约层；机密只允许 %vault:...% 占位（I-5）。
type IO struct {
	Inputs       map[string]InputSpec `json:"inputs"`
	Secrets      []string             `json:"secrets"`
	OutputSchema map[string]any       `json:"output_schema"`
}

// InputSpec 声明一个输入变量；required=true 时禁止 default（schema 强制）。
type InputSpec struct {
	Type     string `json:"type"`
	Required bool   `json:"required"`
	Default  any    `json:"default,omitempty"`
	Desc     string `json:"desc,omitempty"`
}

// ActionGraph 是语义动作图：只存"做什么"，不含时序/轨迹（I-2）。
type ActionGraph struct {
	Entry string          `json:"entry"`
	Nodes map[string]Node `json:"nodes"`
}

// Node 是动作图节点。字段按 type 分组使用，schema 的条件分支限制组合。
type Node struct {
	Type   NodeType `json:"type"`
	Intent string   `json:"intent"`
	Next   string   `json:"next,omitempty"`
	Scope  string   `json:"scope,omitempty"`

	// 交互类（click/type/select/scroll）
	TargetLocators []Locator     `json:"target_locators,omitempty"`
	Args           *NodeArgs     `json:"args,omitempty"`
	Assertions     []Assertion   `json:"assertions,omitempty"`
	BehaviorHint   *BehaviorHint `json:"behavior_hint,omitempty"`

	// extract
	Schema map[string]ExtractField `json:"schema,omitempty"`

	// assert
	Assertion *Assertion `json:"assertion,omitempty"`

	// loop
	Over        *IterSource `json:"over,omitempty"`
	As          string      `json:"as,omitempty"`
	BodyEntry   string      `json:"body_entry,omitempty"`
	CollectInto string      `json:"collect_into,omitempty"`

	// branch
	Cond string `json:"cond,omitempty"`
	Then string `json:"then,omitempty"`
	Else string `json:"else,omitempty"`

	// http
	Request *HTTPRequest `json:"request,omitempty"`

	// human
	Reason string `json:"reason,omitempty"`
}

// SelectOption 保留原生 <select> 的选项定位语义。Value/Label/Index
// 必须且只能出现一个；互斥性由 skill-package schema 守护。
type SelectOption struct {
	Value *string `json:"value,omitempty"`
	Label *string `json:"label,omitempty"`
	Index *int    `json:"index,omitempty"`
}

// ScrollIntent 只保存滚动的语义目标，不保存分段轨迹、速度、
// 停顿或任何固定时序（I-2）。Container 和 ScrollIntoViewTarget 是
// 可重定位的语义表达，不是一次性 ElementRef。
type ScrollIntent struct {
	Direction            string   `json:"direction,omitempty"`
	Distance             *float64 `json:"distance,omitempty"`
	Unit                 string   `json:"unit,omitempty"`
	Container            *string  `json:"container,omitempty"`
	ScrollIntoViewTarget *string  `json:"scroll_into_view_target,omitempty"`
	ReadingIntent        bool     `json:"reading_intent,omitempty"`
}

// NodeArgs 是动作参数。timeout_ms 是 wait 条件的失败边界而非回放节奏参数，
// 不违反 I-2（回放节奏由行为合成器按身份画像重采样）。Option/Delta
// 仅用于读取旧技能包；新录制必须写入 Select/Scroll 以免丢失语义。
type NodeArgs struct {
	URL          string        `json:"url,omitempty"`
	WaitPolicy   string        `json:"wait_policy,omitempty"`
	Text         *string       `json:"text,omitempty"`
	Select       *SelectOption `json:"select,omitempty"`
	Scroll       *ScrollIntent `json:"scroll,omitempty"`
	RequireFocus *bool         `json:"require_focus,omitempty"`
	Option       *string       `json:"option,omitempty"` // legacy: 旧包只保存不分 value/label 的 option
	Delta        *int          `json:"delta,omitempty"`  // legacy: 旧包只保存无方向/单位的 delta
	Target       *string       `json:"target,omitempty"`
	Condition    *string       `json:"condition,omitempty"`
	TimeoutMS    *int          `json:"timeout_ms,omitempty"`
}

// Locator 是带回放优先级的多模态定位器。
type Locator struct {
	Kind  LocatorKind `json:"kind"`
	Value string      `json:"value"`
	Rank  float64     `json:"rank"`
	Scope string      `json:"scope,omitempty"`
}

// LocatorRef 是 extract 字段级定位（无 rank）。
type LocatorRef struct {
	Kind  LocatorKind `json:"kind"`
	Value string      `json:"value"`
	Scope string      `json:"scope,omitempty"`
}

// IterSource 是 loop 迭代来源；limit 可为正整数常量或 ${...} 变量引用。
type IterSource struct {
	Kind  LocatorKind `json:"kind"`
	Value string      `json:"value"`
	Limit any         `json:"limit,omitempty"`
	Scope string      `json:"scope,omitempty"`
}

// Assertion 是成功判据；OnFail 缺省语义为 heal。
type Assertion struct {
	Kind   AssertionKind `json:"kind"`
	Expr   string        `json:"expr"`
	OnFail OnFail        `json:"on_fail,omitempty"`
}

// EffectiveOnFail 返回缺省解释后的失败策略。
func (a Assertion) EffectiveOnFail() OnFail {
	if a.OnFail == "" {
		return OnFailHeal
	}
	return a.OnFail
}

// BehaviorHint 只允许语义档位，禁止数值时序参数（I-2，设计 D2）。
type BehaviorHint struct {
	Importance string `json:"importance,omitempty"`
}

// ExtractField 是 extract 节点的字段抽取定义。
type ExtractField struct {
	Locator  LocatorRef `json:"locator"`
	Type     string     `json:"type"`
	Regex    string     `json:"regex,omitempty"`
	Attr     string     `json:"attr,omitempty"`
	Required bool       `json:"required,omitempty"`
}

// HTTPRequest 是 http 节点的最小请求结构（M1 结晶器落地时细化）。
type HTTPRequest struct {
	Method  string            `json:"method"`
	URL     string            `json:"url"`
	Headers map[string]string `json:"headers,omitempty"`
	Body    string            `json:"body,omitempty"`
}

// Provenance 是溯源层。
type Provenance struct {
	ExploredBy      ExploredBy        `json:"explored_by"`
	PageFingerprint map[string]string `json:"page_fingerprint,omitempty"`
	HealHistory     []HealRecord      `json:"heal_history,omitempty"`
}

// ExploredBy 记录探索模型与时间。
type ExploredBy struct {
	Model string `json:"model"`
	At    string `json:"at"`
}

// HealRecord 是一次自愈回写记录。
type HealRecord struct {
	At      string `json:"at"`
	Step    string `json:"step"`
	Level   string `json:"level"`
	Change  string `json:"change"`
	Version string `json:"version"`
}

// Parse 将 JSON 文档解析为 SkillPackage。宽松解码（未知字段不报错），
// 未知字段由结构校验层负责报告——保证一次运行聚合全部错误。
func Parse(doc []byte) (*SkillPackage, error) {
	var p SkillPackage
	dec := json.NewDecoder(bytes.NewReader(doc))
	dec.UseNumber()
	if err := dec.Decode(&p); err != nil {
		return nil, fmt.Errorf("parse skill package: %w", err)
	}
	return &p, nil
}

// Normalize 填充缺省语义：断言 on_fail 缺省为 heal。
func (p *SkillPackage) Normalize() {
	for id, n := range p.ActionGraph.Nodes {
		for i := range n.Assertions {
			if n.Assertions[i].OnFail == "" {
				n.Assertions[i].OnFail = OnFailHeal
			}
		}
		if n.Assertion != nil && n.Assertion.OnFail == "" {
			n.Assertion.OnFail = OnFailHeal
		}
		p.ActionGraph.Nodes[id] = n
	}
}
