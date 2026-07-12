// Package selfheal 实现分级自愈协调器（M2 self-heal-tiered，蓝图 02 §5）：
// 成本递增（L1 本地 0 Token → L2 单步重定位 → L3 子流程重规划 → 升级人工）、
// 能低成本解决绝不升级、修复必回写。
//
// 架构边界（design D1/D9，I-1/I-2/I-4/I-5/I-6）：
//   - 对上实现 replay-interpreter 冻结的 SelfHealHook 语义（hook.go 适配），
//     Run 内分级状态归协调器，解释器无感知；
//   - 对下全部依赖经接口注入（fake 先行）：融合原语（sensing.Fuser）、
//     上下文打包、locator 映射/归一化/计划构造、cognition.Router、
//     registry.Registry、影子回放门禁；
//   - 对 Agent 的调用点仅 cognition.Router.Dispatch——本包不 import 任何
//     适配器与 LLM SDK；候选验证与修复重试经注入回调走解释器/BrowserNode
//     契约路径，本包不感知具体驱动库。
//
// 本文件冻结包的共享契约面（tasks 1.1，主 agent 定稿）：Level 枚举、
// StepFailure/StepFix、注入接口面、Coordinator 构造器与切片间 seam
// （levelEngine/levelOutcome）。并发切片（state*/budget*、writeback*/patch*、
// l1*、l2*/l3*/escalate*）只依赖不修改本文件；需改先回主 agent 决策。
package selfheal

import (
	"context"
	"fmt"
	"sync"
	"time"

	browsernode "github.com/WW-AI-Lab/Agent-RPA/api/proto"
	"github.com/WW-AI-Lab/Agent-RPA/internal/cognition"
	"github.com/WW-AI-Lab/Agent-RPA/internal/locator"
	"github.com/WW-AI-Lab/Agent-RPA/internal/registry"
	"github.com/WW-AI-Lab/Agent-RPA/internal/sensing"
	"github.com/WW-AI-Lab/Agent-RPA/pkg/skillpkg"
)

// Level 是 HealRecord.level 的取值枚举。skill-package 的 schema 把 level
// 留作自由 string，本能力是该字段唯一生产者，取值集合在生产者侧单处
// 枚举化（spec「回写升版与审计」，design D6）。
type Level string

const (
	LevelL1 Level = "L1"
	LevelL2 Level = "L2"
	LevelL3 Level = "L3"
)

// Levels 是合法取值集合的单一真理之源（守护测试消费）。
var Levels = []Level{LevelL1, LevelL2, LevelL3}

// Valid 报告 l 是否属枚举集合。
func (l Level) Valid() bool { return l == LevelL1 || l == LevelL2 || l == LevelL3 }

// ---------------------------------------------------------------------------
// 协调器输入 / 输出
// ---------------------------------------------------------------------------

// StepFailure 是一次失败步的自愈输入。hook 适配层（hook.go）由
// interpreter.HealRequest 转换并补齐 Run/技能标识；协调器 API 自身不依赖
// interpreter 类型，保持各切片可离线单测。
type StepFailure struct {
	RunID    string
	SkillRef string
	// Version 是触发自愈的回放所用技能版本（回写升版的基线）。
	Version string

	NodeID   string
	NodeType skillpkg.NodeType
	Intent   string
	// Locators 是该步生效的定位器束。解释器已按 rank 依序尝试并全 miss
	// （或断言失败触发 heal），L1 不重复束内尝试（design D2）。
	Locators []skillpkg.Locator
	// FailedAssertion 是触发 heal 的断言；定位器全 miss 触发时为 nil。
	FailedAssertion *skillpkg.Assertion
	// Snapshot 是失败时刻的多模态快照（可为 nil）。各级验证前应经
	// SnapshotSource 重新采集对齐快照（自愈期间页面可能继续漂移，design Risks）。
	Snapshot *browsernode.MultimodalSnapshot
}

// StepFix 是修复结果：交回解释器重试的定位器束/判据 + 审计信息。
type StepFix struct {
	Level Level
	// Locators 是修复后的定位器束（解释器以其重试该步）。
	Locators []skillpkg.Locator
	// Assertion 是修复后的判据；nil 表示判据不变。
	Assertion *skillpkg.Assertion
	// HealTokens 是本次修复消耗的 Agent 侧 token。协调器单独计量（I-4，
	// spec「Token 计量边界」）：不写回解释器 token_cost——回放路径计量
	// 恒为 0、不被自愈污染，Agent 侧账目在 cognition AuditEntry。
	HealTokens int64
	// NewVersion 是回写产生的新版本号；回写失败时为空（修复未沉淀）。
	NewVersion string
	// WritebackErr 是回写失败的结构化告警。回写失败不影响本次修复执行
	// 结果（design Risks：下次同样漂移会再次触发自愈、幂等重建）。
	WritebackErr error
}

