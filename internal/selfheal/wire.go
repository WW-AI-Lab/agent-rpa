// wire.go 把协调器的注入接口接到真实上游实现（tasks 5.2/5.3/5.4，daemon
// 装配层与 e2e 共用的组合面）：sensing 采集/打包、locator 唯一翻译层与
// 计划构造、shadow-replay 门禁、BrowserNode 契约路径的候选验证与子流程
// 重试。全部为薄适配——算法本体归上游 capability，本文件零业务逻辑。
//
// 边界：候选验证与重试经 BrowserNode 契约 + interpreter 导出的
// BehaviorSynthesizer（I-1/I-2）；locator 映射语义单源在 internal/locator
// （不私写映射表）；脱敏在 sensing 打包器 + Router Sanitizer 双防线，
// 本文件不自建第三套规则（I-5）。
package selfheal

import (
	"context"
	"encoding/json"
	"fmt"
	"sync/atomic"

	browsernode "github.com/WW-AI-Lab/Agent-RPA/api/proto"
	"github.com/WW-AI-Lab/Agent-RPA/internal/cognition"
	"github.com/WW-AI-Lab/Agent-RPA/internal/interpreter"
	"github.com/WW-AI-Lab/Agent-RPA/internal/interpreter/shadow"
	"github.com/WW-AI-Lab/Agent-RPA/internal/locator"
	"github.com/WW-AI-Lab/Agent-RPA/internal/sensing"
	"github.com/WW-AI-Lab/Agent-RPA/pkg/skillpkg"
)

// ---------------------------------------------------------------------------
// sensing 接线（5.3）
// ---------------------------------------------------------------------------

// sensingSnapshots 经 sensing 编排器做自愈触发的按需重通道采集：
// AX（恒有）+ DOM 摘要 + 截图（融合原语与 L2 上下文都要重通道）。
type sensingSnapshots struct {
	orch    sensing.Orchestrator
	session *browsernode.SessionHandle
	page    *browsernode.PageRef
}

// NewSensingSnapshots 用真实 sensing 编排器构造 SnapshotSource；
// 会话/页面在装配期绑定（HealRequest 不携带会话句柄）。
func NewSensingSnapshots(orch sensing.Orchestrator, session *browsernode.SessionHandle, page *browsernode.PageRef) SnapshotSource {
	return &sensingSnapshots{orch: orch, session: session, page: page}
}

func (s *sensingSnapshots) AlignedSnapshot(ctx context.Context) (*browsernode.MultimodalSnapshot, error) {
	res, err := s.orch.Sense(ctx, &sensing.Request{
		Session:        s.session,
		Page:           s.page,
		WantScreenshot: true,
	})
	if err != nil {
		return nil, err
	}
	return res.Snapshot, nil
}

// sensingPacker 适配 sensing.Packer 的 PackOptions 装配：AgentCaps 裁剪
// 参数在构造期绑定；StepIdx 用递增序号（artifact 命名唯一性）。
type sensingPacker struct {
	packer sensing.Packer
	caps   cognition.AgentCaps
	seq    atomic.Int64
}

// NewSensingPacker 用真实 sensing 打包器构造 ContextPacker。
func NewSensingPacker(packer sensing.Packer, caps cognition.AgentCaps) ContextPacker {
	return &sensingPacker{packer: packer, caps: caps}
}

func (p *sensingPacker) PackContext(_ context.Context, f *StepFailure, snap *browsernode.MultimodalSnapshot) (*cognition.MultimodalContext, error) {
	mc, err := p.packer.Pack(snap, sensing.PackOptions{
		RunID:     f.RunID,
		StepIdx:   int(p.seq.Add(1)),
		AgentCaps: p.caps,
	})
	// artifact 降级（ErrArtifactDegraded）时 mc 仍可用：无截图上下文
	// 照发，等价 Vision=false 裁剪产物。
	if mc != nil {
		return mc, nil
	}
	return nil, err
}

// ---------------------------------------------------------------------------
// locator 接线（5.4）：唯一翻译层与计划构造
// ---------------------------------------------------------------------------

// locatorMapper 经 internal/locator 的归一化/映射函数实现 LocatorMapper。
type locatorMapper struct{}

// NewLocatorMapper 构造真实 locator 翻译层适配。
func NewLocatorMapper() LocatorMapper { return locatorMapper{} }

