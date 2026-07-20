// explore_crystallize_test.go 守护 explore-record-crystallize 的全链不变量
// （tasks 7.1/7.2/7.4/7.5 的跨包侧 + 4.7 验收）：
//   - 全链只依赖统一契约：BrowserNode 走 drivers/fake 的 gRPC bufconn（I-1），
//     结晶产物必经 pkg/skillpkg validator 与注册表唯一写入口（design D5）；
//   - 全链零认知装配即可完成 explore→record→crystallize→draft 入库（I-6/I-4：
//     链路上不存在任何 cognition/LLM 构件，orchestrator 的 import 边界测试
//     与 crystallizer 的默认路径测试从包内侧共同钉死）；
//   - 机密全链只见 %vault:...% 占位（I-5），含明文机密的包被注册表拒收；
//   - 录制条目与产物动作图均无时序/轨迹字段（I-2）。
package invariants

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/WW-AI-Lab/Agent-RPA/drivers/fake"
	"github.com/WW-AI-Lab/Agent-RPA/internal/crystallizer"
	"github.com/WW-AI-Lab/Agent-RPA/internal/orchestrator"
	"github.com/WW-AI-Lab/Agent-RPA/internal/recorder"
	"github.com/WW-AI-Lab/Agent-RPA/internal/registry"
	"github.com/WW-AI-Lab/Agent-RPA/pkg/skillpkg"

	browsernode "github.com/WW-AI-Lab/Agent-RPA/api/proto"
)

// draftCrystallizer 与 cmd/praxisd/main.go 的同名装配胶水保持一致（任务 4.7）：
// 流水线产物 → 注册表唯一写入口。测试内重定义而非导出复用，避免为装配胶水
// 开公共 API 面。
type draftCrystallizer struct {
	pipeline *crystallizer.Pipeline
	store    registry.Registry
}

var _ orchestrator.Crystallizer = (*draftCrystallizer)(nil)

func (d *draftCrystallizer) Crystallize(ctx context.Context, meta recorder.TraceMeta, entries []recorder.Entry) (*orchestrator.CrystallizeOutcome, error) {
	res, err := d.pipeline.Crystallize(ctx, meta, entries)
	if err != nil {
		return nil, err
	}
	if _, err := d.store.RegisterVersion(ctx, res.Doc); err != nil {
		return nil, err
	}
	return &orchestrator.CrystallizeOutcome{SkillRef: res.SkillRef, Version: res.Version, Doc: res.Doc}, nil
}

// newFullChain 装配一条契约层全链：fake BrowserNode（bufconn gRPC）+ 内存注册表
// + 默认结晶流水线（零认知驱动）。返回探索服务、录制索引与注册表。
func newFullChain(t *testing.T) (*orchestrator.ExploreService, *recorder.Store, registry.Registry) {
	t.Helper()
	client := fake.NewHarness(t)
	dial := func(ctx context.Context) (browsernode.BrowserNodeClient, func() error, error) {
		return client, func() error { return nil }, nil
	}
	regStore, err := registry.OpenSQLite(":memory:")
	if err != nil {
		t.Fatalf("打开内存注册表失败: %v", err)
	}
	t.Cleanup(func() { _ = regStore.Close() })

	store := recorder.NewStore()
	sink := &draftCrystallizer{pipeline: crystallizer.New(crystallizer.Options{}), store: regStore}
	return orchestrator.NewExploreService(dial, store, sink), store, regStore
}

const chainSecretRef = "%vault:example.login%"

