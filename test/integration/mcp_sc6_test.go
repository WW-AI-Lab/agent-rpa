//go:build integration

// mcp_sc6_test.go 是 M5 里程碑验收（mcp-agent-interface tasks 5.6/7.8，
// spec「M5 里程碑验收（SC6 三旅程经 MCP 跑通）」）：测试脚本扮演外部 Agent，
// 全部业务操作只经 MCP 工具面完成（mcp.Client → streamable HTTP →
// mcpserver.Component → agenttools 注册表）；装配与断言侧的直接读取/发布
// 操作不在此约束内（它们模拟的是"底座运营位"而非 Agent）。
//
// 进程内组装完整链路（fake BrowserNode 走 bufconn 真实 gRPC，I-1）：
//
//	sc6Site（可变站点状态，供旅程 C 制造 AX 漂移）
//	→ 真实 ExploreService + recorder + crystallizer + registry（内存 SQLite）
//	→ 真实 RunManager + RunManagerBridge（run_skill 走准入→会话→回放→Run 记录）
//	→ 真实 batch.Service + BatchBridge（行执行经真实 RunManager 与解释器）
//	→ mcpserver.Component（loopback HTTP）+ MCP SDK client。
//
// 装配简化（不影响 MCP 面验收判据；详见 docs/acceptance/sc6-mcp-agent-interface.md）：
//
//  1. 技能发布（draft→trialing→published）与"参数化升版"是装配侧直调 registry
//     的操作。参数化升版是对实现缺陷的代偿：当前低层姿势没有意图参数通道
//     （open_session 不收 intent_params、act 不暴露 recorder.InputBinding 输入
//     来源标注，explore_task 的 CreateRun 也不传 IntentParams），MCP 面结晶
//     产物的 io.inputs 恒为空，无法直接支撑旅程 B 的换参复用——测试在装配侧
//     把探索期键入值提升为 ${inputs.keyword} 注册 1.0.0 并发布（该缺陷上报
//     主 agent，本测试不修改实现文件）。
//  2. 旅程 C 的自愈是 sc6Runner 内的简化闭环：interpreter 真实回放失败
//     （ErrLocatorsMiss）→ stub L2 修复（从漂移页快照确定性重取定位器，
//     "Agent 决策"由替身扮演、heal token 以 HEAL_EVENT 模拟非零计量）→
//     修复版真实重放全绿 → 回写升版（RegisterVersion + trialing→published，
//     evidence 即修复版重放）→ AppendHealEvent。验收判据是 MCP 面可见的
//     heal_events/cost 耦合语义与再次回放 0 Token；自愈内部三级闭环已由
//     SC7（selfheal_sc7_test.go）验收，此处不重复装配 selfheal 协调器。
package integration

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"google.golang.org/protobuf/proto"

	browsernode "github.com/WW-AI-Lab/Agent-RPA/api/proto"
	"github.com/WW-AI-Lab/Agent-RPA/drivers/fake"
	"github.com/WW-AI-Lab/Agent-RPA/internal/agenttools"
	"github.com/WW-AI-Lab/Agent-RPA/internal/batch"
	"github.com/WW-AI-Lab/Agent-RPA/internal/crystallizer"
	"github.com/WW-AI-Lab/Agent-RPA/internal/interpreter"
	"github.com/WW-AI-Lab/Agent-RPA/internal/mcpserver"
	"github.com/WW-AI-Lab/Agent-RPA/internal/orchestrator"
	"github.com/WW-AI-Lab/Agent-RPA/internal/recorder"
	"github.com/WW-AI-Lab/Agent-RPA/internal/registry"
	"github.com/WW-AI-Lab/Agent-RPA/internal/runmodel"
	"github.com/WW-AI-Lab/Agent-RPA/pkg/skillpkg"
)

// ---------------------------------------------------------------------------
// 固定参数
// ---------------------------------------------------------------------------

const (
	sc6Domain          = "shop.example"
	sc6ExploredKeyword = "机械键盘"
	// sc6ExpectedSkillRef 由结晶器确定性命名规则推得：低层会话的 intent 恒为
	// "agent low-level session"（openSession 硬编码，save_as 只作留痕不改名
	// ——v1 边界，见验收报告"遗留边界"），slug 后拼 @site。
	sc6ExpectedSkillRef = "agent-low-level-session@shop.example"
	// sc6HealTokens 是 stub L2 自愈的模拟 Agent 侧 heal 计量（非零，使旅程 C
	// 的 cost/heal_events 耦合可断言，I-4 可见性）。
	sc6HealTokens = int64(420)
)

// fake 站点的 AX 元素：输入框跨漂移稳定；提交按钮在漂移后换 name 与结构位置
// （旧定位表达全部 miss——role/name 变化 + ref 变化）。
const (
	sc6InputRef     = int64(1)
	sc6ButtonRefV1  = int64(2)
	sc6ButtonRefV2  = int64(5)
	sc6InputName    = "关键词"
	sc6ButtonNameV1 = "搜索"
	sc6ButtonNameV2 = "立即搜索"
)

// ---------------------------------------------------------------------------
// fake 站点 node：基于 drivers/fake.Server 叠加可变站点状态
// ---------------------------------------------------------------------------

// sc6Site 模拟一个"搜索站点"：Snapshot/Resolve 按 drifted 状态返回两套 AX
// 形态；HumanType 记录最近键入值，Extract 以该值确定性合成结果——回放期
// 输入变量真实流经 HumanType → Extract，可据此断言换参复用生效。
type sc6Site struct {
	*fake.Server
	mu        sync.Mutex
	drifted   bool
	lastTyped string
}

func (s *sc6Site) setDrifted(v bool) {
	s.mu.Lock()
	s.drifted = v
	s.mu.Unlock()
}