func (locatorMapper) MapFailedLocators(locs []skillpkg.Locator) ([]cognition.Locator, error) {
	out := make([]cognition.Locator, 0, len(locs))
	for _, l := range locs {
		// scope 是回放期相对容器绑定语义，映射层要求消解后才入映射；
		// 失败束里的 scoped 定位器跳过（信封少一个候选不阻塞 L2），
		// 全部被跳过才算失败。
		if l.Scope != "" {
			continue
		}
		cand, err := locator.ToStrategyCandidate(l)
		if err != nil {
			return nil, fmt.Errorf("selfheal: failed_locators 正向映射失败: %w", err)
		}
		out = append(out, cognition.Locator{Strategy: cand.Strategy, Value: cand.Value, Confidence: cand.Confidence})
	}
	if len(out) == 0 {
		return nil, fmt.Errorf("selfheal: 失败束无可映射定位器（scoped 定位器须先消解）")
	}
	return out, nil
}

func (locatorMapper) NormalizeBundle(bundle *cognition.LocatorBundle) ([]skillpkg.Locator, error) {
	if bundle == nil || len(bundle.Locators) == 0 {
		return nil, fmt.Errorf("selfheal: 返回束为空")
	}
	cands := make([]locator.StrategyCandidate, len(bundle.Locators))
	for i, l := range bundle.Locators {
		cands[i] = locator.StrategyCandidate{Strategy: l.Strategy, Value: l.Value, Confidence: l.Confidence}
	}
	normalized, _, err := locator.NormalizeCandidates(cands)
	if err != nil {
		return nil, err
	}
	return normalized, nil
}

// locatorPlans 经 internal/locator 的计划构造器实现 PlanBuilder；
// 基线文档按 (SkillRef, Version) 自 registry 加载（文档唯一真理源）。
type locatorPlans struct {
	store SkillStore
}

// NewLocatorPlans 构造真实计划构造适配。
func NewLocatorPlans(store SkillStore) PlanBuilder { return &locatorPlans{store: store} }

func (p *locatorPlans) base(ctx context.Context, f *StepFailure) (*skillpkg.SkillPackage, error) {
	ver, err := p.store.GetVersion(ctx, f.SkillRef, f.Version)
	if err != nil {
		return nil, err
	}
	return skillpkg.Parse(ver.Document)
}

func (p *locatorPlans) BuildPromotion(ctx context.Context, f *StepFailure, promoted skillpkg.Locator) (WritePlan, error) {
	base, err := p.base(ctx, f)
	if err != nil {
		return nil, err
	}
	plan, err := locator.BuildPromotionPlan(base, f.NodeID, locator.LocatorKey{Kind: promoted.Kind, Value: promoted.Value})
	if err != nil {
		return nil, err
	}
	return &promotionPlan{plan: plan}, nil
}

func (p *locatorPlans) BuildReplacement(ctx context.Context, f *StepFailure, add []skillpkg.Locator) (WritePlan, error) {
	base, err := p.base(ctx, f)
	if err != nil {
		return nil, err
	}
	plan, err := locator.BuildReplacementPlan(base, f.NodeID, add, nil)
	if err != nil {
		return nil, err
	}
	return &replacementPlan{plan: plan}, nil
}

type promotionPlan struct{ plan *locator.PromotionPlan }

func (p *promotionPlan) Apply(src *skillpkg.SkillPackage) (*skillpkg.SkillPackage, error) {
	return p.plan.Apply(src)
}

func (p *promotionPlan) Description() string {
	return fmt.Sprintf("PromotionPlan：节点 %s 定位器 rank 重排（%d 项变更）", p.plan.NodeID, len(p.plan.Changes))
}

type replacementPlan struct{ plan *locator.ReplacementPlan }

func (p *replacementPlan) Apply(src *skillpkg.SkillPackage) (*skillpkg.SkillPackage, error) {
	return p.plan.Apply(src)
}

func (p *replacementPlan) Description() string {
	return fmt.Sprintf("ReplacementPlan：节点 %s 新增 %d 个、移除 %d 个定位器", p.plan.NodeID, len(p.plan.Add), len(p.plan.Remove))
}

// ---------------------------------------------------------------------------
// shadow-replay 门禁接线（L3 版本状态处置，design D7）
// ---------------------------------------------------------------------------