// runFullChain 用三原语走完一次最小探索：navigate → click → type(意图参数) →
// type(机密) → extract，然后 Complete 触发结晶入库。
func runFullChain(t *testing.T, svc *orchestrator.ExploreService) (string, *orchestrator.CrystallizeOutcome) {
	t.Helper()
	ctx := context.Background()

	created, err := svc.CreateRun(ctx, orchestrator.CreateRunRequest{
		Intent:          "在示例站搜索并抽取标题",
		Site:            "example.com",
		IntentParams:    map[string]string{"keyword": "机械键盘"},
		ExploredByModel: "fable-5",
	})
	if err != nil {
		t.Fatalf("CreateRun: %v", err)
	}
	runID := created.RunID
	if _, err := svc.Act(ctx, runID, orchestrator.ActRequest{
		StepID: "open", Action: recorder.ActionNavigate, Intent: "打开搜索页", URL: "https://example.com/search",
	}); err != nil {
		t.Fatalf("Act open: %v", err)
	}

	// 安全元素动作必须绑定已导航页面和该页面的最新 snapshot/epoch/ref；
	// 不再沿用 about:blank/default-page 的隐式引用。
	obs, err := svc.Observe(ctx, runID)
	if err != nil {
		t.Fatalf("Observe: %v", err)
	}
	if len(obs.AxTree) == 0 {
		t.Fatal("observe 未返回 AX 节点")
	}
	ref := obs.AxTree[0].Ref

	steps := []orchestrator.ActRequest{
		{StepID: "submit", Action: recorder.ActionClick, Intent: "点击提交", TargetRef: ref,
			LocatorHints: []recorder.LocatorCandidate{{Kind: skillpkg.LocatorCSS, Value: "#submit"}}},
		{StepID: "query", Action: recorder.ActionTypeText, Intent: "输入搜索关键词", TargetRef: ref, Text: "机械键盘"},
		{StepID: "login", Action: recorder.ActionTypeText, Intent: "输入登录口令", TargetRef: ref, SecretRef: chainSecretRef},
	}
	for _, req := range steps {
		if _, err := svc.Act(ctx, runID, req); err != nil {
			t.Fatalf("Act %s: %v", req.StepID, err)
		}
	}

	if _, err := svc.Extract(ctx, runID, orchestrator.ExtractCallRequest{
		StepID: "harvest",
		Intent: "抽取结果标题",
		Schema: map[string]skillpkg.ExtractField{
			"title": {Locator: skillpkg.LocatorRef{Kind: skillpkg.LocatorCSS, Value: ".title"}, Type: "string"},
		},
	}); err != nil {
		t.Fatalf("Extract: %v", err)
	}

	outcome, err := svc.Complete(ctx, runID)
	if err != nil {
		t.Fatalf("Complete: %v", err)
	}
	return runID, outcome
}

// TestExploreCrystallizeFullChain 覆盖 4.7 与 7.5：无任何认知装配的全链
// explore→record→crystallize 产出合法 draft 包并经注册表唯一写入口入库；
// 全链仅依赖 BrowserNode gRPC 契约与 skill-package validator。
func TestExploreCrystallizeFullChain(t *testing.T) {
	svc, _, regStore := newFullChain(t)
	_, outcome := runFullChain(t, svc)

	if outcome.Version != "0.1.0" {
		t.Errorf("Version = %q, want 0.1.0", outcome.Version)
	}
	if !strings.HasSuffix(outcome.SkillRef, "@example.com") {
		t.Errorf("SkillRef = %q, want *@example.com", outcome.SkillRef)
	}

	// 产物必须过 validator（不绕过、不自造格式，design D5）。
	if _, report := skillpkg.Validate(outcome.Doc); !report.Valid() {
		t.Fatalf("结晶产物未过 validator: %s", report.Error())
	}

	// 入库校验：draft 行状态、文档与产物一致（4.7 scenario：draft 包通过
	// validator 后入库）。
	ver, err := regStore.GetVersion(context.Background(), outcome.SkillRef, outcome.Version)
	if err != nil {
		t.Fatalf("注册表查询失败: %v", err)
	}
	if ver.Status != skillpkg.StatusDraft {
		t.Errorf("入库状态 = %q, want draft", ver.Status)
	}
	if string(ver.Document) != string(outcome.Doc) {
		t.Error("注册表存储文档与结晶产物不一致")
	}
}

// TestFullChainSecretPlaceholderOnly 守护 I-5 全链（任务 7.2）：机密从 act
// 入参到录制轨迹、结晶产物、注册表存档全程只见 %vault:...% 占位。
func TestFullChainSecretPlaceholderOnly(t *testing.T) {
	svc, store, regStore := newFullChain(t)
	runID, outcome := runFullChain(t, svc)

	trace, ok := store.Get(runID)
	if !ok {
		t.Fatal("录制轨迹缺失")
	}
	traceJSON, err := json.Marshal(trace.Entries())
	if err != nil {
		t.Fatalf("序列化轨迹失败: %v", err)
	}
	if !strings.Contains(string(traceJSON), chainSecretRef) {
		t.Error("录制轨迹应含机密占位引用")
	}

	doc := string(outcome.Doc)
	if !strings.Contains(doc, chainSecretRef) {
		t.Error("技能包应在 io.secrets/动作图引用机密占位")
	}

	var pkg skillpkg.SkillPackage
	if err := json.Unmarshal(outcome.Doc, &pkg); err != nil {
		t.Fatalf("反序列化产物失败: %v", err)
	}
	found := false
	for _, s := range pkg.IO.Secrets {
		if s == chainSecretRef {
			found = true
		}
	}
	if !found {
		t.Errorf("io.secrets = %v, 缺少 %s", pkg.IO.Secrets, chainSecretRef)
	}

	ver, err := regStore.GetVersion(context.Background(), outcome.SkillRef, outcome.Version)
	if err != nil {
		t.Fatalf("注册表查询失败: %v", err)
	}
	if !strings.Contains(string(ver.Document), chainSecretRef) {
		t.Error("注册表存档应含机密占位引用")
	}
}

