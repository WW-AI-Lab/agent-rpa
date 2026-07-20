// replayrun_test.go 验证真实 ReplayRunner（browser-transport-runtime-wiring
// 任务 2.3）：经 bufconn 起真实 BrowserNode gRPC 客户端（fake 驱动），对
// published 技能包执行 0 Token 确定性回放（I-4）；空池安全失败（I-6）；
// SkillRef@Version 解析；%vault:% 机密解引用后全部出口无明文（I-5）。
package replayrun

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"

	"google.golang.org/grpc"

	browsernode "github.com/WW-AI-Lab/Agent-RPA/api/proto"
	"github.com/WW-AI-Lab/Agent-RPA/drivers/fake"
	"github.com/WW-AI-Lab/Agent-RPA/internal/orchestrator"
	"github.com/WW-AI-Lab/Agent-RPA/internal/registry"
	"github.com/WW-AI-Lab/Agent-RPA/internal/runmodel"
	"github.com/WW-AI-Lab/Agent-RPA/pkg/skillpkg"
)

// ---------------------------------------------------------------------------
// 测试夹具
// ---------------------------------------------------------------------------

// buildDoc 序列化技能包并断言通过 skillpkg.Validate——夹具自身先过契约门，
// 测试失败时可确定归因于 Runner 而非夹具。
func buildDoc(t *testing.T, pkg skillpkg.SkillPackage) []byte {
	t.Helper()
	doc, err := json.Marshal(pkg)
	if err != nil {
		t.Fatalf("marshal 技能包失败: %v", err)
	}
	if _, report := skillpkg.Validate(doc); !report.Valid() {
		t.Fatalf("夹具技能包未通过契约校验: %s", report.Error())
	}
	return doc
}

// minimalSkillDoc 构造最小可回放技能包（navigate + url_matches 断言，fake
// 驱动 Assert 恒 Ok）：一个 required 输入用于验证输入面接线与业务失败路径。
func minimalSkillDoc(t *testing.T, version string) []byte {
	t.Helper()
	return buildDoc(t, skillpkg.SkillPackage{
		Manifest: skillpkg.Manifest{
			SkillRef:    "replay-min@example.com",
			Version:     version,
			Site:        "example.com",
			Name:        "回放最小样例",
			Description: "真实 ReplayRunner 单测用最小技能包",
			WhenToUse:   "仅测试",
			Status:      skillpkg.StatusPublished,
		},
		IO: skillpkg.IO{
			Inputs:       map[string]skillpkg.InputSpec{"query": {Type: "string", Required: true}},
			Secrets:      []string{},
			OutputSchema: map[string]any{},
		},
		ActionGraph: skillpkg.ActionGraph{
			Entry: "n1",
			Nodes: map[string]skillpkg.Node{
				"n1": {
					Type:   skillpkg.NodeNavigate,
					Intent: "打开搜索页 ${inputs.query}",
					Args:   &skillpkg.NodeArgs{URL: "https://example.com/search"},
					Assertions: []skillpkg.Assertion{
						{Kind: skillpkg.AssertURLMatches, Expr: "^https://example\\.com/", OnFail: skillpkg.OnFailFail},
					},
					Next: skillpkg.NextDone,
				},
			},
		},
		Provenance: skillpkg.Provenance{
			ExploredBy: skillpkg.ExploredBy{Model: "fable-5", At: "2026-07-11T00:00:00Z"},
		},
	})
}

const (
	testSecretRef   = "%vault:demo.login%"
	testSecretPlain = "hunter2-Plain#1"
)

