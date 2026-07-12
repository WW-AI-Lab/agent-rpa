// Package stealth 是隐身阶梯选档控制面（M3 stealth-ladder-tiers）。它在会话请求
// 入口（池之上/请求外观层，design D1）编排三件事：
//
//   - stealth-ladder：每一档（T0/T1/T2/T3）是什么/能力/组合规则/降档兼容/诚实边界
//     （静态档位语义，见 ladder.go）；
//   - tier-selection：这次用哪档/被拦怎么办/硬挑战怎么办（动态选档编排，见
//     probe.go / selector.go / escalate.go）；
//   - site-memory：这个域历史上哪档最优/何时该重探（跨 Run 记忆策略，见 memory.go）。
//
// 架构不变量（守护测试锁定，见 test/invariants/stealth_test.go）：
//   - I-1：本包只经 core.BrowserNode 契约与注入的 session-pool 接口交互，绝不 import
//     任何具体驱动库（curl_cffi/Patchright/裸 CDP 客户端）或 proto 生成 stub——档位
//     可热切换、驱动可平替。
//   - I-6/I-4：探针/选档/升档/升级人工全程确定性本地判定，绝不 import internal/cognition
//     或任何 LLM SDK；无 Agent（cognition.adapters 为空）时照常选档、零 Token。
//   - I-5：代理/身份凭据只经 %vault:...% 占位；升级事件与记忆只承载身份标签，无明文。
//
// 依赖全部经接口注入（构造器参数），便于 fake 先行与确定性单测：BrowserNode 探针面、
// session-pool 的 Acquire/Release、site-memory 读写、探针分类器、onEscalation 回调。
package stealth

import (
	"context"
	"errors"
	"fmt"

	"github.com/WW-AI-Lab/Agent-RPA/internal/transport/core"
)

// ---------------------------------------------------------------------------
// 1.3 跨切片交接契约（主 agent 钉定，三切片只依赖不修改）
// ---------------------------------------------------------------------------

// SessionPool 是选档器消费的会话池最小接口（session-pool 的 Acquire/Release 子集）。
// 选档在池之上决策，产出 tier 后经 Acquire 落地；被拦升档 = Release 旧 + Acquire 新档
// （池不感知"为何换档"，design D1/D3）。用窄接口而非直接依赖 *pool.Pool：守 I-1 且
// 便于 fake 池离线测试升档换会话。
type SessionPool interface {
	Acquire(ctx context.Context, req core.IdentityRequest, tier core.Tier) (core.Session, error)
	Release(ctx context.Context, s core.Session) error
}

// GateLayer 是闸门探针判定的目标 gate 所在层（蓝图 03 §1：三层各自独立）。
type GateLayer int

const (
	// GateNone：无 gate / 静态页 / 已知 XHR，页面无需执行 JS。
	GateNone GateLayer = iota
	// GateJSFingerprint：①JS 指纹层设 gate（需真实浏览器执行 JS 过指纹）。
	GateJSFingerprint
	// GateTLSNetwork：②TLS/网络层设 gate（网络形状被识别）。
	GateTLSNetwork
	// GateAutomationProtocol：③自动化协议层设 gate（Cloudflare/DataDome 类）。
	GateAutomationProtocol
)

func (g GateLayer) String() string {
	switch g {
	case GateNone:
		return "none"
	case GateJSFingerprint:
		return "js-fingerprint"
	case GateTLSNetwork:
		return "tls-network"
	case GateAutomationProtocol:
		return "automation-protocol"
	default:
		return "unknown"
	}
}

// ProbeSignal 是闸门探针从一次轻量请求的响应中提取的确定性特征（design D2/D5）。
// 全部为可确定判定的布尔/枚举面——由控制面对 Snapshot/Assert/NetworkSignal 与响应
// 分类得出，MUST NOT 依赖任何 LLM 判定。
type ProbeSignal struct {
	// RequiresJS：页面需执行 JS 才能得到内容（静态抓取得到空/骨架页）。
	RequiresJS bool
	// ChallengePage：响应是挑战页（JS 质询/等待页），可经升档解决的软 gate 信号。
	ChallengePage bool
	// NetworkBlock：命中②TLS/网络层 gate（网络形状被识别，需真实浏览器网络栈）。
	NetworkBlock bool
	// ProtocolBlock：命中自动化协议层拦截标志（③层，如已知风控 CDN 的拦截响应）。
	ProtocolBlock bool
	// HardChallenge：命中图形/音频验证码或风控人机等硬挑战（不可经升档硬闯）。
	HardChallenge bool
}

