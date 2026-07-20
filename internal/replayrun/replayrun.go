// Package replayrun 实现真实 ReplayRunner（browser-transport-runtime-wiring
// 任务 2.3）：按 SkillRef@Version 从 skill-registry 载入技能包文档，经会话
// 租约借用 BrowserNode 会话句柄，交 interpreter 执行 0 Token 确定性回放
// （I-4），并以 ReplayTelemetry(runID) 向 cmd/praxisd 的 observedReplayRunner
// 结构断言暴露逐节点 journal 留痕。组合模式对照 internal/interpreter/shadow
// 的门禁（复用解释器、不自建执行引擎）。
//
// 结局映射边界（orchestrator.ReplayRunner 契约）：返回 Go error 表示基础
// 设施失败——版本解析/技能加载/deprecated/会话租约无浏览器句柄，这些发生
// 在任何浏览器动作之前；解释器 Run 返回的一切错误（断言失败、定位器 miss、
// Doc/输入校验失败等）都是回放的业务性结局，经 ReplayResult{Succeeded:false,
// FailReason} 表达，不产生 Go error。无驱动/空池时安全失败（I-6）。
package replayrun

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"sync"
	"time"

	browsernode "github.com/WW-AI-Lab/Agent-RPA/api/proto"
	"github.com/WW-AI-Lab/Agent-RPA/internal/interpreter"
	"github.com/WW-AI-Lab/Agent-RPA/internal/observability"
	"github.com/WW-AI-Lab/Agent-RPA/internal/orchestrator"
	"github.com/WW-AI-Lab/Agent-RPA/internal/registry"
	"github.com/WW-AI-Lab/Agent-RPA/internal/runmodel"
	"github.com/WW-AI-Lab/Agent-RPA/pkg/skillpkg"
)

const nonResumableProgress = "replayrun:non-resumable:v1"

// SkillSource 是本包对 skill-registry 的最小消费面（消费者定义接口）：
// 只读版本文档与 published 清单，不触碰写入口/状态机。registry.Registry
// 天然满足（下方编译期断言锁定）。
type SkillSource interface {
	GetVersion(ctx context.Context, skillRef, version string) (*registry.SkillVersion, error)
	ListSkills(ctx context.Context, f registry.SkillListFilter) ([]*registry.SkillListing, error)
}

var _ SkillSource = (registry.Registry)(nil)

// HookFactory 按单次回放的上下文构造自愈挂载点（M2 self-heal 的感知采集
// 需要会话句柄，故工厂形态而非单例注入）。nil 工厂或返回 nil 时该次回放
// 不启用自愈，on_fail=heal 退化为 fail——诚实失败而非静默吞错（I-6）。
type HookFactory func(runID, skillRef, version string, client browsernode.BrowserNodeClient, session *browsernode.SessionHandle, page *browsernode.PageRef) interpreter.SelfHealHook

// Runner 是真实 ReplayRunner：替换 daemon 中的 noDriverReplay 占位。
type Runner struct {
	skills SkillSource
	vault  interpreter.VaultResolver
	synth  interpreter.BehaviorSynthesizer
	heal   HookFactory

	// journals/networks 按 runID 暂存最近一次回放留痕，供 ReplayTelemetry
	// 一次性消费（进程内暂存；持久化归 observability.RunStore）。
	mu       sync.Mutex
	journals map[string][]interpreter.NodeRecord
	networks map[string][]observability.NetworkEvent
}

// 编译期锁定两个契约：orchestrator 端口 + cmd/praxisd 留痕结构断言
// （replayTelemetrySource 是 composition root 的私有接口，此处以同形匿名
// 接口锁定签名，签名漂移在本包编译期即暴露）。
var (
	_ orchestrator.ReplayRunner = (*Runner)(nil)
	_ interface {
		ReplayTelemetry(runID string) ([]interpreter.NodeRecord, []observability.NetworkEvent)
	} = (*Runner)(nil)
)

// Option 配置 Runner 的可注入项。
type Option func(*Runner)

// WithVaultResolver 注入机密解引用（vault.Broker 满足该接口）；未注入时
// %vault:% 占位穿透到传输层由驱动侧解引用（interpreter 既有语义）。
func WithVaultResolver(v interpreter.VaultResolver) Option {
	return func(r *Runner) { r.vault = v }
}

// WithSynthesizer 注入行为合成器（internal/behavior 的身份派生合成器）；
// 未注入时 interpreter 使用满足 I-2 的最小占位合成器。
func WithSynthesizer(s interpreter.BehaviorSynthesizer) Option {
	return func(r *Runner) { r.synth = s }
}

// WithSelfHeal 注入自愈挂载点工厂（M2 self-heal-tiered 接线缝）。
func WithSelfHeal(f HookFactory) Option {
	return func(r *Runner) { r.heal = f }
}

