// trace.go 定义录制轨迹数据模型（explore-record-crystallize 任务 3.1）。
//
// 字段集合是一个**白名单**：语义动作、意图、输入来源、定位器候选、断言候选、
// 页面指纹、抽取 schema，外加结构性标识（step_id / verdict，属"做什么"元数据）。
// 任何时序/轨迹类信息（鼠标轨迹点、时间戳节奏、按键间隔、停顿时长）都不在
// 白名单内，Append 时经 GuardEntryDoc 双重拒绝（I-2，design D3 双重守护的第一重）。
//
// 依赖对齐（任务 1.1）：定位器 kind 与断言 kind 直接复用 pkg/skillpkg 的枚举，
// 保证录制原料与技能包契约不漂移（proposal Architecture Impact）。
package recorder

import (
	"fmt"
	"regexp"
	"sync"

	"github.com/WW-AI-Lab/Agent-RPA/pkg/skillpkg"
)

// TraceMeta 是一条录制轨迹的 Run 级元数据。StartedAt 只用于结晶产物的
// provenance.explored_by.at（契约要求的探索时间），不是任何步级时序数据。
type TraceMeta struct {
	RunID           string `json:"run_id"`
	Site            string `json:"site"`
	Intent          string `json:"intent"`
	ExploredByModel string `json:"explored_by_model"`
	StartedAt       string `json:"started_at"` // RFC3339
}

// ActionType 是语义动作类型白名单（蓝图 06 §2 低层原语可表达的动作集合）。
// 取值与 skillpkg.NodeType 的动作子集对齐，结晶期一一映射。
type ActionType string

const (
	ActionNavigate ActionType = "navigate"
	ActionClick    ActionType = "click"
	ActionTypeText ActionType = "type"
	ActionSelect   ActionType = "select"
	ActionScroll   ActionType = "scroll"
	ActionWait     ActionType = "wait"
	ActionExtract  ActionType = "extract"
)

// ActionTypes 是合法语义动作集合的单一真理之源（act 白名单与录制校验共用）。
var ActionTypes = map[ActionType]bool{
	ActionNavigate: true, ActionClick: true, ActionTypeText: true,
	ActionSelect: true, ActionScroll: true, ActionWait: true, ActionExtract: true,
}

// InteractiveActions 是需要 ≥2 种定位器候选的交互动作（对齐 skillpkg.InteractiveNodeTypes）。
var InteractiveActions = map[ActionType]bool{
	ActionClick: true, ActionTypeText: true, ActionSelect: true, ActionScroll: true,
}

// InputSource 是输入来源标注（spec：标注输入来源以支撑参数化）。
// 它是结晶期区分"提为变量/固化常量/步间引用/机密占位"的唯一依据。
type InputSource string

const (
	SourceConstant    InputSource = "constant"
	SourceIntentParam InputSource = "intent_param"
	SourceStepOutput  InputSource = "step_output"
	SourceSecret      InputSource = "secret"
)

// InputBinding 是一个动作的主输入及其来源。
// Value 按来源承载不同内容：constant/intent_param 为探索期具体值；
// secret 只允许 %vault:...% 占位（I-5，构造期强制）；step_output 时 Value 为空，
// 引用经 FromStepID/FromField 表达。
type InputBinding struct {
	Source     InputSource `json:"source"`
	Value      string      `json:"value,omitempty"`
	ParamHint  string      `json:"param_hint,omitempty"`
	FromStepID string      `json:"from_step_id,omitempty"`
	FromField  string      `json:"from_field,omitempty"`
}

// LocatorCandidate 是探索期采集的一个定位器候选；kind 集合复用 skill-package。
type LocatorCandidate struct {
	Kind  skillpkg.LocatorKind `json:"kind"`
	Value string               `json:"value"`
	Scope string               `json:"scope,omitempty"`
}

// AssertionCandidate 是探索期采集的一个断言候选；kind 集合复用 skill-package。
type AssertionCandidate struct {
	Kind skillpkg.AssertionKind `json:"kind"`
	Expr string                 `json:"expr"`
}

// SelectSemantic 保留原生 <select> 的互斥选项语义。Value/Label/Index
// 必须且只能出现一个，避免结晶时把 value 误当 label。
type SelectSemantic struct {
	Value *string `json:"value,omitempty"`
	Label *string `json:"label,omitempty"`
	Index *int    `json:"index,omitempty"`
}

// ScrollSemantic 只记录“滚向哪里/多远/何种单位”，不记录分段轨迹、
// 速度、暂停或时序（I-2）。容器与 scroll-into-view 目标保存可重定位
// 的语义表达，不保存一次性 ElementRef。
type ScrollSemantic struct {
	Direction            string   `json:"direction"`
	Distance             *float64 `json:"distance,omitempty"`
	Unit                 string   `json:"unit,omitempty"`
	Container            string   `json:"container,omitempty"`
	ScrollIntoViewTarget string   `json:"scroll_into_view_target,omitempty"`
	ReadingIntent        bool     `json:"reading_intent,omitempty"`
}