// secretSkillDoc 构造带机密引用的技能包：navigate → type(%vault:%) → done。
func secretSkillDoc(t *testing.T) []byte {
	t.Helper()
	secret := testSecretRef
	locs := []skillpkg.Locator{
		{Kind: skillpkg.LocatorCSS, Value: "#password", Rank: 1},
		{Kind: skillpkg.LocatorXPath, Value: "//input[@id='password']", Rank: 0.7},
	}
	return buildDoc(t, skillpkg.SkillPackage{
		Manifest: skillpkg.Manifest{
			SkillRef:    "replay-secret@example.com",
			Version:     "1.0.0",
			Site:        "example.com",
			Name:        "回放机密样例",
			Description: "验证机密解引用与出口脱敏",
			WhenToUse:   "仅测试",
			Status:      skillpkg.StatusPublished,
		},
		IO: skillpkg.IO{
			Inputs:       map[string]skillpkg.InputSpec{},
			Secrets:      []string{testSecretRef},
			OutputSchema: map[string]any{},
		},
		ActionGraph: skillpkg.ActionGraph{
			Entry: "n1",
			Nodes: map[string]skillpkg.Node{
				"n1": {
					Type:   skillpkg.NodeNavigate,
					Intent: "打开登录页",
					Args:   &skillpkg.NodeArgs{URL: "https://example.com/login"},
					Assertions: []skillpkg.Assertion{
						{Kind: skillpkg.AssertURLMatches, Expr: "^https://example\\.com/", OnFail: skillpkg.OnFailFail},
					},
					Next: "n2",
				},
				"n2": {
					Type:           skillpkg.NodeTypeText,
					Intent:         "输入口令",
					TargetLocators: locs,
					Args:           &skillpkg.NodeArgs{Text: &secret},
					Assertions: []skillpkg.Assertion{
						{Kind: skillpkg.AssertElementAppears, Expr: "#password", OnFail: skillpkg.OnFailFail},
					},
					Next: skillpkg.NextDone,
				},
			},
		},
		Provenance: skillpkg.Provenance{
			ExploredBy: skillpkg.ExploredBy{Model: "fable-5", At: "2026-07-11T00:00:00Z"},
		},
	})
}

// fakeSkills 是内存 SkillSource：按 "ref@version" 索引版本，记录 GetVersion
// 实际请求的版本号（版本解析断言用）。
type fakeSkills struct {
	versions map[string]*registry.SkillVersion
	listings []*registry.SkillListing
	got      []string
}

func (f *fakeSkills) GetVersion(_ context.Context, skillRef, version string) (*registry.SkillVersion, error) {
	f.got = append(f.got, version)
	if sv, ok := f.versions[skillRef+"@"+version]; ok {
		return sv, nil
	}
	return nil, registry.ErrVersionNotFound
}

func (f *fakeSkills) ListSkills(_ context.Context, _ registry.SkillListFilter) ([]*registry.SkillListing, error) {
	return f.listings, nil
}

func singleSkill(ref, version string, status skillpkg.Status, doc []byte) *fakeSkills {
	published := ""
	if status == skillpkg.StatusPublished {
		published = version
	}
	return &fakeSkills{
		versions: map[string]*registry.SkillVersion{
			ref + "@" + version: {SkillRef: ref, Version: version, Status: status, Document: doc},
		},
		listings: []*registry.SkillListing{
			{Skill: registry.Skill{SkillRef: ref}, PublishedVersion: published},
		},
	}
}

// fakeLease 是最小 SessionLease：BrowserSession 返回注入的句柄三元组。
type fakeLease struct {
	client       browsernode.BrowserNodeClient
	session      *browsernode.SessionHandle
	page         *browsernode.PageRef
	browserCalls int
}

func (l *fakeLease) ID() string                    { return "lease-1" }
func (l *fakeLease) Release(context.Context) error { return nil }
func (l *fakeLease) BrowserSession() (browsernode.BrowserNodeClient, *browsernode.SessionHandle, *browsernode.PageRef) {
	l.browserCalls++
	return l.client, l.session, l.page
}

func browserLease(t *testing.T) *fakeLease {
	t.Helper()
	return &fakeLease{
		client:  fake.NewHarness(t),
		session: &browsernode.SessionHandle{Id: "s1"},
	}
}

// fakeVault 是内存 VaultResolver。
type fakeVault map[string]string

func (v fakeVault) Resolve(_ context.Context, ref string) (string, error) {
	if plain, ok := v[ref]; ok {
		return plain, nil
	}
	return "", fmt.Errorf("fakeVault: 未知引用 %s", ref)
}

// ---------------------------------------------------------------------------
// 成功回放：0 Token + 留痕
// ---------------------------------------------------------------------------