// shadowGate 适配 interpreter/shadow 的门禁：draft→trialing→published 全程
// 状态迁移与失败回退归 shadow.Gate 自身（其契约即如此）。
type shadowGate struct {
	gate    *shadow.Gate
	inputs  map[string]any
	client  browsernode.BrowserNodeClient
	session *browsernode.SessionHandle
	page    *browsernode.PageRef
}

// NewShadowGate 用真实影子回放门禁构造 ShadowGate；回放输入与会话在
// 装配期绑定（用探索期/本次输入做 0 Token 确定性回放）。
func NewShadowGate(gate *shadow.Gate, inputs map[string]any, client browsernode.BrowserNodeClient, session *browsernode.SessionHandle, page *browsernode.PageRef) ShadowGate {
	return &shadowGate{gate: gate, inputs: inputs, client: client, session: session, page: page}
}

func (g *shadowGate) Publish(ctx context.Context, skillRef, version string) (bool, error) {
	report, err := g.gate.Run(ctx, shadow.Request{
		SkillRef:       skillRef,
		Version:        version,
		ExploredInputs: g.inputs,
		Client:         g.client,
		Session:        g.session,
		Page:           g.page,
	})
	if err != nil {
		return false, err
	}
	return report.Published, nil
}

// ---------------------------------------------------------------------------
// BrowserNode 契约路径的候选验证与子流程重试（I-1/I-2）
// ---------------------------------------------------------------------------

// browserVerifier 用契约 Resolve + Assert 做候选实际验证：定位命中 + 该步
// 断言通过才算验证成功。断言线格式与解释器一致（自描述 JSON）。
type browserVerifier struct {
	client  browsernode.BrowserNodeClient
	session *browsernode.SessionHandle
	page    *browsernode.PageRef
}

// NewBrowserVerifier 构造契约路径候选验证器。
func NewBrowserVerifier(client browsernode.BrowserNodeClient, session *browsernode.SessionHandle, page *browsernode.PageRef) CandidateVerifier {
	return &browserVerifier{client: client, session: session, page: page}
}

func (v *browserVerifier) VerifyLocator(ctx context.Context, f *StepFailure, loc skillpkg.Locator) (bool, error) {
	pl, err := locator.ToProtoLocator(loc)
	if err != nil {
		return false, nil // 无法入契约的表达按未命中处理，不中断验证序列
	}
	resp, err := v.client.Resolve(ctx, &browsernode.ResolveRequest{
		Session: v.session,
		Page:    v.page,
		Locator: &browsernode.LocatorBundle{Candidates: []*browsernode.Locator{pl}},
	})
	if err != nil || resp.GetElement() == nil {
		return false, nil
	}
	if f.FailedAssertion == nil {
		return true, nil
	}
	payload, _ := json.Marshal(map[string]string{
		"kind": string(f.FailedAssertion.Kind),
		"expr": f.FailedAssertion.Expr,
	})
	ares, err := v.client.Assert(ctx, &browsernode.AssertRequest{
		Session:   v.session,
		Page:      v.page,
		Assertion: &browsernode.Assertion{Expression: string(payload)},
	})
	if err != nil {
		return false, nil
	}
	return ares.GetOk(), nil
}

// contractRetrier 在当前会话上执行修复子流程的节点序列做重试验证：
// 定位（契约 Resolve）→ 动作（经 BehaviorSynthesizer 重采样执行，I-2）→
// 断言（契约 Assert）。它是验证执行器而非第二解释器：只支持交互/导航/
// 断言类节点的直值参数；含变量绑定的节点交由回写后的影子回放门禁全量
// 验证（发布前必过），此处失败即判 L3 失败。
type contractRetrier struct {
	client  browsernode.BrowserNodeClient
	synth   interpreter.BehaviorSynthesizer
	session *browsernode.SessionHandle
	page    *browsernode.PageRef
}

// NewContractRetrier 构造契约路径子流程重试器。synth 为 nil 时用解释器
// 的最小占位合成器（满足 I-2 重采样语义）。
func NewContractRetrier(client browsernode.BrowserNodeClient, synth interpreter.BehaviorSynthesizer, session *browsernode.SessionHandle, page *browsernode.PageRef) SubflowRetrier {
	if synth == nil {
		synth = interpreter.NewPlaceholderSynthesizer(-1)
	}
	return &contractRetrier{client: client, synth: synth, session: session, page: page}
}