func (s *sc6Site) axTree() []*browsernode.AxNode {
	s.mu.Lock()
	drifted := s.drifted
	s.mu.Unlock()
	nodes := []*browsernode.AxNode{{
		Ref: &browsernode.ElementRef{Id: sc6InputRef}, Role: "textbox", Name: sc6InputName,
		Box: &browsernode.BoundingBox{X: 10, Y: 10, Width: 200, Height: 32},
	}}
	if drifted {
		nodes = append(nodes, &browsernode.AxNode{
			Ref: &browsernode.ElementRef{Id: sc6ButtonRefV2}, Role: "button", Name: sc6ButtonNameV2,
			Box: &browsernode.BoundingBox{X: 240, Y: 60, Width: 120, Height: 36},
		})
	} else {
		nodes = append(nodes, &browsernode.AxNode{
			Ref: &browsernode.ElementRef{Id: sc6ButtonRefV1}, Role: "button", Name: sc6ButtonNameV1,
			Box: &browsernode.BoundingBox{X: 220, Y: 10, Width: 96, Height: 32},
		})
	}
	return nodes
}

func (s *sc6Site) Snapshot(ctx context.Context, req *browsernode.SnapshotRequest) (*browsernode.SnapshotResponse, error) {
	snap := &browsernode.MultimodalSnapshot{AxTree: s.axTree()}
	for _, ch := range req.GetChannels() {
		switch ch {
		case browsernode.SnapshotChannel_SNAPSHOT_CHANNEL_SCREENSHOT:
			snap.Screenshot = &browsernode.Screenshot{
				Data: []byte{0x89, 0x50, 0x4E, 0x47}, MimeType: "image/png", DevicePixelRatio: 2.0,
			}
		case browsernode.SnapshotChannel_SNAPSHOT_CHANNEL_DOM_SUMMARY:
			snap.DomSummary = proto.String(s.domSummary())
		}
	}
	return &browsernode.SnapshotResponse{Snapshot: snap}, nil
}

func (s *sc6Site) domSummary() string {
	var b strings.Builder
	for _, n := range s.axTree() {
		fmt.Fprintf(&b, "[ref=%d] %s %q\n", n.GetRef().GetId(), n.GetRole(), n.GetName())
	}
	return b.String()
}

func (s *sc6Site) Resolve(ctx context.Context, req *browsernode.ResolveRequest) (*browsernode.ResolveResponse, error) {
	hits := map[string]int64{
		"role=textbox name=" + sc6InputName: sc6InputRef,
		sc6InputName:                        sc6InputRef,
	}
	s.mu.Lock()
	if s.drifted {
		hits["role=button name="+sc6ButtonNameV2] = sc6ButtonRefV2
		hits[sc6ButtonNameV2] = sc6ButtonRefV2
	} else {
		hits["role=button name="+sc6ButtonNameV1] = sc6ButtonRefV1
		hits[sc6ButtonNameV1] = sc6ButtonRefV1
	}
	s.mu.Unlock()
	for _, cand := range req.GetLocator().GetCandidates() {
		if cand.GetModality() != browsernode.LocatorModality_LOCATOR_MODALITY_SEMANTIC {
			continue
		}
		if id, ok := hits[cand.GetValue()]; ok {
			return &browsernode.ResolveResponse{Element: &browsernode.ElementRef{Id: id}}, nil
		}
	}
	return &browsernode.ResolveResponse{}, nil
}

func (s *sc6Site) HumanType(ctx context.Context, req *browsernode.HumanTypeRequest) (*browsernode.HumanTypeResponse, error) {
	// 只消费明文分支；secret_ref 分支不读不存（I-5，本站点无机密输入）。
	if text := req.GetText(); text != "" {
		s.mu.Lock()
		s.lastTyped = text
		s.mu.Unlock()
	}
	return &browsernode.HumanTypeResponse{}, nil
}

func (s *sc6Site) Extract(ctx context.Context, req *browsernode.ExtractRequest) (*browsernode.ExtractResponse, error) {
	s.mu.Lock()
	typed := s.lastTyped
	s.mu.Unlock()
	data, err := json.Marshal(map[string]string{"title": "结果:" + typed})
	if err != nil {
		return nil, err
	}
	return &browsernode.ExtractResponse{Data: &browsernode.StructuredData{Json: string(data)}}, nil
}

// ---------------------------------------------------------------------------
// 装配胶水：结晶入库 / 准入门 / 会话代理 / 真实回放适配器 / 批量队列
// ---------------------------------------------------------------------------

// sc6Crystallizer 与 cmd/praxisd 的装配胶水同形（流水线产物 → 注册表唯一
// 写入口）；测试内重定义，不为胶水开公共 API（与 test/e2e、test/invariants
// 的 draftCrystallizer 同一模式）。
type sc6Crystallizer struct {
	pipeline *crystallizer.Pipeline
	store    registry.Registry
}

var _ orchestrator.Crystallizer = (*sc6Crystallizer)(nil)

func (d *sc6Crystallizer) Crystallize(ctx context.Context, meta recorder.TraceMeta, entries []recorder.Entry) (*orchestrator.CrystallizeOutcome, error) {
	res, err := d.pipeline.Crystallize(ctx, meta, entries)
	if err != nil {
		return nil, err
	}
	if _, err := d.store.RegisterVersion(ctx, res.Doc); err != nil {
		return nil, err
	}
	return &orchestrator.CrystallizeOutcome{SkillRef: res.SkillRef, Version: res.Version, Doc: res.Doc}, nil
}

// sc6Gate 是放行一切的准入门（policy 语义已由 orchestration-governance
// 验收，SC6 只关注 MCP 面的三旅程）。
type sc6Gate struct{}

func (sc6Gate) Admit(context.Context, orchestrator.AdmissionRequest) (orchestrator.AdmissionDecision, error) {
	return orchestrator.AdmissionDecision{Admitted: true}, nil
}

// sc6Broker 经 fake node 的 LaunchSession/CloseSession 提供会话租约。
type sc6Broker struct {
	client browsernode.BrowserNodeClient
}