// ActionSemantic 是录制与技能节点之间的安全语义信封。它保存参数、
// wait/postcondition 和 focus 意图，但故意不保存 action_id、snapshot/epoch
// 或逐帧行为：前者是单次 attempt lease，后者必须在回放期重采样。
type ActionSemantic struct {
	Select        *SelectSemantic     `json:"select,omitempty"`
	Scroll        *ScrollSemantic     `json:"scroll,omitempty"`
	WaitPolicy    string              `json:"wait_policy,omitempty"`
	TimeoutMS     *int                `json:"timeout_ms,omitempty"`
	Postcondition *AssertionCandidate `json:"postcondition,omitempty"`
	RequireFocus  bool                `json:"require_focus,omitempty"`
	Importance    string              `json:"importance,omitempty"`
}

// ExtractionProvenance 是 extract 字段的紧凑来源证据。它只保存 schema
// path、定位表达、ref、通道、转换与 snapshot 身份，不保存页面值或原始内容。
type ExtractionProvenance struct {
	SchemaPointer string `json:"schema_pointer"`
	SourceLocator string `json:"source_locator"`
	Ref           int64  `json:"ref,omitempty"`
	SourceChannel string `json:"source_channel"`
	SourceKind    string `json:"source_kind"`
	Attribute     string `json:"attribute,omitempty"`
	Conversion    string `json:"conversion,omitempty"`
	SnapshotID    string `json:"snapshot_id"`
	Epoch         uint64 `json:"epoch"`
}

// StepVerdict 是 Agent 提交的步级判定（design Open Questions：Agent 显式提交）。
// 空值语义为 ok；dead_end 标记试错/回退步，供去噪剔除。
type StepVerdict string

const (
	VerdictOK      StepVerdict = "ok"
	VerdictDeadEnd StepVerdict = "dead_end"
)

// Entry 是一条录制条目。结构封闭：字段即白名单（I-2 第一重守护），
// Append 前还会经 GuardEntryDoc 对序列化形态做白名单扫描（第二重）。
type Entry struct {
	StepID string     `json:"step_id"`
	Action ActionType `json:"action"`
	Intent string     `json:"intent"`

	Input                *InputBinding        `json:"input,omitempty"`
	Locators             []LocatorCandidate   `json:"locators,omitempty"`
	InsufficientLocators bool                 `json:"insufficient_locators,omitempty"`
	Assertions           []AssertionCandidate `json:"assertions,omitempty"`
	PageFingerprint      string               `json:"page_fingerprint,omitempty"`
	Semantic             *ActionSemantic      `json:"semantic,omitempty"`

	// extract 专用：受限 DSL、产出字段名与紧凑来源证据。页面值不进轨迹。
	ExtractResultType string                           `json:"extract_result_type,omitempty"`
	ExtractScope      string                           `json:"extract_scope,omitempty"`
	ExtractSchema     map[string]skillpkg.ExtractField `json:"extract_schema,omitempty"`
	ExtractSnapshotID string                           `json:"extract_snapshot_id,omitempty"`
	ExtractEpoch      uint64                           `json:"extract_epoch,omitempty"`
	ExtractProvenance []ExtractionProvenance           `json:"extract_provenance,omitempty"`
	OutputFields      []string                         `json:"output_fields,omitempty"`

	Verdict StepVerdict `json:"verdict,omitempty"`
}

// vaultRefPattern 与 skillpkg schema 的 vaultRef 定义一致（该 regexp 未导出，本地镜像）。
var vaultRefPattern = regexp.MustCompile(`^%vault:[^%\s]+%$`)

// Trace 是单个探索 Run 的录制轨迹，由 Run 生命周期独占（design：录制轨迹由
// Recorder 拥有）。并发安全：act/extract 采集与审计读取可交错。
type Trace struct {
	mu      sync.Mutex
	meta    TraceMeta
	entries []Entry
	closed  bool
}

// NewTrace 创建一条空轨迹（通常经 Service.NewTrace 归档到 Run 索引）。
func NewTrace(meta TraceMeta) *Trace {
	return &Trace{meta: meta}
}

// Meta 返回 Run 级元数据。
func (t *Trace) Meta() TraceMeta { return t.meta }

