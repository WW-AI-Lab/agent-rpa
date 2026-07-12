// invariant_guard_test.go 是不变量守护测试（tasks 4.1/6.2/6.3/6.4）：
//   - I-4：纯确定性回放 token_cost==0 且零断言通过（反例在 assert_test.go
//     的自愈用例与 shadow 门禁用例）；
//   - I-2：同技能同输入两次回放的采样时序不逐帧相同（重采样非复刻）；
//     携带逐帧轨迹/固定时序字段的技能包在任何浏览器动作前被拒；
//   - I-5：机密解引用后，产出/journal/错误信息全部出口不含明文。
package interpreter

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	browsernode "github.com/WW-AI-Lab/Agent-RPA/api/proto"
	"github.com/WW-AI-Lab/Agent-RPA/pkg/skillpkg"
)

// guardPkg 构造覆盖交互+抽取的最小回放图：navigate → type(机密) → click →
// extract → done。
func guardPkg() *skillpkg.SkillPackage {
	locs := []skillpkg.Locator{{Kind: skillpkg.LocatorAX, Value: "role=textbox", Rank: 0.9}}
	return &skillpkg.SkillPackage{
		IO: skillpkg.IO{
			Inputs:  map[string]skillpkg.InputSpec{"q": {Type: "string", Required: true}},
			Secrets: []string{testSecretRef},
			OutputSchema: map[string]any{
				"type": "object", "properties": map[string]any{"echo": map[string]any{"type": "string"}},
			},
		},
		ActionGraph: skillpkg.ActionGraph{
			Entry: "n1",
			Nodes: map[string]skillpkg.Node{
				"n1": {Type: skillpkg.NodeNavigate, Intent: "打开登录页", Next: "n2",
					Args: &skillpkg.NodeArgs{URL: "https://example.com/login"}},
				"n2": {Type: skillpkg.NodeTypeText, Intent: "输入口令", Next: "n3",
					TargetLocators: locs, Args: &skillpkg.NodeArgs{Text: strPtrGuard(testSecretRef)}},
				"n3": {Type: skillpkg.NodeClick, Intent: "提交 ${inputs.q}", Next: "n4", TargetLocators: locs},
				"n4": {Type: skillpkg.NodeExtract, Intent: "抽取回显", Next: skillpkg.NextDone,
					Schema: map[string]skillpkg.ExtractField{
						"echo": {Locator: skillpkg.LocatorRef{Kind: skillpkg.LocatorCSS, Value: ".echo"}, Type: "string"},
					}},
			},
		},
	}
}

func strPtrGuard(s string) *string { return &s }

func runGuard(t *testing.T, ip *Interpreter, fc *fakeClient) (*RunResult, error) {
	t.Helper()
	return ip.Run(context.Background(), RunRequest{
		Package: guardPkg(),
		Inputs:  map[string]any{"q": "无线耳机"},
		Client:  fc, Session: testSession(), Page: testPage(),
	})
}

// ---- I-4（tasks 4.1/6.2）----

// TestI4DeterministicReplayZeroTokens：不触发自愈的确定性回放 token_cost==0，
// 零断言通过——回放路径无任何 LLM/Cognition 调用边（编译期隔离由
// test/invariants 静态扫描守护，此为运行时半边）。
func TestI4DeterministicReplayZeroTokens(t *testing.T) {
	res, err := runGuard(t, NewInterpreter(nil), newFakeClient())
	if err != nil {
		t.Fatalf("确定性回放应成功: %v", err)
	}
	if res.TokenCost != 0 {
		t.Fatalf("纯确定性回放 token_cost = %d, want 0", res.TokenCost)
	}
	if err := res.AssertZeroTokens(); err != nil {
		t.Fatalf("零断言应通过: %v", err)
	}
}

// ---- I-2（tasks 6.3）----