// ---------------------------------------------------------------------------
// 注入依赖接口面（design D1：接口注入、fake 先行）
// ---------------------------------------------------------------------------

// SnapshotSource 按需采集一份对齐性校验通过的新快照。会话/页面绑定由
// 装配层闭包持有（经 sensing.Orchestrator，自愈触发按需重通道采集）。
type SnapshotSource interface {
	AlignedSnapshot(ctx context.Context) (*browsernode.MultimodalSnapshot, error)
}

// CandidateVerifier 对修复候选做实际验证：用该定位器真实定位并执行该步
// 断言。执行必须走解释器/BrowserNode 契约路径（I-1），修复重试由
// BehaviorSynthesizer 重采样（I-2）——本包不直连驱动。
// 返回 (true, nil) 表示验证命中。
type CandidateVerifier interface {
	VerifyLocator(ctx context.Context, f *StepFailure, loc skillpkg.Locator) (bool, error)
}

// SubflowRetrier 用 patch 应用产物实际重试修复子流程（L3 接受 patch 后、
// 回写前的执行验证，spec「L3 子流程重规划」）。nodeIDs 是修复子流程的
// 节点序列（新链序、含失败节点）：HealFix 无法向解释器表达图结构变化，
// patch 插入的节点必须由本回调在当前会话上执行，解释器随后只重试失败步。
// 执行 MUST 经解释器/BrowserNode 契约路径且由 BehaviorSynthesizer 重采样
// （I-1/I-2）。
type SubflowRetrier interface {
	RetrySubflow(ctx context.Context, next *skillpkg.SkillPackage, nodeIDs []string) error
}

// LocatorMapper 是 locator-repository 唯一翻译层的消费面：失败束正向映射
// 与返回束归一化（别名归一、非法剔除并结构化报告），本包不私写映射
// （spec「L2 单步重定位」；归一化后为空须返回错误）。
type LocatorMapper interface {
	MapFailedLocators(locs []skillpkg.Locator) ([]cognition.Locator, error)
	NormalizeBundle(bundle *cognition.LocatorBundle) ([]skillpkg.Locator, error)
}

// ContextPacker 把快照打包为脱敏认知上下文（经 sensing 打包器：artifact
// 引用、脱敏、AgentCaps 裁剪；装配层适配 sensing.Packer 的 PackOptions）。
type ContextPacker interface {
	PackContext(ctx context.Context, f *StepFailure, snap *browsernode.MultimodalSnapshot) (*cognition.MultimodalContext, error)
}

// WritePlan 是一份可应用的回写计划（locator-repository 的 PromotionPlan/
// ReplacementPlan 适配面）：Apply 返回内容更新后的深拷贝，不修改输入、
// 不回写——版本序列唯一写入者是本包经 registry。
type WritePlan interface {
	Apply(src *skillpkg.SkillPackage) (*skillpkg.SkillPackage, error)
	// Description 是计划的脱敏描述（HealRecord.change 原料）。
	Description() string
}

// PlanBuilder 构造回写计划。构造与构造期校验归 locator-repository
// （rank 梯度先验、与 ComputeDiff 一致性在彼侧保证）；基线文档由实现方
// 按 f.SkillRef/f.Version 自 registry 加载（本包不重复传递文档）。
type PlanBuilder interface {
	// BuildPromotion 束内定位器验证命中 → rank 提升计划（design D3）。
	BuildPromotion(ctx context.Context, f *StepFailure, promoted skillpkg.Locator) (WritePlan, error)
	// BuildReplacement 束外新表达 → 新增计划（rank 取梯度先验）。
	BuildReplacement(ctx context.Context, f *StepFailure, add []skillpkg.Locator) (WritePlan, error)
}

// StatsSink 接收步级命中统计。fire-and-forget：错误可忽略、失败降级，
// 不影响自愈与回放结果（spec「回写升版与审计」统计 scenario）。
type StatsSink interface {
	RecordHit(ctx context.Context, id locator.LocatorIdentity) error
	RecordMiss(ctx context.Context, id locator.LocatorIdentity) error
}