// Append 即时追加一条录制条目（spec：边探索边即时录制）。
// 追加前做三重校验：轨迹未关闭、动作在白名单、序列化形态过字段白名单守护。
func (t *Trace) Append(e Entry) error {
	if e.StepID == "" {
		return fmt.Errorf("recorder: entry 缺少 step_id")
	}
	if !ActionTypes[e.Action] {
		return fmt.Errorf("recorder: 语义动作 %q 不在白名单内", e.Action)
	}
	if err := validateInput(e.Input); err != nil {
		return err
	}
	if err := validateSemantic(e.Action, e.Semantic); err != nil {
		return err
	}
	if err := GuardEntry(e); err != nil {
		return err
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.closed {
		return fmt.Errorf("recorder: 轨迹已关闭，拒绝追加（run %s）", t.meta.RunID)
	}
	for _, ex := range t.entries {
		if ex.StepID == e.StepID {
			return fmt.Errorf("recorder: step_id %q 已存在", e.StepID)
		}
	}
	t.entries = append(t.entries, e)
	return nil
}

func validateSemantic(action ActionType, semantic *ActionSemantic) error {
	if semantic == nil {
		return nil // 兼容旧录制调用方；新 act 路径必须显式填充。
	}
	if semantic.Select != nil {
		if action != ActionSelect {
			return fmt.Errorf("recorder: select 语义只能用于 select 动作")
		}
		count := 0
		if semantic.Select.Value != nil {
			count++
		}
		if semantic.Select.Label != nil {
			count++
		}
		if semantic.Select.Index != nil {
			count++
			if *semantic.Select.Index < 0 {
				return fmt.Errorf("recorder: select index 不能为负数")
			}
		}
		if count != 1 {
			return fmt.Errorf("recorder: select value/label/index 必须且只能设置一个")
		}
	}
	if semantic.Scroll != nil {
		if action != ActionScroll {
			return fmt.Errorf("recorder: scroll 语义只能用于 scroll 动作")
		}
		s := semantic.Scroll
		if s.Direction != "" && s.Direction != "up" && s.Direction != "down" && s.Direction != "left" && s.Direction != "right" {
			return fmt.Errorf("recorder: 非法 scroll direction %q", s.Direction)
		}
		if s.Distance == nil && s.ScrollIntoViewTarget == "" {
			return fmt.Errorf("recorder: scroll 必须指定 distance 或 scroll_into_view_target")
		}
		if s.Distance != nil && *s.Distance <= 0 {
			return fmt.Errorf("recorder: scroll distance 必须为正数")
		}
		if s.Unit != "" && s.Unit != "css_pixel" && s.Unit != "viewport" && s.Unit != "page" {
			return fmt.Errorf("recorder: 非法 scroll unit %q", s.Unit)
		}
		if s.Distance != nil && (s.Direction == "" || s.Unit == "") {
			return fmt.Errorf("recorder: distance scroll 必须同时指定 direction 与 unit")
		}
	}
	if semantic.WaitPolicy != "" && semantic.WaitPolicy != "load" && semantic.WaitPolicy != "domcontentloaded" && semantic.WaitPolicy != "networkidle" {
		return fmt.Errorf("recorder: 非法 wait_policy %q", semantic.WaitPolicy)
	}
	if semantic.TimeoutMS != nil && *semantic.TimeoutMS < 0 {
		return fmt.Errorf("recorder: timeout_ms 不能为负数")
	}
	return nil
}

// Mark 记录 Agent 的步级判定（思考在 Agent 侧，底座只承接标记，I-6）。
func (t *Trace) Mark(stepID string, v StepVerdict) error {
	if v != VerdictOK && v != VerdictDeadEnd {
		return fmt.Errorf("recorder: 非法步级判定 %q", v)
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	for i := range t.entries {
		if t.entries[i].StepID == stepID {
			t.entries[i].Verdict = v
			return nil
		}
	}
	return fmt.Errorf("recorder: step %q 不存在，无法标记", stepID)
}

// Entries 返回条目快照（拷贝），供结晶与审计消费。
func (t *Trace) Entries() []Entry {
	t.mu.Lock()
	defer t.mu.Unlock()
	out := make([]Entry, len(t.entries))
	copy(out, t.entries)
	return out
}

// Close 关闭录制上下文：Run 结束（达成或放弃）后不再接受追加。
// 轨迹本体保留——放弃的 Run 留轨迹供审计（spec：Agent 放弃探索 Run）。
func (t *Trace) Close() {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.closed = true
}

// Closed 报告录制上下文是否已关闭。
func (t *Trace) Closed() bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.closed
}

// validateInput 校验输入来源标注（I-5 入口约束）：
// secret 来源只允许 %vault:...% 占位；非 secret 来源不得携带 vault 占位
// （防止调用方把机密误标为常量绕过脱敏）。
func validateInput(in *InputBinding) error {
	if in == nil {
		return nil
	}
	switch in.Source {
	case SourceConstant, SourceIntentParam:
		if vaultRefPattern.MatchString(in.Value) {
			return fmt.Errorf("recorder: %s 来源不得携带 %%vault:...%% 占位，机密必须标注为 secret 来源", in.Source)
		}
	case SourceStepOutput:
		if in.FromStepID == "" || in.FromField == "" {
			return fmt.Errorf("recorder: step_output 来源必须携带 from_step_id 与 from_field")
		}
	case SourceSecret:
		if !vaultRefPattern.MatchString(in.Value) {
			return fmt.Errorf("recorder: secret 来源的值必须是 %%vault:<path>%% 占位，明文不进录制（I-5）")
		}
	default:
		return fmt.Errorf("recorder: 非法输入来源 %q", in.Source)
	}
	return nil
}
