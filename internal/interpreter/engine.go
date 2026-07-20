// engine.go 是回放解释器的装配与共享契约面（tasks 1.1/1.4，主 agent 定稿，
// 并发切片只依赖不修改）：
//   - Interpreter 构造函数不接受任何 LLM/Cognition 依赖（I-4 编译期隔离，
//     design D1/D5）：本包及子包禁止 import internal/cognition 或 LLM SDK，
//     由 test/invariants 静态校验守护；
//   - Run 是回放唯一入口：输入校验 → 机密解引用 → action_graph 遍历 →
//     产出汇总，全程确定性、零 LLM 调用；
//   - 结构化错误与切片间 seam 类型在此冻结。
package interpreter

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	browsernode "github.com/WW-AI-Lab/Agent-RPA/api/proto"
	"github.com/WW-AI-Lab/Agent-RPA/pkg/skillpkg"
)

// Interpreter 是 0 Token 确定性回放引擎。构造期依赖只有行为合成器、可选的
// 自愈挂载点与 Vault 解引用——没有也不可能有 Cognition/LLM 形参（I-4）。
type Interpreter struct {
	synth BehaviorSynthesizer
	heal  SelfHealHook
	vault VaultResolver
	exec  SemanticActionExecutor

	// now/sleep 可注入以获得确定性测试；生产缺省真实时钟。
	now   func() time.Time
	sleep func(ctx context.Context, d time.Duration) error
}

// Option 配置 Interpreter 的可注入项。
type Option func(*Interpreter)

// WithSelfHealHook 注册自愈挂载点（M2 self-heal-tiered 注入）；
// 不注册时 on_fail=heal 退化为 fail（design D3）。
func WithSelfHealHook(h SelfHealHook) Option {
	return func(ip *Interpreter) { ip.heal = h }
}

// WithVaultResolver 注册机密解引用（vault 能力注入）。
func WithVaultResolver(v VaultResolver) Option {
	return func(ip *Interpreter) { ip.vault = v }
}

// WithSemanticActionExecutor 注入共享语义动作执行器。缺省时每次 Run 依据
// 该 Run 的 BrowserNodeClient 构造 internal/actionexec 执行器。
func WithSemanticActionExecutor(exec SemanticActionExecutor) Option {
	return func(ip *Interpreter) { ip.exec = exec }
}

// WithClock 注入时钟与休眠（wait 失败边界的确定性测试用）。
func WithClock(now func() time.Time, sleep func(ctx context.Context, d time.Duration) error) Option {
	return func(ip *Interpreter) {
		ip.now = now
		ip.sleep = sleep
	}
}

// NewInterpreter 构造回放解释器。synth 为 nil 时使用满足 I-2 的最小占位。
func NewInterpreter(synth BehaviorSynthesizer, opts ...Option) *Interpreter {
	if synth == nil {
		synth = NewPlaceholderSynthesizer(-1)
	}
	ip := &Interpreter{
		synth: synth,
		now:   time.Now,
		sleep: func(ctx context.Context, d time.Duration) error {
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(d):
				return nil
			}
		},
	}
	for _, o := range opts {
		o(ip)
	}
	return ip
}

// RunRequest 是一次回放请求。会话由调用方经 browser-lifecycle 申请并注入，
// 解释器不拥有会话生命周期（design「调用关系」）。
type RunRequest struct {
	// Doc 是技能包 JSON。非空时先过 skillpkg.Validate——契约外节点类型、
	// 逐帧轨迹/固定时序字段（I-2 黑名单）在此被拒绝，不进遍历。
	Doc []byte
	// Package 是已解析的技能包；Doc 非空时忽略此字段。
	Package *skillpkg.SkillPackage

	// Inputs 是调用方传入的输入变量（按 io.inputs 校验）。
	Inputs map[string]any

	Client  browsernode.BrowserNodeClient
	Session *browsernode.SessionHandle
	// Page 可选：nil 时首个 navigate 建立页面。
	Page *browsernode.PageRef
}

// RunResult 是一次回放的结果。遍历已开始的失败也返回非 nil 结果（携带
// journal 与 token_cost 供失败报告消费），错误另行返回。
type RunResult struct {
	// Outputs 按 io.output_schema 汇总、已脱敏（I-5）。
	Outputs   map[string]any
	TokenCost int64
	Journal   []NodeRecord
}

// AssertZeroTokens 是回放完成后的 token_cost == 0 断言机制（spec「token_cost
// 计量与零断言」，I-4）：纯确定性回放必为 0；任何非零消耗（唯一合法来源是
// SelfHealHook 报告的外部 Agent 侧计量）使断言失败并暴露违规。
func (r *RunResult) AssertZeroTokens() error {
	if r.TokenCost != 0 {
		return fmt.Errorf("interpreter: I-4 违规：回放 token_cost=%d ≠ 0", r.TokenCost)
	}
	return nil
}