// ShadowGate 是 L3 结构性版本的发布门禁（shadow-replay 能力注入）。
// 契约：接受 draft 版本，内部驱动 draft→trialing→published 全程状态迁移，
// 门禁失败时自行回退 trialing→draft；返回 published=false 且 err==nil
// 表示门禁判定失败（调用方升级人工，design D7）。
type ShadowGate interface {
	Publish(ctx context.Context, skillRef, version string) (published bool, err error)
}

// SkillStore 是回写与状态处置消费的 skill-registry 子集（registry.Registry
// 天然满足；窄接口便于 fake 先行）。RegisterVersion 是回写唯一写入口。
type SkillStore interface {
	GetVersion(ctx context.Context, skillRef, version string) (*registry.SkillVersion, error)
	RegisterVersion(ctx context.Context, doc []byte) (*registry.SkillVersion, error)
	TransitionStatus(ctx context.Context, skillRef, version string, to skillpkg.Status, evidence *registry.ShadowReplayEvidence) error
}

// Deps 是协调器的全部注入依赖。字段允许 nil：对应能力缺席时按级优雅
// 降级（如 Router 为 nil 时 L2/L3 直接判失败走升级人工路径），不 panic
// （I-6：无 Agent 时 L1 仍完整可用）。
type Deps struct {
	Fuser     sensing.Fuser
	Snapshots SnapshotSource
	Verifier  CandidateVerifier
	Packer    ContextPacker
	Mapper    LocatorMapper
	Plans     PlanBuilder
	Retrier   SubflowRetrier
	Router    cognition.Router
	Registry  SkillStore
	Gate      ShadowGate
	Stats     StatsSink
	// OnEscalation 是升级人工事件的记录钩子（与 HumanEscalationAdapter
	// 的 onEscalation 同形，装配层可指向同一实现）；nil 安全。
	OnEscalation func(cognition.EscalationEvent)
}

// ---------------------------------------------------------------------------
// 护栏参数（design D5：M2 保守常量冻结、构造可注入覆盖，配置化留 M4）
// ---------------------------------------------------------------------------

// Budgets 是预算护栏参数（spec「成本递增与预算护栏」，蓝图风险 R3）。
type Budgets struct {
	// PerStepTokens 是 L2/L3 每步认知请求预算，信封 constraints.budget_tokens
	// 显式携带（attached/detached 一致生效）；装配层取值
	// cognition.default_healer.budget_tokens_per_step。0 取包内保守常量。
	PerStepTokens int64
	// PerRunTokens 是每 Run 自愈 token 总预算；0 取 DefaultRunBudgetFactor×PerStepTokens。
	PerRunTokens int64
	// MaxL3PerRun 是每 Run L3 次数上限；0 取 DefaultMaxL3PerRun。
	MaxL3PerRun int
}

// L1Config 是 L1 判定参数。判定阈值归本 change 拥有——multimodal-sensing
// 的融合原语只打分不裁决；初值保守（宁可升 L2 不误修复，design Risks），
// 单测校准后以常量冻结。
type L1Config struct {
	// TimeBudget 是 L1 总时间预算（ctx deadline）；0 取 DefaultL1TimeBudget。
	TimeBudget time.Duration
	// MaxAttempts 是候选验证尝试上限；0 取 DefaultL1MaxAttempts。
	MaxAttempts int
	// MinConfidence 是候选进入验证的置信下限；0 取 DefaultL1MinConfidence。
	MinConfidence float64
}

// ---------------------------------------------------------------------------
// 协调器
// ---------------------------------------------------------------------------

// Coordinator 是 Run 内分级自愈协调器：每 Run 一实例（自愈状态生命周期与
// 单次 Run 同构、跨 Run 不共享，design D1）；单 Run 内顺序使用（同一时刻
// 至多一个失败步在自愈），不做并发防护。
type Coordinator struct {
	runID   string
	deps    Deps
	budgets Budgets
	l1cfg   L1Config
	now     func() time.Time

	// engine 是三级修复/回写/升级的内部执行面：生产即协调器自身
	// （l1*/l2*/l3*/writeback*/escalate* 切片实现方法），状态机单测可
	// 替换为 fake（包内测试直接改写字段）。
	engine levelEngine
	// state 是 Run 内自愈状态（state.go 切片实现）。
	state *runState
	// statsWG 跟踪异步统计知会 goroutine（writeback* 切片使用）；
	// 生产路径 fire-and-forget 不等待，测试经 waitStats 同步收敛。
	statsWG sync.WaitGroup
}