// New 构造 Runner。与 interpreter 同理，构造期不存在任何 LLM/Cognition
// 形参——回放路径编译期零 Token（I-4）。
func New(skills SkillSource, opts ...Option) *Runner {
	r := &Runner{
		skills:   skills,
		journals: map[string][]interpreter.NodeRecord{},
		networks: map[string][]observability.NetworkEvent{},
	}
	for _, o := range opts {
		o(r)
	}
	return r
}

// Replay 执行一次 0 Token 确定性回放。
func (r *Runner) Replay(ctx context.Context, req orchestrator.ReplayRequest) (*orchestrator.ReplayResult, error) {
	// interpreter 尚未提供可持久化的完整执行状态（步输出、branch/loop 位置与
	// 当前页）的恢复入口。只按 NodeID 跳转会丢状态，并可能重复 click/type/http
	// 等副作用。收到任何恢复请求都在取浏览器句柄前安全拒绝；正常回放则在首个
	// 浏览器动作前同步落 non-resumable checkpoint，使进程崩溃后 RunManager
	// 选择“不可安全续跑 → Failed”，绝不从头重放（orchestrator SC5）。
	if req.Resume != nil {
		return nil, fmt.Errorf("replayrun: 检查点 %q 不可安全续跑；当前解释器未持久化完整执行状态，已拒绝从头重放副作用", req.Resume.Progress)
	}
	checkpoint := runmodel.Checkpoint{Progress: nonResumableProgress, At: time.Now().UTC()}
	if req.OnProgress != nil {
		req.OnProgress(checkpoint)
	}

	ref, version := splitVersionSuffix(req.SkillRef)
	version, err := r.resolveVersion(ctx, ref, version)
	if err != nil {
		return nil, err
	}
	sv, err := r.skills.GetVersion(ctx, ref, version)
	if err != nil {
		return nil, fmt.Errorf("replayrun: 载入技能版本 %s@%s 失败: %w", ref, version, err)
	}
	if sv.Status == skillpkg.StatusDeprecated {
		return nil, fmt.Errorf("replayrun: 技能版本 %s@%s 已 deprecated，拒绝回放", ref, version)
	}

	if req.Lease == nil {
		return nil, errors.New("replayrun: 回放请求未携带会话租约（编排装配缺陷），安全失败（I-6）")
	}
	client, session, page := req.Lease.BrowserSession()
	if client == nil {
		return nil, errors.New("replayrun: 会话租约无浏览器句柄（未装配驱动或空池），安全失败（I-6）")
	}

	var ipOpts []interpreter.Option
	if r.vault != nil {
		ipOpts = append(ipOpts, interpreter.WithVaultResolver(r.vault))
	}
	if r.heal != nil {
		if hook := r.heal(req.RunID, ref, version, client, session, page); hook != nil {
			ipOpts = append(ipOpts, interpreter.WithSelfHealHook(hook))
		}
	}
	ip := interpreter.NewInterpreter(r.synth, ipOpts...)

	// driver-cdp 的 network 通道按需启用；动作图遍历前做一次只读快照来
	// 挂载会话级监视，返回内容丢弃。采集失败只影响证据完整度，不改变回放。
	_, _ = client.Snapshot(ctx, &browsernode.SnapshotRequest{
		Session: session, Page: page,
		Channels: []browsernode.SnapshotChannel{browsernode.SnapshotChannel_SNAPSHOT_CHANNEL_NETWORK},
	})

	res, runErr := ip.Run(ctx, interpreter.RunRequest{
		Doc:     sv.Document,
		Inputs:  req.Inputs,
		Client:  client,
		Session: session,
		Page:    page,
	})

	// 动作后读取同一会话的网络信号。Snapshot 失败或不支持时保持空集；
	// Replay 的业务结局仍只由解释器决定。
	var network []observability.NetworkEvent
	if snapshot, snapshotErr := client.Snapshot(ctx, &browsernode.SnapshotRequest{
		Session: session, Page: page,
		Channels: []browsernode.SnapshotChannel{browsernode.SnapshotChannel_SNAPSHOT_CHANNEL_NETWORK},
	}); snapshotErr == nil {
		network = networkEvents(snapshot.GetSnapshot().GetNetwork())
	}

	// 遍历已开始的失败也携带 journal（interpreter 契约），失败留痕同样
	// 要进 observability——失败原因的可审计性正是留痕的主要价值。
	if res != nil || len(network) > 0 {
		r.mu.Lock()
		if res != nil {
			r.journals[req.RunID] = res.Journal
		}
		if len(network) > 0 {
			r.networks[req.RunID] = network
		}
		r.mu.Unlock()
	}

	if runErr != nil {
		result := &orchestrator.ReplayResult{Succeeded: false, FailReason: runErr.Error(), Checkpoint: &checkpoint}
		if res != nil {
			result.TokenCost = res.TokenCost
		}
		return result, nil
	}
	// Escalation 本 change 不产出；Checkpoint 明确保持 non-resumable，直到
	// interpreter 提供完整状态快照恢复入口前都不得伪装可续跑。
	return &orchestrator.ReplayResult{
		Outputs:    res.Outputs,
		TokenCost:  res.TokenCost,
		Succeeded:  true,
		Checkpoint: &checkpoint,
	}, nil
}