// Classifier 把探针信号确定性映射到 gate 层判定（design D2/D5）。实现 MUST 为纯函数、
// 零外部依赖、零 Token；同输入恒同输出。
type Classifier interface {
	Classify(sig ProbeSignal) GateLayer
}

// Probe 运行一次闸门探针并返回信号。默认实现由既有 BrowserNode 原语组合（一次轻量
// 请求 + 响应分类），受 ctx 时间预算约束；测试以 fake Probe 注入特定信号。返回的
// ProbeSignal 也用于区分"软拦截（可升档）vs 硬挑战（升级人工）"。
type Probe interface {
	Run(ctx context.Context, domain string) (ProbeSignal, error)
}

// BlockClassifier 判定一次运行中失败是否为"被拦"（软拦截，可升档）与是否为"硬挑战"
// （必须升级人工）。判定为控制面确定性分类（消费 Snapshot/Assert/NetworkSignal 特征，
// design D5），MUST NOT 消耗 Token。BlockSignal 与探针信号同构但语义是"运行中失败特征"。
type BlockClassifier interface {
	// IsBlocked 报告当前失败是否为可经升档解决的软拦截。
	IsBlocked(sig ProbeSignal) bool
	// IsHardChallenge 报告当前失败是否为硬挑战（不盲目对抗、不靠升档硬闯，走升级人工）。
	IsHardChallenge(sig ProbeSignal) bool
}

// MemoryStore 是升级记忆的读写接口（site-memory 经 skill-registry 既有 SITE_MEMORY
// 存取的策略面）。选档器只依赖本接口，实现见 memory.go；测试用内存 backend。
type MemoryStore interface {
	// Lookup 按域读取记忆；无记忆返回 (Record{}, false, nil)。
	Lookup(ctx context.Context, domain string) (Record, bool, error)
	// Remember 写入/上调该域的最优档位与成功身份（确定性、零 Token、无明文，I-5）。
	Remember(ctx context.Context, domain string, tier core.Tier, identity string) error
	// Expired 报告该域记忆是否过期（基于新鲜度/TTL），过期则应重探针复核（R1）。
	Expired(ctx context.Context, domain string) bool
}

// Record 是选档器消费的一条域记忆（site-memory ↔ tier-selection 的交接形状）。
type Record struct {
	Domain   string
	Tier     core.Tier
	Identity string // 身份标签（profile/seed 指向），MUST NOT 含明文凭据（I-5）
}

// EscalationEvent 是硬挑战升级人工的结构化事件（tier-selection 产出，含域/档/原因）。
// 复用 cognition.EscalationEvent 的结构语义但不 import cognition（守 I-6 编译期隔离）：
// 由装配层桥接到 cognition.HumanEscalationAdapter / orchestration NeedsHuman。
// 事件产出 MUST 确定性、零 Token、无 Agent 在场亦照常（design D4）。
type EscalationEvent struct {
	Domain string    // 目标域
	Tier   core.Tier // 命中硬挑战时的当前档
	Reason string    // 失败原因（非机密，无明文凭据）
}

// EscalationSink 接收升级事件（装配层注入：桥接 cognition human fallback / M4
// orchestration NeedsHuman）。nil 安全——无 sink 时选档器仍确定性产出事件并止损（I-6）。
type EscalationSink func(EscalationEvent)

// ---------------------------------------------------------------------------
// 1.1 结构化错误类型
// ---------------------------------------------------------------------------