// TestReplaySucceedsZeroTokenWithTelemetry 覆盖主路径：published 技能经真实
// gRPC 序列化路径回放成功，token_cost==0（I-4），journal 经 ReplayTelemetry
// 可取（governance 留痕接线的前提）。
func TestReplaySucceedsZeroTokenWithTelemetry(t *testing.T) {
	skills := singleSkill("replay-min@example.com", "1.0.0", skillpkg.StatusPublished, minimalSkillDoc(t, "1.0.0"))
	runner := New(skills)
	var progress runmodel.Checkpoint

	res, err := runner.Replay(context.Background(), orchestrator.ReplayRequest{
		RunID:    "run-ok",
		SkillRef: "replay-min@example.com",
		Inputs:   map[string]any{"query": "机械键盘"},
		Lease:    browserLease(t),
		OnProgress: func(cp runmodel.Checkpoint) {
			progress = cp
		},
	})
	if err != nil {
		t.Fatalf("回放应成功: %v", err)
	}
	if !res.Succeeded {
		t.Fatalf("Succeeded = false, FailReason = %q", res.FailReason)
	}
	if res.TokenCost != 0 {
		t.Fatalf("确定性回放 token_cost = %d, want 0（I-4）", res.TokenCost)
	}
	if res.Escalation != nil {
		t.Fatalf("本 change 不产出 Escalation, got %+v", res.Escalation)
	}
	if progress.Progress != nonResumableProgress || res.Checkpoint == nil || res.Checkpoint.Progress != nonResumableProgress {
		t.Fatalf("回放必须在动作前落 non-resumable checkpoint: progress=%+v result=%+v", progress, res.Checkpoint)
	}

	records, network := runner.ReplayTelemetry("run-ok")
	if len(records) == 0 {
		t.Fatal("ReplayTelemetry 应返回非空 journal")
	}
	if len(network) != 1 || network[0].URL != "https://example.com/contract/api/data" ||
		network[0].Method != "GET" || network[0].StatusCode != 200 || network[0].Duration != 123000000 {
		t.Fatalf("网络摘要未按 request_id 聚合: %+v", network)
	}
	if records[0].NodeID != "n1" {
		t.Fatalf("journal 首节点 = %q, want n1", records[0].NodeID)
	}
	if consumed, consumedNetwork := runner.ReplayTelemetry("run-ok"); consumed != nil || consumedNetwork != nil {
		t.Fatalf("ReplayTelemetry 应在读取后释放暂存, records=%d network=%d", len(consumed), len(consumedNetwork))
	}
	if unknown, _ := runner.ReplayTelemetry("run-unknown"); unknown != nil {
		t.Fatalf("未知 runID 应返回 nil journal, got %d 条", len(unknown))
	}
}

func TestNetworkEventsSkipsEmptyAndKeepsAnonymousSignalsSeparate(t *testing.T) {
	signals := []*browsernode.NetworkSignal{
		nil,
		{Url: "", RequestId: "ignored"},
		{Url: "https://one.example/a", Method: "GET", TimestampMs: 1000},
		{Url: "https://one.example/a", Method: "GET", TimestampMs: 1100},
	}
	events := networkEvents(signals)
	if len(events) != 2 {
		t.Fatalf("无 request_id 的信号不得错误合并，got %+v", events)
	}
	for _, event := range events {
		if event.URL != "https://one.example/a" || event.Method != "GET" {
			t.Fatalf("anonymous event 异常: %+v", event)
		}
	}
}

type snapshotFailClient struct{ browsernode.BrowserNodeClient }

func (c snapshotFailClient) Snapshot(context.Context, *browsernode.SnapshotRequest, ...grpc.CallOption) (*browsernode.SnapshotResponse, error) {
	return nil, errors.New("network snapshot unavailable")
}

func TestReplayNetworkCollectionFailureIsFailOpen(t *testing.T) {
	skills := singleSkill("replay-min@example.com", "1.0.0", skillpkg.StatusPublished, minimalSkillDoc(t, "1.0.0"))
	runner := New(skills)
	lease := browserLease(t)
	lease.client = snapshotFailClient{BrowserNodeClient: lease.client}
	res, err := runner.Replay(context.Background(), orchestrator.ReplayRequest{
		RunID: "run-network-unavailable", SkillRef: "replay-min@example.com",
		Inputs: map[string]any{"query": "机械键盘"}, Lease: lease,
	})
	if err != nil || res == nil || !res.Succeeded {
		t.Fatalf("网络采集失败不得改变回放结局: res=%+v err=%v", res, err)
	}
	records, network := runner.ReplayTelemetry("run-network-unavailable")
	if len(records) == 0 || network != nil {
		t.Fatalf("应保留 trace 并诚实返回空网络留痕: records=%d network=%+v", len(records), network)
	}
}