// Run 执行一次确定性回放。校验失败在任何浏览器动作前返回（spec「技能包
// 加载与输入校验」）。
func (ip *Interpreter) Run(ctx context.Context, req RunRequest) (*RunResult, error) {
	pkg := req.Package
	if len(req.Doc) > 0 {
		parsed, report := skillpkg.Validate(req.Doc)
		if !report.Valid() {
			return nil, fmt.Errorf("interpreter: 技能包未通过契约校验，拒绝回放: %s", report.Error())
		}
		pkg = parsed
	}
	if pkg == nil {
		return nil, errors.New("interpreter: 回放请求缺少技能包（Doc 或 Package）")
	}
	pkg.Normalize()

	bound, err := validateInputs(pkg.IO.Inputs, req.Inputs)
	if err != nil {
		return nil, err
	}

	e := &engine{
		ip:                    ip,
		pkg:                   pkg,
		rc:                    newRunContext(bound),
		client:                req.Client,
		session:               req.Session,
		page:                  req.Page,
		fixes:                 map[string]*HealFix{},
		attempts:              map[string]uint32{},
		postconditionAsserted: map[string]bool{},
	}
	if ip.exec != nil {
		e.actionExec = ip.exec
	} else {
		var err error
		e.actionExec, err = newSharedActionExecutor(req.Client, ip.synth)
		if err != nil {
			return nil, err
		}
	}
	defer e.rc.Close()

	if err := e.derefSecrets(ctx); err != nil {
		return nil, err
	}

	runErr := e.runGraph(ctx)
	res := &RunResult{
		Outputs:   e.summarizeOutputs(),
		TokenCost: e.rc.TokenCost(),
		Journal:   e.rc.Journal(),
	}
	if runErr != nil {
		return res, runErr
	}
	return res, nil
}

// ---------------------------------------------------------------------------
// engine：单次回放的执行体（切片共享，字段与 seam 签名由主 agent 冻结）
// ---------------------------------------------------------------------------

type engine struct {
	ip         *Interpreter
	pkg        *skillpkg.SkillPackage
	rc         *RunContext
	client     browsernode.BrowserNodeClient
	session    *browsernode.SessionHandle
	page       *browsernode.PageRef
	actionExec SemanticActionExecutor

	// attempts 只在 safe/no-side-effect 自愈明确重试时递增；unknown 或已产生
	// 副作用的 attempt 不会自动生成新 action_id。
	attempts              map[string]uint32
	postconditionAsserted map[string]bool

	// fixes 是自愈修复的节点级覆盖（3.5 写入；nodeLocators/checkAssertions 消费）。
	fixes map[string]*HealFix
	// collect 是活跃 loop 的迭代收集缓冲（C 切片：execLoop/execExtract 协同）。
	collect *iterCollector
}

// nodeLocators 返回节点生效的定位器束：自愈修复优先于技能包原束。
func (e *engine) nodeLocators(id string, n skillpkg.Node) []skillpkg.Locator {
	if fix, ok := e.fixes[id]; ok && len(fix.Locators) > 0 {
		return fix.Locators
	}
	return n.TargetLocators
}

// LoopItem 是 loop 迭代项的绑定形态（A/C 切片共享契约）：
// ${<as>} 裸引用渲染为 Scope 定位表达；${<as>.<field>} 访问 Fields。
type LoopItem struct {
	Scope  string
	Fields map[string]any
}

// ---------------------------------------------------------------------------
// 结构化错误
// ---------------------------------------------------------------------------

// InputError 聚合输入校验失败（spec：指明缺失输入名，不产生任何浏览器动作）。
type InputError struct {
	Missing    []string // 必填缺失
	WrongType  []string // "name: want T, got U"
	Undeclared []string // 传入了 io.inputs 未声明的输入
}

func (e *InputError) Error() string {
	var parts []string
	if len(e.Missing) > 0 {
		parts = append(parts, "缺失必填输入: "+strings.Join(e.Missing, ", "))
	}
	if len(e.WrongType) > 0 {
		parts = append(parts, "输入类型不匹配: "+strings.Join(e.WrongType, "; "))
	}
	if len(e.Undeclared) > 0 {
		parts = append(parts, "传入了未声明的输入: "+strings.Join(e.Undeclared, ", "))
	}
	return "interpreter: 输入校验失败，拒绝启动回放（" + strings.Join(parts, "；") + "）"
}

// BindError 表示变量引用无法解析（spec：报错而非静默置空）。
type BindError struct {
	NodeID string
	Ref    string // 原始引用，如 ${inputs.query}
	Reason string
}

func (e *BindError) Error() string {
	return fmt.Sprintf("interpreter: 节点 %q 的引用 %s 无法解析: %s", e.NodeID, e.Ref, e.Reason)
}

// NodeError 是节点级失败中止的结构化错误：失败节点、失败断言、尝试过的
// 定位器（shadow-replay 失败报告的直接原料）。
type NodeError struct {
	NodeID          string
	Type            skillpkg.NodeType
	Intent          string
	FailedAssertion *skillpkg.Assertion
	LocatorAttempts []LocatorAttempt
	Reason          string
	Err             error
}

func (e *NodeError) Error() string {
	msg := fmt.Sprintf("interpreter: 节点 %q（%s）回放失败: %s", e.NodeID, e.Type, e.Reason)
	if e.Err != nil {
		msg += ": " + e.Err.Error()
	}
	return msg
}

func (e *NodeError) Unwrap() error { return e.Err }

// 可分流失败哨兵：B 切片以 %w 包装返回，3.5 的失败分流据此路由 on_fail；
// 传输层错误（gRPC 失败等）不属可分流失败，一律直接中止。
var (
	// ErrLocatorsMiss：节点全部定位器 miss（spec「定位器有序束尝试」）。
	ErrLocatorsMiss = errors.New("interpreter: 全部定位器 miss")
	// ErrWaitTimeout：wait 条件越过失败边界（design：超时即断言失败）。
	ErrWaitTimeout = errors.New("interpreter: wait 条件在失败边界内未成立")
)