// TestI2TwoReplaysResampleTiming：同技能同输入连续回放两次，交互采样时序
// 不是逐帧复刻的相同序列。占位合成器每次 Perform 独立采样 (tremor, wpm)，
// 两次回放各 2 个交互动作；float64 采样逐帧全等的概率可忽略，不构成 flake。
func TestI2TwoReplaysResampleTiming(t *testing.T) {
	sample := func() []SampledTiming {
		synth := NewPlaceholderSynthesizer(-1)
		if _, err := runGuard(t, NewInterpreter(synth), newFakeClient()); err != nil {
			t.Fatalf("回放应成功: %v", err)
		}
		return SampledTimings(synth)
	}
	first, second := sample(), sample()
	if len(first) == 0 || len(first) != len(second) {
		t.Fatalf("两次回放采样数应一致且非空: %d vs %d", len(first), len(second))
	}
	identical := true
	for i := range first {
		if first[i] != second[i] {
			identical = false
			break
		}
	}
	if identical {
		t.Fatalf("两次回放的采样时序逐帧相同，违反 I-2（复刻而非重采样）: %+v", first)
	}
}

// TestI2RejectsTrajectoryFields：技能包携带逐帧轨迹/固定时序字段时，Doc
// 校验路径在任何浏览器动作前拒绝回放（skillpkg I-2 黑名单）。
func TestI2RejectsTrajectoryFields(t *testing.T) {
	pkg := guardPkg()
	pkg.Manifest = skillpkg.Manifest{
		SkillRef: "guard@example.com", Version: "0.1.0", Site: "example.com",
		Name: "守护样例", Description: "I-2 守护", WhenToUse: "仅测试", Status: skillpkg.StatusDraft,
	}
	pkg.Provenance = skillpkg.Provenance{ExploredBy: skillpkg.ExploredBy{Model: "fable-5", At: "2026-07-11T00:00:00Z"}}
	doc, err := json.Marshal(pkg)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	// 注入逐帧轨迹字段：I-2 黑名单扫描原始 JSON 任意层级。
	var raw map[string]any
	if err := json.Unmarshal(doc, &raw); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	n2 := raw["action_graph"].(map[string]any)["nodes"].(map[string]any)["n2"].(map[string]any)
	n2["mouse_path"] = []any{map[string]any{"x": 1, "y": 2}, map[string]any{"x": 3, "y": 4}}
	tampered, _ := json.Marshal(raw)

	fc := newFakeClient()
	_, err = NewInterpreter(nil).Run(context.Background(), RunRequest{
		Doc: tampered, Inputs: map[string]any{"q": "x"},
		Client: fc, Session: testSession(), Page: testPage(),
	})
	if err == nil || !strings.Contains(err.Error(), "拒绝回放") {
		t.Fatalf("携带轨迹字段的技能包应被拒绝: %v", err)
	}
	if calls := fc.callNames(); len(calls) != 0 {
		t.Errorf("拒绝发生在任何浏览器动作前, 实际调用: %v", calls)
	}
}

// ---- I-5（tasks 6.4）----

// TestI5NoPlaintextInAnyOutlet：机密解引用入运行内存后，页面把明文回显进
// 抽取结果，产出/journal/断言档案全部出口仍只见 %vault:...% 占位。
func TestI5NoPlaintextInAnyOutlet(t *testing.T) {
	fc := newFakeClient()
	fc.extractFunc = func(*browsernode.ExtractRequest) (*browsernode.ExtractResponse, error) {
		// 页面回显机密明文（最恶劣情形）。
		return &browsernode.ExtractResponse{Data: &browsernode.StructuredData{
			Json: `{"echo":"登录成功: ` + testSecretPlain + `"}`,
		}}, nil
	}
	ip := NewInterpreter(nil, WithVaultResolver(fakeVault{testSecretRef: testSecretPlain}))

	res, err := runGuard(t, ip, fc)
	if err != nil {
		t.Fatalf("回放应成功: %v", err)
	}

	outlets := map[string]any{"outputs": res.Outputs, "journal": res.Journal}
	for name, v := range outlets {
		b, err := json.Marshal(v)
		if err != nil {
			t.Fatalf("序列化 %s: %v", name, err)
		}
		if strings.Contains(string(b), testSecretPlain) {
			t.Errorf("%s 泄漏机密明文: %s", name, b)
		}
	}
	// 产出中回显位置应已被替换回占位（主动擦除而非删除字段）。
	if echo, _ := res.Outputs["echo"].(string); !strings.Contains(echo, testSecretRef) {
		t.Errorf("回显字段应含占位而非明文: %q", echo)
	}
}