func (r *contractRetrier) RetrySubflow(ctx context.Context, next *skillpkg.SkillPackage, nodeIDs []string) error {
	for _, id := range nodeIDs {
		node, ok := next.ActionGraph.Nodes[id]
		if !ok {
			return fmt.Errorf("selfheal: 重试节点 %q 不在修复产物中", id)
		}
		if err := r.execNode(ctx, id, node); err != nil {
			return err
		}
	}
	return nil
}

func (r *contractRetrier) execNode(ctx context.Context, id string, node skillpkg.Node) error {
	switch node.Type {
	case skillpkg.NodeNavigate:
		if node.Args == nil || node.Args.URL == "" {
			return fmt.Errorf("selfheal: 节点 %q navigate 缺少 url", id)
		}
		if _, err := r.client.Navigate(ctx, &browsernode.NavigateRequest{
			Session: r.session, Page: r.page, Url: node.Args.URL,
		}); err != nil {
			return err
		}
	case skillpkg.NodeClick, skillpkg.NodeTypeText, skillpkg.NodeSelect, skillpkg.NodeScroll:
		el, err := r.resolve(ctx, node.TargetLocators)
		if err != nil {
			return fmt.Errorf("selfheal: 节点 %q 定位失败: %w", id, err)
		}
		act := interpreter.Action{Type: node.Type, Intent: node.Intent, Hint: node.BehaviorHint}
		if node.Args != nil {
			if node.Args.Text != nil {
				act.Text = *node.Args.Text
			}
			if node.Args.Option != nil {
				act.Option = *node.Args.Option
			}
		}
		if err := r.synth.Perform(ctx, r.client,
			interpreter.Target{Session: r.session, Page: r.page, Element: el}, act); err != nil {
			return fmt.Errorf("selfheal: 节点 %q 执行失败: %w", id, err)
		}
	case skillpkg.NodeWait, skillpkg.NodeAssert:
		// wait/assert 的判定统一走下方断言路径。
	default:
		return fmt.Errorf("selfheal: 重试验证不支持节点类型 %q（含绑定/控制流的修复交影子回放门禁验证）", node.Type)
	}

	for _, a := range nodeAssertionsOf(node) {
		payload, _ := json.Marshal(map[string]string{"kind": string(a.Kind), "expr": a.Expr})
		resp, err := r.client.Assert(ctx, &browsernode.AssertRequest{
			Session: r.session, Page: r.page,
			Assertion: &browsernode.Assertion{Expression: string(payload)},
		})
		if err != nil {
			return fmt.Errorf("selfheal: 节点 %q 断言执行失败: %w", id, err)
		}
		if !resp.GetOk() {
			return fmt.Errorf("selfheal: 节点 %q 断言不通过: %s %q", id, a.Kind, a.Expr)
		}
	}
	return nil
}

func (r *contractRetrier) resolve(ctx context.Context, locs []skillpkg.Locator) (*browsernode.ElementRef, error) {
	for _, l := range locs {
		pl, err := locator.ToProtoLocator(l)
		if err != nil {
			continue
		}
		resp, err := r.client.Resolve(ctx, &browsernode.ResolveRequest{
			Session: r.session, Page: r.page,
			Locator: &browsernode.LocatorBundle{Candidates: []*browsernode.Locator{pl}},
		})
		if err == nil && resp.GetElement() != nil {
			return resp.GetElement(), nil
		}
	}
	return nil, fmt.Errorf("全部 %d 个定位器 miss", len(locs))
}

// nodeAssertionsOf 取节点生效断言（assert 节点单断言字段优先）。
func nodeAssertionsOf(node skillpkg.Node) []skillpkg.Assertion {
	if node.Type == skillpkg.NodeAssert && node.Assertion != nil {
		return []skillpkg.Assertion{*node.Assertion}
	}
	return node.Assertions
}

// ---------------------------------------------------------------------------
// locator 统计接线
// ---------------------------------------------------------------------------

// NewLocatorStats 把 locator.Store 适配为 StatsSink（同签名子集，直接透传）。
func NewLocatorStats(store locator.Store) StatsSink { return store }