func TestReplayRejectsResumeBeforeBorrowingBrowser(t *testing.T) {
	runner := New(nil)
	lease := &fakeLease{}
	res, err := runner.Replay(context.Background(), orchestrator.ReplayRequest{
		RunID: "run-resume", Lease: lease,
		Resume: &runmodel.Checkpoint{NodeID: "n2", Progress: "2/4"},
	})
	if err == nil || !strings.Contains(err.Error(), "已拒绝从头重放副作用") {
		t.Fatalf("Resume 应安全拒绝，res=%+v err=%v", res, err)
	}
	if lease.browserCalls != 0 {
		t.Fatalf("拒绝 Resume 前不应借用浏览器，BrowserSession calls=%d", lease.browserCalls)
	}
}

// TestReplayBusinessFailureMapsToResult 验证结局映射边界：解释器层失败
// （缺必填输入）是业务性结局——ReplayResult{Succeeded:false, FailReason}
// 而非 Go error（orchestrator.ReplayRunner 契约）。
func TestReplayBusinessFailureMapsToResult(t *testing.T) {
	skills := singleSkill("replay-min@example.com", "1.0.0", skillpkg.StatusPublished, minimalSkillDoc(t, "1.0.0"))
	runner := New(skills)

	res, err := runner.Replay(context.Background(), orchestrator.ReplayRequest{
		RunID:    "run-badinput",
		SkillRef: "replay-min@example.com",
		Inputs:   map[string]any{}, // 缺必填 query
		Lease:    browserLease(t),
	})
	if err != nil {
		t.Fatalf("业务性失败不得返回 Go error: %v", err)
	}
	if res.Succeeded || res.FailReason == "" {
		t.Fatalf("应为业务失败结局, got %+v", res)
	}
	if res.TokenCost != 0 {
		t.Fatalf("失败回放 token_cost = %d, want 0", res.TokenCost)
	}
}

// ---------------------------------------------------------------------------
// I-6：无浏览器句柄安全失败
// ---------------------------------------------------------------------------

// TestReplayFailsWithoutBrowserSession 覆盖空池/未装配驱动：BrowserSession
// 返回 nil client 时 Replay 返回 Go error（基础设施失败），不触碰解释器。
func TestReplayFailsWithoutBrowserSession(t *testing.T) {
	skills := singleSkill("replay-min@example.com", "1.0.0", skillpkg.StatusPublished, minimalSkillDoc(t, "1.0.0"))
	runner := New(skills)

	_, err := runner.Replay(context.Background(), orchestrator.ReplayRequest{
		RunID:    "run-nopool",
		SkillRef: "replay-min@example.com",
		Inputs:   map[string]any{"query": "x"},
		Lease:    &fakeLease{}, // BrowserSession → (nil, nil, nil)
	})
	if err == nil || !strings.Contains(err.Error(), "I-6") {
		t.Fatalf("空池应返回 Go error（安全失败 I-6）, got %v", err)
	}

	_, err = runner.Replay(context.Background(), orchestrator.ReplayRequest{
		RunID:    "run-nolease",
		SkillRef: "replay-min@example.com",
		Inputs:   map[string]any{"query": "x"},
	})
	if err == nil {
		t.Fatal("nil 租约应返回 Go error")
	}
}

// ---------------------------------------------------------------------------
// 版本解析
// ---------------------------------------------------------------------------