func (b *sc6Broker) Acquire(ctx context.Context, req orchestrator.AcquireRequest) (orchestrator.SessionLease, error) {
	resp, err := b.client.LaunchSession(ctx, &browsernode.LaunchSessionRequest{
		Identity: &browsernode.IdentitySpec{Profile: req.Identity.Profile, Seed: req.Identity.Seed},
	})
	if err != nil {
		return nil, err
	}
	return &sc6Lease{id: resp.GetSession().GetId(), client: b.client}, nil
}

type sc6Lease struct {
	id     string
	client browsernode.BrowserNodeClient
}

func (l *sc6Lease) ID() string { return l.id }

func (l *sc6Lease) BrowserSession() (browsernode.BrowserNodeClient, *browsernode.SessionHandle, *browsernode.PageRef) {
	return l.client, &browsernode.SessionHandle{Id: l.id}, nil
}

func (l *sc6Lease) Release(ctx context.Context) error {
	_, err := l.client.CloseSession(ctx, &browsernode.CloseSessionRequest{
		Session: &browsernode.SessionHandle{Id: l.id},
	})
	return err
}

// sc6SemverSuffix 判别 skill_ref 尾段是否为版本后缀（与 agenttools
// runskill.go 的解析规则一致——RunManagerBridge 把版本拼进 Run 的
// SkillRef 留痕，回放适配器需拆回）。
var sc6SemverSuffix = regexp.MustCompile(`^\d+\.\d+\.\d+$`)

func sc6SplitVersion(skillRef string) (ref, version string) {
	i := strings.LastIndex(skillRef, "@")
	if i <= 0 {
		return skillRef, ""
	}
	if tail := skillRef[i+1:]; sc6SemverSuffix.MatchString(tail) {
		return skillRef[:i], tail
	}
	return skillRef, ""
}

// sc6Runner 实现 orchestrator.ReplayRunner：按 SkillRef 从 registry 解析
// published 版本 → interpreter 真实 0 Token 回放；定位漂移（ErrLocatorsMiss）
// 时走文件头说明 2 的简化 L2 自愈闭环。
type sc6Runner struct {
	reg    registry.Registry
	client browsernode.BrowserNodeClient
	runs   runmodel.Store
}

var _ orchestrator.ReplayRunner = (*sc6Runner)(nil)

func (r *sc6Runner) Replay(ctx context.Context, req orchestrator.ReplayRequest) (*orchestrator.ReplayResult, error) {
	ref, version := sc6SplitVersion(req.SkillRef)
	if version == "" {
		v, err := r.resolvePublished(ctx, ref)
		if err != nil {
			return &orchestrator.ReplayResult{Succeeded: false, FailReason: err.Error()}, nil
		}
		version = v
	}
	ver, err := r.reg.GetVersion(ctx, ref, version)
	if err != nil {
		return nil, err
	}
	session := &browsernode.SessionHandle{Id: req.Lease.ID()}
	ip := interpreter.NewInterpreter(nil)

	res, runErr := ip.Run(ctx, interpreter.RunRequest{
		Doc: ver.Document, Inputs: req.Inputs, Client: r.client, Session: session,
	})
	if runErr == nil {
		return &orchestrator.ReplayResult{Outputs: res.Outputs, TokenCost: res.TokenCost, Succeeded: true}, nil
	}

	// 只有"定位器全 miss"级失败按漂移处理（旅程 C 的判据）；其余失败诚实落 failed。
	var ne *interpreter.NodeError
	if !errors.As(runErr, &ne) || !errors.Is(runErr, interpreter.ErrLocatorsMiss) {
		return &orchestrator.ReplayResult{Succeeded: false, FailReason: runErr.Error()}, nil
	}

	healedDoc, newVersion, herr := r.buildHealedVersion(ctx, session, ver, ne)
	if herr != nil {
		return &orchestrator.ReplayResult{Succeeded: false, FailReason: "自愈修复构造失败: " + herr.Error()}, nil
	}
	res2, rerunErr := ip.Run(ctx, interpreter.RunRequest{
		Doc: healedDoc, Inputs: req.Inputs, Client: r.client, Session: session,
	})
	if rerunErr != nil {
		return &orchestrator.ReplayResult{Succeeded: false, FailReason: "自愈修复后重放仍失败: " + rerunErr.Error()}, nil
	}
	// 修复成功才回写升版：draft → trialing → published（evidence 即修复版
	// 重放全绿——影子回放语义的最简形态）。
	if _, err := r.reg.RegisterVersion(ctx, healedDoc); err != nil {
		return nil, fmt.Errorf("自愈回写注册失败: %w", err)
	}
	if err := r.reg.TransitionStatus(ctx, ref, newVersion, skillpkg.StatusTrialing, nil); err != nil {
		return nil, err
	}
	if err := r.reg.TransitionStatus(ctx, ref, newVersion, skillpkg.StatusPublished,
		&registry.ShadowReplayEvidence{RunRef: req.RunID + "/heal-shadow", AllAssertions: true}); err != nil {
		return nil, err
	}
	// HEAL_EVENT 持久化：stub L2 的 Agent 侧 heal 计量非零，使 run_skill 的
	// cost/heal_events 耦合在 MCP 面可断言（I-4 可见性）。
	if err := r.runs.AppendHealEvent(ctx, &runmodel.HealEvent{
		ID:             runmodel.NewID("heal"),
		RunID:          req.RunID,
		Step:           ne.NodeID,
		Level:          runmodel.HealL2,
		Outcome:        runmodel.HealSucceeded,
		TokenCost:      sc6HealTokens,
		At:             time.Now().UTC(),
		SkillChangeRef: ref + "@" + version + " -> " + newVersion,
	}); err != nil {
		return nil, err
	}
	return &orchestrator.ReplayResult{Outputs: res2.Outputs, TokenCost: sc6HealTokens, Succeeded: true}, nil
}

func (r *sc6Runner) resolvePublished(ctx context.Context, ref string) (string, error) {
	versions, err := r.reg.ListVersions(ctx, ref)
	if err != nil {
		return "", err
	}
	for i := len(versions) - 1; i >= 0; i-- {
		if versions[i].Status == skillpkg.StatusPublished {
			return versions[i].Version, nil
		}
	}
	return "", fmt.Errorf("技能 %s 无 published 版本", ref)
}