// 选档失败以哨兵错误表达：调用方以 errors.Is 判定，不解析文案。
var (
	// ErrEscalatedToHuman：已达阶梯顶（T3）仍被拦，或命中硬挑战——转升级人工止损，
	// 不再自动推进（tier-selection「达顶转升级人工」「硬挑战不靠升档硬闯」）。
	ErrEscalatedToHuman = errors.New("stealth: 升级人工（不再自动推进）")
	// ErrNoPool：选档器未装配会话池，无法落地选档（空池形态回落显式档位，I-6）。
	ErrNoPool = errors.New("stealth: 未装配会话池")
	// ErrUnsupportedAction：据 Caps 目标档位不支持所需动作（如向 T0 派发需 JS 动作）。
	ErrUnsupportedAction = errors.New("stealth: 目标档位不支持该动作（Caps 裁剪）")
)

// EscalationError 包装升级人工事件，携带可判定的结构化原因供调用方处置。
type EscalationError struct {
	Event EscalationEvent
}

func (e *EscalationError) Error() string {
	return fmt.Sprintf("stealth: 升级人工 domain=%s tier=%s reason=%s",
		e.Event.Domain, TierName(e.Event.Tier), e.Event.Reason)
}

func (e *EscalationError) Unwrap() error { return ErrEscalatedToHuman }

// ---------------------------------------------------------------------------
// Selector 构造器（1.1）：依赖全部经接口注入
// ---------------------------------------------------------------------------

// Selector 是隐身阶梯选档器。它在会话请求入口决策档位、经注入的 SessionPool 落地，
// 运行中被拦经升档状态机换会话、硬挑战经 onEscalation 升级人工，成功/升档写记忆。
// 所有依赖经构造器注入（便于 fake 先行）；跨请求实例不共享升档状态（design 并发边界）。
type Selector struct {
	pool    SessionPool
	memory  MemoryStore
	probe   Probe
	gate    Classifier
	blocks  BlockClassifier
	policy  PolicyFunc
	onEscal EscalationSink
	maxTier core.Tier
}

// PolicyFunc 是站点策略：据域返回该域是否有声誉风险（长跑高频→倾向 T3）等选档倾向。
// 缺省实现（nil）视为无特殊策略。设为函数便于注入而不引入配置面（design D10 包内常量）。
type PolicyFunc func(domain string) SitePolicy

// SitePolicy 是站点选档倾向（不引入 config 顶层段，包内轻量结构，design D10）。
type SitePolicy struct {
	// ReputationRisk：单 IP 长跑高频有声誉风险，选档倾向升到 T3（住宅代理轮换）。
	ReputationRisk bool
}

// Option 注入 Selector 的可替换依赖。
type Option func(*Selector)

// WithMemory 注入升级记忆读写。
func WithMemory(m MemoryStore) Option { return func(s *Selector) { s.memory = m } }

// WithProbe 注入闸门探针实现。
func WithProbe(p Probe) Option { return func(s *Selector) { s.probe = p } }

// WithClassifier 注入 gate 层分类器；缺省 DefaultClassifier。
func WithClassifier(c Classifier) Option { return func(s *Selector) { s.gate = c } }

// WithBlockClassifier 注入被拦/硬挑战分类器；缺省 DefaultBlockClassifier。
func WithBlockClassifier(b BlockClassifier) Option { return func(s *Selector) { s.blocks = b } }

// WithPolicy 注入站点策略。
func WithPolicy(p PolicyFunc) Option { return func(s *Selector) { s.policy = p } }

// WithEscalationSink 注入升级事件出口（装配层桥接 human fallback / NeedsHuman）。
func WithEscalationSink(sink EscalationSink) Option { return func(s *Selector) { s.onEscal = sink } }

// NewSelector 构造选档器。pool 可为 nil（空池形态，Acquire 回落显式档位由上层处理）。
// gate/blocks 缺省用确定性默认分类器；maxTier 冻结为阶梯顶 T3（升档上限，design D10）。
func NewSelector(pool SessionPool, opts ...Option) *Selector {
	s := &Selector{
		pool:    pool,
		gate:    DefaultClassifier{},
		blocks:  DefaultBlockClassifier{},
		maxTier: core.TierT3,
	}
	for _, o := range opts {
		o(s)
	}
	return s
}