// TestReplayVersionResolution 验证 SkillRef@Version 解析：带 semver 后缀按
// 精确版本加载；不带后缀经 ListSkills 取 published 版本。
func TestReplayVersionResolution(t *testing.T) {
	const ref = "replay-min@example.com"
	skills := &fakeSkills{
		versions: map[string]*registry.SkillVersion{
			ref + "@1.0.0": {SkillRef: ref, Version: "1.0.0", Status: skillpkg.StatusDeprecated, Document: minimalSkillDoc(t, "1.0.0")},
			ref + "@2.0.0": {SkillRef: ref, Version: "2.0.0", Status: skillpkg.StatusPublished, Document: minimalSkillDoc(t, "2.0.0")},
		},
		listings: []*registry.SkillListing{
			{Skill: registry.Skill{SkillRef: ref}, PublishedVersion: "2.0.0"},
		},
	}
	runner := New(skills)
	req := func(skillRef, runID string) orchestrator.ReplayRequest {
		return orchestrator.ReplayRequest{
			RunID: runID, SkillRef: skillRef,
			Inputs: map[string]any{"query": "x"}, Lease: browserLease(t),
		}
	}

	// 不带后缀：经 published 清单解析到 2.0.0。
	res, err := runner.Replay(context.Background(), req(ref, "run-pub"))
	if err != nil || !res.Succeeded {
		t.Fatalf("published 版本回放应成功: res=%+v err=%v", res, err)
	}
	if got := skills.got[len(skills.got)-1]; got != "2.0.0" {
		t.Fatalf("缺省版本应解析到 published 2.0.0, got %q", got)
	}

	// 带 @1.0.0 后缀：精确加载 1.0.0——该版本已 deprecated，诚实拒绝（Go error）。
	_, err = runner.Replay(context.Background(), req(ref+"@1.0.0", "run-dep"))
	if err == nil || !strings.Contains(err.Error(), "deprecated") {
		t.Fatalf("deprecated 版本应返回 Go error, got %v", err)
	}
	if got := skills.got[len(skills.got)-1]; got != "1.0.0" {
		t.Fatalf("带后缀应精确请求 1.0.0, got %q", got)
	}

	// 不存在的技能：基础设施失败。
	_, err = runner.Replay(context.Background(), req("ghost@example.com", "run-ghost"))
	if err == nil {
		t.Fatal("不存在的技能应返回 Go error")
	}

	// 有技能但无 published 版本：基础设施失败。
	noPub := New(&fakeSkills{
		versions: map[string]*registry.SkillVersion{},
		listings: []*registry.SkillListing{{Skill: registry.Skill{SkillRef: "draft-only@example.com"}}},
	})
	_, err = noPub.Replay(context.Background(), req("draft-only@example.com", "run-nopub"))
	if err == nil || !strings.Contains(err.Error(), "published") {
		t.Fatalf("无 published 版本应返回 Go error, got %v", err)
	}
}

func TestSplitVersionSuffix(t *testing.T) {
	cases := []struct{ in, ref, version string }{
		{"search@shop.example@1.0.1", "search@shop.example", "1.0.1"},
		{"search@shop.example", "search@shop.example", ""},
		{"plain", "plain", ""},
		{"@1.0.0", "@1.0.0", ""}, // 首位 @ 不拆
	}
	for _, c := range cases {
		ref, version := splitVersionSuffix(c.in)
		if ref != c.ref || version != c.version {
			t.Errorf("splitVersionSuffix(%q) = (%q, %q), want (%q, %q)", c.in, ref, version, c.ref, c.version)
		}
	}
}

// ---------------------------------------------------------------------------
// I-5：机密解引用后出口无明文
// ---------------------------------------------------------------------------

// TestReplaySecretNoPlaintextInOutlets 验证 vault seam：注入 VaultResolver
// 后带 %vault:% 引用的技能回放成功，Outputs 与 journal（ReplayTelemetry
// 出口）序列化后不含明文。
func TestReplaySecretNoPlaintextInOutlets(t *testing.T) {
	skills := singleSkill("replay-secret@example.com", "1.0.0", skillpkg.StatusPublished, secretSkillDoc(t))
	runner := New(skills, WithVaultResolver(fakeVault{testSecretRef: testSecretPlain}))

	res, err := runner.Replay(context.Background(), orchestrator.ReplayRequest{
		RunID:    "run-secret",
		SkillRef: "replay-secret@example.com",
		Inputs:   map[string]any{},
		Lease:    browserLease(t),
	})
	if err != nil {
		t.Fatalf("回放应成功: %v", err)
	}
	if !res.Succeeded || res.TokenCost != 0 {
		t.Fatalf("应成功且 0 Token, got %+v", res)
	}

	records, _ := runner.ReplayTelemetry("run-secret")
	if len(records) == 0 {
		t.Fatal("journal 应非空")
	}
	outlets := map[string]any{"outputs": res.Outputs, "journal": records}
	for name, v := range outlets {
		b, err := json.Marshal(v)
		if err != nil {
			t.Fatalf("序列化 %s: %v", name, err)
		}
		if strings.Contains(string(b), testSecretPlain) {
			t.Errorf("%s 泄漏机密明文（I-5）: %s", name, b)
		}
	}
}