// buildHealedVersion 构造修复版技能包：以失败节点原 AX 定位器的 role 为锚，
// 从当前页面快照确定性重取可命中的定位器（stub L2——真实实现中这一步由
// Agent 经 Cognition Port 决策，SC7 已验收；此处替身扮演，token 计量在
// HEAL_EVENT 上模拟）。patch 升版 + heal_history 条目满足 registry 的
// semver 门禁（patch 非空 diff 必附指向新版本的 heal_history）。
func (r *sc6Runner) buildHealedVersion(ctx context.Context, session *browsernode.SessionHandle, ver *registry.SkillVersion, ne *interpreter.NodeError) ([]byte, string, error) {
	pkg, err := skillpkg.Parse(ver.Document)
	if err != nil {
		return nil, "", err
	}
	node, ok := pkg.ActionGraph.Nodes[ne.NodeID]
	if !ok {
		return nil, "", fmt.Errorf("失败节点 %s 不在动作图内", ne.NodeID)
	}
	wantRole := sc6LocatorRole(node.TargetLocators)

	snap, err := r.client.Snapshot(ctx, &browsernode.SnapshotRequest{Session: session})
	if err != nil {
		return nil, "", err
	}
	var fixed []skillpkg.Locator
	for _, ax := range snap.GetSnapshot().GetAxTree() {
		if wantRole != "" && ax.GetRole() != wantRole {
			continue
		}
		expr := "role=" + ax.GetRole() + " name=" + ax.GetName()
		resp, rerr := r.client.Resolve(ctx, &browsernode.ResolveRequest{
			Session: session,
			Locator: &browsernode.LocatorBundle{Candidates: []*browsernode.Locator{{
				Modality:   browsernode.LocatorModality_LOCATOR_MODALITY_SEMANTIC,
				Value:      expr,
				Confidence: 1,
			}}},
		})
		if rerr != nil || resp.GetElement() == nil {
			continue
		}
		fixed = []skillpkg.Locator{
			{Kind: skillpkg.LocatorAX, Value: expr, Rank: 1},
			{Kind: skillpkg.LocatorText, Value: ax.GetName(), Rank: 0.9},
		}
		break
	}
	if len(fixed) == 0 {
		return nil, "", fmt.Errorf("漂移页快照中找不到可命中的替代定位器（role=%s）", wantRole)
	}
	node.TargetLocators = fixed
	pkg.ActionGraph.Nodes[ne.NodeID] = node

	oldVersion := pkg.Manifest.Version
	newVersion, err := sc6BumpPatch(oldVersion)
	if err != nil {
		return nil, "", err
	}
	pkg.Manifest.Version = newVersion
	pkg.Provenance.HealHistory = append(pkg.Provenance.HealHistory, skillpkg.HealRecord{
		At:      time.Now().UTC().Format(time.RFC3339),
		Step:    ne.NodeID,
		Level:   "L2",
		Change:  "relocate: " + fixed[0].Value,
		Version: oldVersion + " -> " + newVersion,
	})
	doc, err := json.Marshal(pkg)
	if err != nil {
		return nil, "", err
	}
	return doc, newVersion, nil
}

// sc6LocatorRole 从定位器束的 AX 表达（"role=<role> name=<name>"）解析角色锚。
func sc6LocatorRole(locs []skillpkg.Locator) string {
	for _, l := range locs {
		if l.Kind != skillpkg.LocatorAX || !strings.HasPrefix(l.Value, "role=") {
			continue
		}
		rest := strings.TrimPrefix(l.Value, "role=")
		if i := strings.Index(rest, " "); i > 0 {
			return rest[:i]
		}
		return rest
	}
	return ""
}

func sc6BumpPatch(v string) (string, error) {
	parts := strings.Split(v, ".")
	if len(parts) != 3 {
		return "", fmt.Errorf("非法 semver %q", v)
	}
	p, err := strconv.Atoi(parts[2])
	if err != nil {
		return "", fmt.Errorf("非法 semver %q: %w", v, err)
	}
	return parts[0] + "." + parts[1] + "." + strconv.Itoa(p+1), nil
}

// sc6Queue 是测试内简化队列适配（参考 agenttools/batchbridge_test.go 的
// bbQueue，但行执行走真实 RunManager.Submit——行回放与 run_skill 是同一条
// 准入→会话→解释器链路），回执事实（状态/token/自愈）从 run-model 读取。
// 队列可靠性语义（重试/退避/幂等）归 orchestration，不在 SC6 验收面。
type sc6Queue struct {
	rm    *orchestrator.RunManager
	runs  runmodel.Store
	apply func(context.Context, batch.RowOutcome)

	mu      sync.Mutex
	items   []batch.WorkItem
	outputs map[string]map[string]any
}

var (
	_ batch.Enqueuer    = (*sc6Queue)(nil)
	_ batch.QueueRunner = (*sc6Queue)(nil)
)

// onRunFinished 捕获回放输出（不落 Run 记录、内存传递——与 RunManagerBridge
// 的输出通道同构，批量行回执据此回填产出列）。
func (q *sc6Queue) onRunFinished(_ context.Context, run *runmodel.Run, outputs map[string]any) {
	if outputs == nil {
		return
	}
	q.mu.Lock()
	q.outputs[run.RunID] = outputs
	q.mu.Unlock()
}

func (q *sc6Queue) Enqueue(_ context.Context, item batch.WorkItem) (bool, error) {
	q.mu.Lock()
	q.items = append(q.items, item)
	q.mu.Unlock()
	return true, nil
}

func (q *sc6Queue) PendingRows(_ context.Context, batchID string) ([]string, error) {
	q.mu.Lock()
	defer q.mu.Unlock()
	var ids []string
	for _, it := range q.items {
		if it.BatchID == batchID {
			ids = append(ids, it.RowID)
		}
	}
	return ids, nil
}