// ReplayTelemetry 消费并返回该 runID 的逐节点档案与网络摘要事件。composition
// root 会在每次 Replay 返回后立即持久化该档案；读取后删除进程内暂存，避免
// 长期运行的 daemon 按 runID 无界积累内存。
func (r *Runner) ReplayTelemetry(runID string) ([]interpreter.NodeRecord, []observability.NetworkEvent) {
	r.mu.Lock()
	defer r.mu.Unlock()
	records := r.journals[runID]
	network := r.networks[runID]
	delete(r.journals, runID)
	delete(r.networks, runID)
	return records, network
}

// networkEvents 把同一 request_id 的 BrowserNode 生命周期信号聚合为一条
// Run Store 输入。只保留 URL/方法/状态/时间；Run Store 随后仅持久化域名，
// path/query 不落库（I-5）。
func networkEvents(signals []*browsernode.NetworkSignal) []observability.NetworkEvent {
	type aggregate struct {
		event       observability.NetworkEvent
		first, last time.Time
	}
	byID := make(map[string]*aggregate)
	order := make([]string, 0)
	for i, signal := range signals {
		if signal == nil || signal.GetUrl() == "" {
			continue
		}
		key := signal.GetRequestId()
		if key == "" {
			key = fmt.Sprintf("anonymous:%d:%s:%s", i, signal.GetMethod(), signal.GetUrl())
		}
		agg := byID[key]
		if agg == nil {
			agg = &aggregate{}
			byID[key] = agg
			order = append(order, key)
		}
		agg.event.URL = signal.GetUrl()
		if signal.GetMethod() != "" {
			agg.event.Method = signal.GetMethod()
		}
		if signal.GetStatus() != 0 {
			agg.event.StatusCode = int(signal.GetStatus())
		}
		if signal.GetTimestampMs() > 0 {
			at := time.UnixMilli(signal.GetTimestampMs()).UTC()
			if agg.first.IsZero() || at.Before(agg.first) {
				agg.first = at
			}
			if agg.last.IsZero() || at.After(agg.last) {
				agg.last = at
			}
		}
	}
	events := make([]observability.NetworkEvent, 0, len(order))
	for _, key := range order {
		agg := byID[key]
		agg.event.At = agg.first
		if !agg.first.IsZero() && !agg.last.IsZero() && !agg.last.Before(agg.first) {
			agg.event.Duration = agg.last.Sub(agg.first)
		}
		events = append(events, agg.event)
	}
	return events
}

// ---------------------------------------------------------------------------
// SkillRef 版本解析
// ---------------------------------------------------------------------------
//
// 与 internal/agenttools 的 splitVersionSuffix/resolveSkillVersion 逻辑等价，
// 刻意不 import 该包：agenttools 是 MCP 工具面（依赖 registry + 工具信封），
// 回放装配层引它会把工具层语义信封拖进运行时依赖，且为未来接线埋下环依赖。

// semverSuffix 判别 skill_ref 最后一个 @ 段是否为版本后缀（形如 semver）。
var semverSuffix = regexp.MustCompile(`^\d+\.\d+\.\d+`)

// splitVersionSuffix 解析 "name@site@1.0.1" 形态：尾段像 semver 时拆出版本，
// 否则整串是 skill_ref（site 段不会匹配三段数字形态）。
func splitVersionSuffix(skillRef string) (ref, version string) {
	i := strings.LastIndex(skillRef, "@")
	if i <= 0 {
		return skillRef, ""
	}
	if tail := skillRef[i+1:]; semverSuffix.MatchString(tail) {
		return skillRef[:i], tail
	}
	return skillRef, ""
}

// resolveVersion 在未显式指定版本时经 published 清单取当前 published 版本。
// 找不到技能或无 published 版本都是基础设施失败：确定性回放不允许猜测版本。
func (r *Runner) resolveVersion(ctx context.Context, ref, version string) (string, error) {
	if version != "" {
		return version, nil
	}
	listings, err := r.skills.ListSkills(ctx, registry.SkillListFilter{})
	if err != nil {
		return "", fmt.Errorf("replayrun: 枚举技能清单失败: %w", err)
	}
	for _, l := range listings {
		if l.SkillRef == ref {
			if l.PublishedVersion == "" {
				return "", fmt.Errorf("replayrun: 技能 %s 无 published 版本，无法回放（可显式指定 @<version>）", ref)
			}
			return l.PublishedVersion, nil
		}
	}
	return "", fmt.Errorf("replayrun: 技能 %s 不存在", ref)
}