// waitStats 等待全部异步统计知会落定（仅测试消费）。
func (c *Coordinator) waitStats() { c.statsWG.Wait() }

// Option 配置协调器可注入项。
type Option func(*Coordinator)

// WithBudgets 覆盖预算护栏参数（零值字段回落包内常量）。
func WithBudgets(b Budgets) Option {
	return func(c *Coordinator) { c.budgets = b }
}

// WithL1Config 覆盖 L1 判定参数（零值字段回落包内常量）。
func WithL1Config(cfg L1Config) Option {
	return func(c *Coordinator) { c.l1cfg = cfg }
}

// WithClock 注入时钟（HealRecord 时间戳与耗时记录的确定性测试用）。
func WithClock(now func() time.Time) Option {
	return func(c *Coordinator) { c.now = now }
}

// New 构造一个 Run 的自愈协调器。依赖缺失不报错——降级语义按级生效
// （L1 无 Fuser 判 L1 失败、L2/L3 无 Router 直接升级人工），守 I-6。
func New(runID string, deps Deps, opts ...Option) *Coordinator {
	c := &Coordinator{
		runID: runID,
		deps:  deps,
		now:   time.Now,
	}
	for _, o := range opts {
		o(c)
	}
	c.budgets = c.budgets.withDefaults()
	c.l1cfg = c.l1cfg.withDefaults()
	c.engine = c
	c.state = newRunState()
	return c
}

// RunID 返回本协调器绑定的 Run 标识。
func (c *Coordinator) RunID() string { return c.runID }

// loadBase 读取回写基线版本的技能包文档（registry 是文档唯一真理源）。
func (c *Coordinator) loadBase(ctx context.Context, skillRef, version string) (*skillpkg.SkillPackage, error) {
	if c.deps.Registry == nil {
		return nil, fmt.Errorf("selfheal: 读取 %s@%s: registry %w", skillRef, version, ErrDependencyMissing)
	}
	ver, err := c.deps.Registry.GetVersion(ctx, skillRef, version)
	if err != nil {
		return nil, fmt.Errorf("selfheal: 读取回写基线 %s@%s: %w", skillRef, version, err)
	}
	pkg, err := skillpkg.Parse(ver.Document)
	if err != nil {
		return nil, fmt.Errorf("selfheal: 解析基线文档 %s@%s: %w", skillRef, version, err)
	}
	return pkg, nil
}

// ---------------------------------------------------------------------------
// 切片间 seam（1.1 冻结签名）
// ---------------------------------------------------------------------------

// levelEngine 是级间执行面：推进引擎（state.go）只依赖此接口调用各级
// 修复、回写与升级，切片在各自文件实现 *Coordinator 方法。
type levelEngine interface {
	runL1(ctx context.Context, f *StepFailure) (*levelOutcome, error)
	runL2(ctx context.Context, f *StepFailure) (*levelOutcome, error)
	runL3(ctx context.Context, f *StepFailure) (*levelOutcome, error)
	// writeBack 把修复成果回写升版并处置版本状态，返回新版本号。
	writeBack(ctx context.Context, f *StepFailure, lvl Level, out *levelOutcome) (string, error)
	// escalate 升级人工：产生 EscalationEvent 并把技能版本标记 deprecated。
	// 尽力而为，不返回错误（升级路径自身的故障只记录、不阻塞失败上报）。
	escalate(ctx context.Context, f *StepFailure, cause error)
}

var _ levelEngine = (*Coordinator)(nil)

// levelOutcome 是单级修复成功的产物（推进引擎交回写编排的载荷）。
type levelOutcome struct {
	// Locators 是修复后交解释器重试的定位器束。
	Locators []skillpkg.Locator
	// Assertion 是修复后的判据（nil = 判据不变）。
	Assertion *skillpkg.Assertion
	// HitLocator 是验证命中的定位器（步级 hit 统计对象；原束其余定位器
	// 各上报一次 miss，底层重试不重复计数）。
	HitLocator *skillpkg.Locator
	// Plan 是 L1/L2 的回写计划（patch 级）；与 Patched 互斥。
	Plan WritePlan
	// Patched 是 L3 patch 应用产物（已过 skillpkg 全量校验与重试验证）。
	Patched *skillpkg.SkillPackage
	// Change 是 HealRecord.change 的脱敏描述。
	Change string
}