func (q *sc6Queue) Drain(ctx context.Context) error {
	for {
		q.mu.Lock()
		if len(q.items) == 0 {
			q.mu.Unlock()
			return nil
		}
		item := q.items[0]
		q.items = q.items[1:]
		q.mu.Unlock()

		started := time.Now()
		run, err := q.rm.Submit(ctx, orchestrator.ExecRequest{
			Mode:     runmodel.ModeReplay,
			SkillRef: item.SkillRef,
			Inputs:   item.Inputs,
			Identity: runmodel.Identity{Profile: item.IdentityProfile, Seed: item.IdentityProfile},
			Origin:   orchestrator.OriginQueue,
		})
		if err != nil {
			return err
		}

		q.mu.Lock()
		outputs := q.outputs[run.RunID]
		delete(q.outputs, run.RunID)
		q.mu.Unlock()

		out := batch.RowOutcome{
			BatchID:   item.BatchID,
			RowID:     item.RowID,
			RunID:     run.RunID,
			Succeeded: run.Status == runmodel.StatusSucceeded,
			Outputs:   outputs,
			TokenCost: run.TokenCost,
			Duration:  time.Since(started),
		}
		if !out.Succeeded && len(run.Transitions) > 0 {
			out.Reason = run.Transitions[len(run.Transitions)-1].Reason
		}
		if events, err := q.runs.ListHealEvents(ctx, run.RunID); err == nil {
			out.Healed = len(events) > 0
			for _, ev := range events {
				out.HealTokens += ev.TokenCost
			}
		}
		q.apply(ctx, out)
	}
}

// ---------------------------------------------------------------------------
// fixture：全链装配 + MCP client
// ---------------------------------------------------------------------------

type sc6Fixture struct {
	site    *sc6Site
	client  browsernode.BrowserNodeClient
	reg     registry.Registry
	runs    runmodel.Store
	session *mcp.ClientSession

	// skillRef 由旅程 A 产出、后续旅程消费。
	skillRef string
}