// TestRegistryRejectsPlaintextSecretPackage 是 I-5 的否定用例（任务 7.2）：
// 把产物中的机密占位篡改为高熵明文口令后，注册表唯一写入口拒收，不产生记录。
func TestRegistryRejectsPlaintextSecretPackage(t *testing.T) {
	svc, _, _ := newFullChain(t)
	_, outcome := runFullChain(t, svc)

	var doc map[string]any
	if err := json.Unmarshal(outcome.Doc, &doc); err != nil {
		t.Fatalf("反序列化产物失败: %v", err)
	}
	// 模拟"绕过参数化直接夹带明文口令"的非法包：登录节点 args.text 改明文、
	// io.secrets 清空。凭据语境（intent 含"登录口令"）+ 高熵明文触发 I-5 启发式。
	io := doc["io"].(map[string]any)
	io["secrets"] = []any{}
	nodes := doc["action_graph"].(map[string]any)["nodes"].(map[string]any)
	login := nodes["login"].(map[string]any)
	login["args"].(map[string]any)["text"] = "P@ssw0rd123!"

	tampered, err := json.Marshal(doc)
	if err != nil {
		t.Fatalf("序列化篡改包失败: %v", err)
	}

	freshReg, err := registry.OpenSQLite(":memory:")
	if err != nil {
		t.Fatalf("打开内存注册表失败: %v", err)
	}
	defer freshReg.Close()

	_, err = freshReg.RegisterVersion(context.Background(), tampered)
	if !errors.Is(err, registry.ErrValidationFailed) {
		t.Fatalf("含明文机密的包应被拒收（ErrValidationFailed），got %v", err)
	}
	if _, err := freshReg.GetSkill(context.Background(), outcome.SkillRef); !errors.Is(err, registry.ErrSkillNotFound) {
		t.Errorf("拒收的包不应产生任何入库记录, got %v", err)
	}
}

// TestFullChainNoTimingFields 守护 I-2 全链侧（任务 7.1 的跨包补充）：
// 录制轨迹与结晶产物的序列化形态均不含时序/轨迹类字段名。
func TestFullChainNoTimingFields(t *testing.T) {
	svc, store, _ := newFullChain(t)
	runID, outcome := runFullChain(t, svc)

	// timeout_ms 是 wait 条件的失败边界而非回放节奏参数（skillpkg types.go），
	// 不在黑名单。
	timingWords := []string{
		"trajectory", "mousepath", "recordedframes", "timing", "delayms",
		"keystrokeinterval", "pausems", "sleepms", "timestamp",
	}
	checkKeys := func(t *testing.T, label string, raw []byte) {
		t.Helper()
		var root any
		if err := json.Unmarshal(raw, &root); err != nil {
			t.Fatalf("%s 不是合法 JSON: %v", label, err)
		}
		var walk func(v any)
		walk = func(v any) {
			switch tv := v.(type) {
			case map[string]any:
				for k, child := range tv {
					nk := strings.ReplaceAll(strings.ReplaceAll(strings.ToLower(k), "_", ""), "-", "")
					for _, w := range timingWords {
						if nk == w {
							t.Errorf("%s 出现时序/轨迹字段 %q，违反 I-2", label, k)
						}
					}
					walk(child)
				}
			case []any:
				for _, e := range tv {
					walk(e)
				}
			}
		}
		walk(root)
	}

	trace, _ := store.Get(runID)
	traceJSON, err := json.Marshal(trace.Entries())
	if err != nil {
		t.Fatalf("序列化轨迹失败: %v", err)
	}
	checkKeys(t, "录制轨迹", traceJSON)
	checkKeys(t, "结晶产物", outcome.Doc)
}