// TestLoopNodeJournalStatusOK 是 journal 回归守护：loop 成功后其自身档案
// 结局为 ok——循环体节点各自 BeginNode 会移走"当前档案"指针，结局必须按
// 索引回写（切片 C 集成时发现的缺陷）。
func TestLoopNodeJournalStatusOK(t *testing.T) {
	fc := newFakeClient()
	fc.snapshotFunc = func(*browsernode.SnapshotRequest) (*browsernode.SnapshotResponse, error) {
		return &browsernode.SnapshotResponse{Snapshot: &browsernode.MultimodalSnapshot{
			AxTree: []*browsernode.AxNode{
				{Ref: &browsernode.ElementRef{Id: 1}, Role: "listitem", Name: "卡片一"},
				{Ref: &browsernode.ElementRef{Id: 2}, Role: "listitem", Name: "卡片二"},
			},
		}}, nil
	}
	pkg := &skillpkg.SkillPackage{ActionGraph: skillpkg.ActionGraph{
		Entry: "l1",
		Nodes: map[string]skillpkg.Node{
			"l1": {Type: skillpkg.NodeLoop, Intent: "遍历卡片", Next: skillpkg.NextDone,
				Over: &skillpkg.IterSource{Kind: skillpkg.LocatorAX, Value: "role=listitem"},
				As:   "card", BodyEntry: "x1", CollectInto: "output.items"},
			"x1": {Type: skillpkg.NodeExtract, Intent: "抽取标题", Next: skillpkg.NextLoopBack,
				Scope: "${card}",
				Schema: map[string]skillpkg.ExtractField{
					"title": {Locator: skillpkg.LocatorRef{Kind: skillpkg.LocatorCSS, Value: ".t"}, Type: "string"},
				}},
		},
	}}
	res, err := NewInterpreter(nil).Run(context.Background(), RunRequest{
		Package: pkg, Client: fc, Session: testSession(), Page: testPage(),
	})
	if err != nil {
		t.Fatalf("回放应成功: %v", err)
	}
	var loopRec *NodeRecord
	for i := range res.Journal {
		if res.Journal[i].NodeID == "l1" {
			loopRec = &res.Journal[i]
		}
	}
	if loopRec == nil || loopRec.Status != NodeStatusOK {
		t.Fatalf("loop 节点档案结局应为 ok, got %+v", loopRec)
	}
}

// TestI5NodeErrorLeaksNoPlaintext：失败中止的结构化错误（意图/定位器已脱敏）
// 不含机密明文——错误链是最易被日志中间件记录的出口。
func TestI5NodeErrorLeaksNoPlaintext(t *testing.T) {
	fc := newFakeClient()
	fc.assertFunc = func(*browsernode.AssertRequest) (*browsernode.AssertResponse, error) {
		return &browsernode.AssertResponse{Ok: false}, nil
	}
	ip := NewInterpreter(nil, WithVaultResolver(fakeVault{testSecretRef: testSecretPlain}))

	pkg := guardPkg()
	// 意图内嵌明文（模拟探索期把机密写进 intent 的最恶劣输入）+ fail 断言。
	n2 := pkg.ActionGraph.Nodes["n2"]
	n2.Intent = "输入口令 " + testSecretPlain
	n2.Assertions = []skillpkg.Assertion{
		{Kind: skillpkg.AssertValueEquals, Expr: testSecretRef, OnFail: skillpkg.OnFailFail},
	}
	pkg.ActionGraph.Nodes["n2"] = n2

	_, err := ip.Run(context.Background(), RunRequest{
		Package: pkg, Inputs: map[string]any{"q": "x"},
		Client: fc, Session: testSession(), Page: testPage(),
	})
	if err == nil {
		t.Fatal("断言失败应中止")
	}
	if strings.Contains(err.Error(), testSecretPlain) {
		t.Fatalf("错误信息泄漏机密明文: %v", err)
	}
}