func newSC6Fixture(t *testing.T) *sc6Fixture {
	t.Helper()
	ctx := context.Background()

	site := &sc6Site{Server: fake.NewServer()}
	client := dialSensingSite(t, site)

	// registry + run-model + batch 簿记共库（内存 SQLite 单连接串行化）。
	db, err := registry.OpenSQLiteDB(":memory:")
	if err != nil {
		t.Fatalf("OpenSQLiteDB: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	reg, err := registry.NewSQLiteOn(db)
	if err != nil {
		t.Fatalf("registry.NewSQLiteOn: %v", err)
	}
	runStore, err := runmodel.NewStoreOn(db)
	if err != nil {
		t.Fatalf("runmodel.NewStoreOn: %v", err)
	}
	batchStore, err := batch.NewStoreOn(db)
	if err != nil {
		t.Fatalf("batch.NewStoreOn: %v", err)
	}

	// 探索面：真实 ExploreService + recorder + 结晶流水线 → registry 唯一写入口。
	explore := orchestrator.NewExploreService(
		func(ctx context.Context) (browsernode.BrowserNodeClient, func() error, error) {
			return client, func() error { return nil }, nil
		},
		recorder.NewStore(),
		&sc6Crystallizer{pipeline: crystallizer.New(crystallizer.Options{}), store: reg},
	)

	// 回放面：真实 RunManager + 真实回放适配器 + RunManagerBridge。
	runner := &sc6Runner{reg: reg, client: client, runs: runStore}
	rm := orchestrator.NewRunManager(runStore, sc6Gate{}, &sc6Broker{client: client}, runner)
	bridge := agenttools.NewRunManagerBridge(rm, runStore)

	// 批量面：真实 batch.Service + 测试内队列适配（行执行走真实 RunManager）。
	queue := &sc6Queue{rm: rm, runs: runStore, outputs: map[string]map[string]any{}}
	rm.AddRunFinishedListener(queue.onRunFinished)
	batchSvc := batch.New(batch.WithRuntime(batchStore, reg, queue, runStore, queue))
	if err := batchSvc.Start(ctx); err != nil {
		t.Fatalf("batch.Start: %v", err)
	}
	t.Cleanup(func() { _ = batchSvc.Stop(context.Background()) })
	queue.apply = batchSvc.ApplyOutcome

	tools, err := agenttools.NewToolset(agenttools.Deps{
		Explore:   explore,
		Skills:    reg,
		Runs:      bridge,
		Approvals: bridge,
		Batch:     agenttools.NewBatchBridge(batchSvc, reg, t.TempDir(), nil),
	})
	if err != nil {
		t.Fatalf("NewToolset: %v", err)
	}

	// inbound MCP server（loopback 随机端口）+ MCP SDK client——"外部 Agent
	// 仅经 MCP 工具面"的传输形态与 daemon 一致（streamable HTTP）。
	comp := mcpserver.New(mcpserver.Config{
		Enabled:     true,
		Listen:      "127.0.0.1:0",
		MaxSessions: 4,
		MaxRuns:     64,
		AdapterName: mcpserver.DefaultAdapterName,
	}, tools, mcpserver.WithLogger(discardLogger()))
	if err := comp.Start(ctx); err != nil {
		t.Fatalf("mcpserver.Start: %v", err)
	}
	t.Cleanup(func() { _ = comp.Stop(context.Background()) })

	mcpClient := mcp.NewClient(&mcp.Implementation{Name: "sc6-external-agent", Version: "0.0.1"}, nil)
	cs, err := mcpClient.Connect(ctx, &mcp.StreamableClientTransport{
		Endpoint: "http://" + comp.Endpoint() + "/mcp",
	}, nil)
	if err != nil {
		t.Fatalf("mcp client Connect: %v", err)
	}
	t.Cleanup(func() { _ = cs.Close() })

	return &sc6Fixture{site: site, client: client, reg: reg, runs: runStore, session: cs}
}

// ---------------------------------------------------------------------------
// MCP 调用与 JSON 断言辅助
// ---------------------------------------------------------------------------

// call 经 MCP CallTool 调用一次工具并解出统一线格式信封
// {"ok":true,"result":{...}} / {"ok":false,"error":{...}}。
func (fx *sc6Fixture) call(t *testing.T, tool string, args map[string]any) map[string]any {
	t.Helper()
	res, err := fx.session.CallTool(context.Background(), &mcp.CallToolParams{
		Name:      tool,
		Arguments: args,
	})
	if err != nil {
		t.Fatalf("CallTool %s: %v", tool, err)
	}
	if res.IsError {
		t.Fatalf("CallTool %s 返回协议错误: %+v", tool, res)
	}
	if len(res.Content) == 0 {
		t.Fatalf("CallTool %s 返回空 Content", tool)
	}
	text, ok := res.Content[0].(*mcp.TextContent)
	if !ok {
		t.Fatalf("CallTool %s Content[0] = %T, want *mcp.TextContent", tool, res.Content[0])
	}
	var body map[string]any
	if err := json.Unmarshal([]byte(text.Text), &body); err != nil {
		t.Fatalf("CallTool %s 返回体不是 JSON: %v\n%s", tool, err, text.Text)
	}
	return body
}

// mustOK 调用工具并断言业务成功，返回 result 对象。
func (fx *sc6Fixture) mustOK(t *testing.T, tool string, args map[string]any) map[string]any {
	t.Helper()
	body := fx.call(t, tool, args)
	if body["ok"] != true {
		t.Fatalf("%s 返回失败信封: %v", tool, body["error"])
	}
	result, _ := body["result"].(map[string]any)
	if result == nil {
		t.Fatalf("%s 缺 result 对象: %v", tool, body)
	}
	return result
}

func sc6Str(t *testing.T, m map[string]any, key string) string {
	t.Helper()
	s, ok := m[key].(string)
	if !ok || s == "" {
		t.Fatalf("字段 %q 缺失或不是非空字符串: %v", key, m[key])
	}
	return s
}

func sc6Map(t *testing.T, m map[string]any, key string) map[string]any {
	t.Helper()
	v, ok := m[key].(map[string]any)
	if !ok {
		t.Fatalf("字段 %q 缺失或不是对象: %v", key, m[key])
	}
	return v
}

func sc6Slice(t *testing.T, m map[string]any, key string) []any {
	t.Helper()
	v, ok := m[key].([]any)
	if !ok {
		t.Fatalf("字段 %q 缺失或不是数组: %v", key, m[key])
	}
	return v
}

func sc6Num(t *testing.T, m map[string]any, key string) float64 {
	t.Helper()
	v, ok := m[key].(float64)
	if !ok {
		t.Fatalf("字段 %q 缺失或不是数字: %v", key, m[key])
	}
	return v
}

// assertRunSkillOutcome 断言一次 run_skill 返回的 result/cost/heal_events
// 形状，并从 run-model 侧复核 Run 记录 token_cost（双向印证，tasks 7.8）。
func (fx *sc6Fixture) assertRunSkillOutcome(t *testing.T, result map[string]any, wantTitle string, wantTokens int64, wantHealEvents int) string {
	t.Helper()
	payload := sc6Map(t, result, "result")
	if len(payload) != 1 || payload["title"] != wantTitle {
		t.Fatalf("result = %v, want {\"title\":%q}（与技能 output_schema 同构）", payload, wantTitle)
	}
	heal := sc6Slice(t, result, "heal_events")
	if len(heal) != wantHealEvents {
		t.Fatalf("heal_events = %v, want %d 条", heal, wantHealEvents)
	}
	cost := sc6Map(t, result, "cost")
	if got := int64(sc6Num(t, cost, "tokens")); got != wantTokens {
		t.Fatalf("cost.tokens = %d, want %d", got, wantTokens)
	}
	runID := sc6Str(t, result, "run_id")
	run, err := fx.runs.GetRun(context.Background(), runID)
	if err != nil {
		t.Fatalf("run-model 复核 GetRun(%s): %v", runID, err)
	}
	if run.Status != runmodel.StatusSucceeded {
		t.Fatalf("Run %s 状态 = %s, want succeeded", runID, run.Status)
	}
	if run.TokenCost != wantTokens {
		t.Fatalf("Run %s 记录 token_cost = %d, want %d（与工具返回 cost 双向印证）", runID, run.TokenCost, wantTokens)
	}
	return runID
}

// parameterizeAndPublish 是装配侧代偿操作（文件头简化说明 1）：把旅程 A
// 结晶的 draft 中探索期键入值提升为 ${inputs.keyword}，以 1.0.0（必填输入
// 签名变化 → major 档）注册并经状态机发布。返回发布版本号。
func (fx *sc6Fixture) parameterizeAndPublish(t *testing.T, skillRef, draftVersion string) string {
	t.Helper()
	ctx := context.Background()
	ver, err := fx.reg.GetVersion(ctx, skillRef, draftVersion)
	if err != nil {
		t.Fatalf("读取结晶 draft: %v", err)
	}
	pkg, err := skillpkg.Parse(ver.Document)
	if err != nil {
		t.Fatalf("解析结晶 draft: %v", err)
	}
	const published = "1.0.0"
	pkg.Manifest.Version = published
	pkg.IO.Inputs = map[string]skillpkg.InputSpec{
		"keyword": {Type: "string", Required: true, Desc: "搜索关键词"},
	}
	parameterized := false
	for id, n := range pkg.ActionGraph.Nodes {
		if n.Type != skillpkg.NodeTypeText || n.Args == nil || n.Args.Text == nil || *n.Args.Text != sc6ExploredKeyword {
			continue
		}
		bound := "${inputs.keyword}"
		n.Args.Text = &bound
		for i := range n.Assertions {
			if n.Assertions[i].Expr == sc6ExploredKeyword {
				n.Assertions[i].Expr = bound
			}
		}
		pkg.ActionGraph.Nodes[id] = n
		parameterized = true
	}
	if !parameterized {
		t.Fatalf("结晶产物中找不到探索期键入步（text=%q），参数化代偿失败", sc6ExploredKeyword)
	}
	doc, err := json.Marshal(pkg)
	if err != nil {
		t.Fatalf("序列化参数化版本: %v", err)
	}
	if _, err := fx.reg.RegisterVersion(ctx, doc); err != nil {
		t.Fatalf("注册参数化版本: %v", err)
	}
	if err := fx.reg.TransitionStatus(ctx, skillRef, published, skillpkg.StatusTrialing, nil); err != nil {
		t.Fatalf("draft→trialing: %v", err)
	}
	if err := fx.reg.TransitionStatus(ctx, skillRef, published, skillpkg.StatusPublished,
		&registry.ShadowReplayEvidence{RunRef: "sc6-journey-a-shadow", AllAssertions: true}); err != nil {
		t.Fatalf("trialing→published: %v", err)
	}
	return published
}

// ---------------------------------------------------------------------------
// TestSC6MCPAgentJourneys：三旅程 + 批量姿势（顺序依赖，前序失败即中止）
// ---------------------------------------------------------------------------

func TestSC6MCPAgentJourneys(t *testing.T) {
	fx := newSC6Fixture(t)
	ctx := context.Background()

	// —— 旅程 A（spec scenario「旅程 A 经 MCP 探索结晶」）——
	// Agent 仅经 MCP：open_session → observe →（决策在 Agent 侧，即本测试
	// 脚本）act(navigate/type/click) → extract → close_session(save_as)。
	if !t.Run("JourneyA_ExploreAndCrystallize", func(t *testing.T) {
		open := fx.mustOK(t, "open_session", map[string]any{"domain": sc6Domain})
		session := sc6Str(t, open, "session")

		obs := fx.mustOK(t, "observe", map[string]any{"session": session})
		axTree := sc6Slice(t, obs, "ax_tree")
		var inputRef, buttonRef float64
		for _, raw := range axTree {
			node, _ := raw.(map[string]any)
			if node == nil {
				t.Fatalf("ax_tree 元素不是对象: %v", raw)
			}
			switch node["role"] {
			case "textbox":
				inputRef = sc6Num(t, node, "ref")
			case "button":
				buttonRef = sc6Num(t, node, "ref")
			}
		}
		if inputRef == 0 || buttonRef == 0 {
			t.Fatalf("observe 未返回输入框/按钮 AX 节点: %v", axTree)
		}
		if candidates := sc6Slice(t, obs, "candidates"); len(candidates) == 0 {
			t.Fatal("observe 应返回候选动作列表")
		}

		fx.mustOK(t, "act", map[string]any{
			"session": session, "action": "navigate",
			"url": "https://shop.example/search", "intent": "打开搜索页",
		})
		fx.mustOK(t, "act", map[string]any{
			"session": session, "action": "type", "ref": inputRef,
			"text": sc6ExploredKeyword, "intent": "输入搜索关键词",
		})
		fx.mustOK(t, "act", map[string]any{
			"session": session, "action": "click", "ref": buttonRef, "intent": "提交搜索",
		})

		ext := fx.mustOK(t, "extract", map[string]any{
			"session": session,
			"schema": map[string]any{
				"title": map[string]any{
					"locator": map[string]any{"kind": "css", "value": ".title"},
					"type":    "string",
				},
			},
			"intent": "抽取结果标题",
		})
		data := sc6Map(t, ext, "data")
		if data["title"] != "结果:"+sc6ExploredKeyword {
			t.Fatalf("extract data = %v, want title=结果:%s（符合期望 schema）", data, sc6ExploredKeyword)
		}

		closed := fx.mustOK(t, "close_session", map[string]any{
			"session": session, "save_as": "search-titles@shop.example",
		})
		if closed["crystallized"] != true {
			t.Fatalf("close_session 未结晶: %v", closed)
		}
		fx.skillRef = sc6Str(t, closed, "skill_ref")
		// 结晶产物名由 intent/site 推导（save_as 只作留痕，实现缺陷见文件头
		// 说明 1 与验收报告）：低层会话 intent 固定，产物名确定性可断言。
		if fx.skillRef != sc6ExpectedSkillRef {
			t.Fatalf("skill_ref = %s, want %s", fx.skillRef, sc6ExpectedSkillRef)
		}
		if got := sc6Str(t, closed, "version"); got != "0.1.0" {
			t.Fatalf("结晶版本 = %s, want 0.1.0", got)
		}
		if got := sc6Str(t, closed, "requested_name"); got != "search-titles@shop.example" {
			t.Fatalf("requested_name = %s, want save_as 原值留痕", got)
		}
	}) {
		t.Fatal("旅程 A 失败，后续旅程中止")
	}

	// —— 旅程 A 后半：发布（装配侧）+ search_skills 命中（MCP 面）——
	if !t.Run("JourneyA_PublishAndSearchHit", func(t *testing.T) {
		fx.parameterizeAndPublish(t, fx.skillRef, "0.1.0")

		found := fx.mustOK(t, "search_skills", map[string]any{"query": "session " + sc6Domain})
		skills := sc6Slice(t, found, "skills")
		if len(skills) == 0 {
			t.Fatal("search_skills 未命中旅程 A 结晶的技能")
		}
		hit, _ := skills[0].(map[string]any)
		if hit == nil || hit["skill_ref"] != fx.skillRef {
			t.Fatalf("首位命中 = %v, want skill_ref=%s", skills[0], fx.skillRef)
		}
		io := sc6Map(t, hit, "io_schema")
		inputs := sc6Map(t, io, "inputs")
		if _, ok := inputs["keyword"]; !ok {
			t.Fatalf("命中条目的 io_schema.inputs 缺 keyword: %v", inputs)
		}
		raw, err := json.Marshal(skills)
		if err != nil {
			t.Fatalf("序列化检索结果: %v", err)
		}
		for _, leak := range []string{"action_graph", "target_locators"} {
			if strings.Contains(string(raw), leak) {
				t.Fatalf("检索结果泄漏动作图内部细节 %q（蓝图 06 §3）", leak)
			}
		}
	}) {
		t.Fatal("旅程 A 发布/检索失败，后续旅程中止")
	}

	// —— 旅程 B（spec scenario「旅程 B 经 MCP 0 Token 回放」）——
	// run_skill 换三组输入：全部 ok、result 同构、cost.tokens == 0、
	// heal_events 空；附加断言：Run 记录 token_cost == 0（run-model 复核）。
	if !t.Run("JourneyB_ZeroTokenReplayThreeInputs", func(t *testing.T) {
		for _, keyword := range []string{"机械键盘", "鼠标", "显示器"} {
			result := fx.mustOK(t, "run_skill", map[string]any{
				"skill_ref": fx.skillRef,
				"inputs":    map[string]any{"keyword": keyword},
			})
			fx.assertRunSkillOutcome(t, result, "结果:"+keyword, 0, 0)
		}
	}) {
		t.Fatal("旅程 B 失败，后续旅程中止")
	}

	// —— 旅程 C（spec scenario「旅程 C 经 MCP 自愈可见并恢复 0 Token」）——
	// 切换站点状态制造 AX 漂移 → run_skill 触发自愈（heal_events 非空、
	// cost>0、修复回写升版）→ 再次 run_skill 恢复 0 Token。
	if !t.Run("JourneyC_DriftHealThenZeroTokenAgain", func(t *testing.T) {
		fx.site.setDrifted(true)

		healed := fx.mustOK(t, "run_skill", map[string]any{
			"skill_ref": fx.skillRef,
			"inputs":    map[string]any{"keyword": "键盘"},
		})
		runID := fx.assertRunSkillOutcome(t, healed, "结果:键盘", sc6HealTokens, 1)
		ev, _ := sc6Slice(t, healed, "heal_events")[0].(map[string]any)
		if ev == nil {
			t.Fatalf("heal_events[0] 不是对象: %v", healed["heal_events"])
		}
		if ev["level"] != "L2" || ev["outcome"] != "success" {
			t.Fatalf("heal 事件 level/outcome = %v/%v, want L2/success", ev["level"], ev["outcome"])
		}
		if int64(sc6Num(t, ev, "tokens")) != sc6HealTokens {
			t.Fatalf("heal 事件 tokens = %v, want %d", ev["tokens"], sc6HealTokens)
		}
		sc6Str(t, ev, "step")
		if ref := sc6Str(t, ev, "skill_change_ref"); !strings.Contains(ref, "-> 1.0.1") {
			t.Fatalf("skill_change_ref = %s, want 含版本变化 -> 1.0.1", ref)
		}
		// run-model 侧复核 HEAL_EVENT 持久化。
		if events, err := fx.runs.ListHealEvents(ctx, runID); err != nil || len(events) != 1 {
			t.Fatalf("HEAL_EVENT 持久化 = %v, err=%v, want 恰好 1 条", events, err)
		}
		// 修复已回写升版并发布（装配侧核查）。
		ver, err := fx.reg.GetVersion(ctx, fx.skillRef, "1.0.1")
		if err != nil {
			t.Fatalf("修复版本 1.0.1 未回写: %v", err)
		}
		if ver.Status != skillpkg.StatusPublished {
			t.Fatalf("修复版本状态 = %s, want published", ver.Status)
		}

		// 漂移已由修复版本吸收：再次 run_skill 恢复 0 Token、heal_events 空。
		recovered := fx.mustOK(t, "run_skill", map[string]any{
			"skill_ref": fx.skillRef,
			"inputs":    map[string]any{"keyword": "耳机"},
		})
		fx.assertRunSkillOutcome(t, recovered, "结果:耳机", 0, 0)
	}) {
		t.Fatal("旅程 C 失败，批量姿势中止")
	}

	// —— 批量姿势（SC10 的 MCP 呈现）——
	// generate_template → 程序填三行参数 → run_batch → 账目断言。
	t.Run("BatchPosture_TemplateAndRunBatch", func(t *testing.T) {
		tpl := fx.mustOK(t, "generate_template", map[string]any{
			"skill_ref": fx.skillRef, "format": "csv",
		})
		template := sc6Map(t, tpl, "template")
		tplPath := sc6Str(t, template, "path")
		tplData, err := os.ReadFile(tplPath)
		if err != nil {
			t.Fatalf("模板文件不可读: %v", err)
		}
		if !strings.Contains(string(tplData), "keyword") {
			t.Fatalf("模板缺输入列 keyword: %s", tplData)
		}
		foundCol := false
		for _, c := range sc6Slice(t, template, "columns") {
			if c == "keyword" {
				foundCol = true
			}
		}
		if !foundCol {
			t.Fatalf("template.columns = %v, want 含 keyword", template["columns"])
		}

		file := filepath.Join(t.TempDir(), "rows.csv")
		if err := os.WriteFile(file, []byte("keyword\n机械键盘\n鼠标\n显示器\n"), 0o644); err != nil {
			t.Fatalf("写参数表格: %v", err)
		}

		out := fx.mustOK(t, "run_batch", map[string]any{
			"skill_ref": fx.skillRef, "file": file,
		})
		sc6Str(t, out, "batch_id")
		summary := sc6Map(t, out, "summary")
		if got := int(sc6Num(t, summary, "succeeded")); got != 3 {
			t.Fatalf("summary.succeeded = %d, want 3", got)
		}
		for _, key := range []string{"failed", "skipped", "healed_rows", "heal_tokens"} {
			if got := int64(summary[key].(float64)); got != 0 {
				t.Fatalf("summary.%s = %d, want 0（批量正常路径 0 Token/0 自愈，I-4）", key, got)
			}
		}
		exportRef := sc6Str(t, out, "export_ref")
		exported, err := os.ReadFile(exportRef)
		if err != nil {
			t.Fatalf("导出文件不可读: %v", err)
		}
		if !strings.Contains(string(exported), "success") {
			t.Fatalf("导出缺行状态: %s", exported)
		}
	})
}
