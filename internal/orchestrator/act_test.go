// act_test.go 覆盖 explore spec《act 原语》三个 scenario 与 recorder spec
// 的采集点（即时录制/定位器候选/断言候选/输入来源标注）。
package orchestrator

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	browsernode "github.com/WW-AI-Lab/Agent-RPA/api/proto"
	"github.com/WW-AI-Lab/Agent-RPA/internal/recorder"
	"github.com/WW-AI-Lab/Agent-RPA/pkg/skillpkg"
)

// Scenario《执行拟人点击》：经 HumanClick 执行、返回页面新状态摘要、该步
// 即时进录制且条目含语义类型/意图/定位器候选/断言候选/页面指纹。
func TestActClickExecutesAndRecordsImmediately(t *testing.T) {
	node := newFakeNode()
	svc, store := newTestService(t, node, &stubCrystallizer{})
	runID := mustCreateRun(t, svc)

	if _, err := svc.Observe(context.Background(), runID); err != nil {
		t.Fatalf("Observe: %v", err)
	}
	res, err := svc.Act(context.Background(), runID, ActRequest{
		Action:    recorder.ActionClick,
		Intent:    "点击搜索按钮提交查询",
		TargetRef: 1,
		LocatorHints: []recorder.LocatorCandidate{
			{Kind: skillpkg.LocatorCSS, Value: "#search-btn"},
		},
	})
	if err != nil {
		t.Fatalf("Act: %v", err)
	}

	// 拟人点击带正确 ref 到达驱动。
	if len(node.clickReqs) != 1 || node.clickReqs[0].GetElement().GetId() != 1 {
		t.Fatalf("HumanClick 请求异常: %+v", node.clickReqs)
	}
	// 页面新状态摘要返回给 Agent（AX 摘要 + DOM 摘要 + 指纹）。
	if len(res.AxTree) == 0 || res.DomSummary == "" || res.PageFingerprint == "" {
		t.Errorf("页面新状态摘要不完整: %+v", res)
	}

	// 即时录制：act 返回后条目立刻可查。
	trace, _ := store.Get(runID)
	entries := trace.Entries()
	if len(entries) != 1 {
		t.Fatalf("录制条目数 = %d, want 1", len(entries))
	}
	e := entries[0]
	if e.StepID != res.StepID || e.Action != recorder.ActionClick || e.Intent != "点击搜索按钮提交查询" {
		t.Errorf("语义类型/意图缺失: %+v", e)
	}
	// 定位器候选 ≥2 种 kind（ax + text 来自 observe 缓存，css 来自 hints）。
	kinds := map[skillpkg.LocatorKind]bool{}
	for _, l := range e.Locators {
		kinds[l.Kind] = true
	}
	if !kinds[skillpkg.LocatorAX] || !kinds[skillpkg.LocatorCSS] {
		t.Errorf("定位器候选缺 ax/css: %+v", e.Locators)
	}
	if e.InsufficientLocators {
		t.Error("多通道齐备时不应标记 insufficient_locators")
	}
	// click 的断言候选：element_appears，缺省用首个定位器值。
	if len(e.Assertions) != 1 || e.Assertions[0].Kind != skillpkg.AssertElementAppears {
		t.Errorf("断言候选异常: %+v", e.Assertions)
	}
	if e.PageFingerprint == "" {
		t.Error("页面指纹缺失")
	}
}

// observe 缓存外的 ref 不具备安全候选事实：必须在输入前失败关闭。
func TestActWithUnknownRefFailsClosedWithoutInput(t *testing.T) {
	node := newFakeNode()
	svc, store := newTestService(t, node, &stubCrystallizer{})
	runID := mustCreateRun(t, svc)
	if _, err := svc.Observe(context.Background(), runID); err != nil {
		t.Fatalf("Observe: %v", err)
	}

	result, err := svc.Act(context.Background(), runID, ActRequest{
		Action: recorder.ActionClick, Intent: "盲点未知元素", TargetRef: 99,
	})
	if err != nil {
		t.Fatalf("Act: %v", err)
	}
	if result.Outcome.GetTerminalState() != browsernode.ActionTerminalState_ACTION_TERMINAL_STATE_REJECTED ||
		result.Outcome.GetErrorCode() != browsernode.ActionErrorCode_ACTION_ERROR_CODE_TARGET_NOT_ACTIONABLE ||
		result.Outcome.GetInputEventCount() != 0 {
		t.Fatalf("未知 ref 应零事件拒绝: %+v", result.Outcome)
	}
	if len(node.clickReqs) != 0 {
		t.Fatalf("未知 ref 触达了 HumanClick: %+v", node.clickReqs)
	}
	trace, _ := store.Get(runID)
	if len(trace.Entries()) != 0 {
		t.Errorf("被拒动作不应进入可结晶轨迹: %+v", trace.Entries())
	}
}

// Scenario《机密以 secretRef 传入》：驱动收到 oneof 的 secret_ref 分支而非
// 明文；录制轨迹只见占位；输入来源标注为 secret。
func TestActTypeSecretRefKeepsPlaintextOut(t *testing.T) {
	node := newFakeNode()
	svc, store := newTestService(t, node, &stubCrystallizer{})
	runID := mustCreateRun(t, svc)

	if _, err := svc.Observe(context.Background(), runID); err != nil {
		t.Fatalf("Observe: %v", err)
	}
	const ref = "%vault:example.com/login-password%"
	if _, err := svc.Act(context.Background(), runID, ActRequest{
		Action:    recorder.ActionTypeText,
		Intent:    "输入登录口令",
		TargetRef: 2,
		SecretRef: ref,
	}); err != nil {
		t.Fatalf("Act: %v", err)
	}

	// 线路层断言：HumanType 收到的是 secret_ref oneof 分支。
	if len(node.typeReqs) != 1 {
		t.Fatalf("HumanType 调用次数 = %d, want 1", len(node.typeReqs))
	}
	got := node.typeReqs[0]
	if _, ok := got.GetTextSource().(*browsernode.HumanTypeRequest_SecretRef); !ok {
		t.Fatalf("驱动收到的不是 secret_ref oneof: %T", got.GetTextSource())
	}
	if got.GetSecretRef() != ref {
		t.Errorf("secret_ref = %q, want %q", got.GetSecretRef(), ref)
	}
	if got.GetText() != "" {
		t.Errorf("明文通道应为空, got %q", got.GetText())
	}

	// 录制轨迹只见占位，来源标注为 secret。
	trace, _ := store.Get(runID)
	e := trace.Entries()[0]
	if e.Input == nil || e.Input.Source != recorder.SourceSecret || e.Input.Value != ref {
		t.Errorf("输入来源标注异常: %+v", e.Input)
	}
	doc, err := json.Marshal(trace.Entries())
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(doc), "%vault:") {
		t.Error("轨迹中应保留占位引用")
	}
}

// 明文 text 字段夹带 %vault:...% 占位：拒绝并提示改用 secret_ref，不触碰
// 浏览器；错误信息不回显明文内容。
func TestActRejectsVaultPlaceholderInPlaintextField(t *testing.T) {
	node := newFakeNode()
	svc, store := newTestService(t, node, &stubCrystallizer{})
	runID := mustCreateRun(t, svc)

	_, err := svc.Act(context.Background(), runID, ActRequest{
		Action:    recorder.ActionTypeText,
		Intent:    "误用明文通道",
		TargetRef: 2,
		Text:      "prefix-%vault:example.com/pwd%-hunter2秘密",
	})
	if err == nil {
		t.Fatal("明文携带 vault 占位应被拒绝")
	}
	if !strings.Contains(err.Error(), "secret_ref") {
		t.Errorf("错误应提示改用 secret_ref: %v", err)
	}
	if strings.Contains(err.Error(), "hunter2") {
		t.Errorf("错误信息回显了明文内容: %v", err)
	}
	if len(node.typeReqs) != 0 {
		t.Error("拒绝的请求不应触达驱动")
	}
	trace, _ := store.Get(runID)
	if len(trace.Entries()) != 0 {
		t.Error("失败的 act 不应录制")
	}
}

// text 与 secret_ref 同时给出：拒绝且错误信息无明文。
func TestActRejectsTextAndSecretRefTogether(t *testing.T) {
	node := newFakeNode()
	svc, _ := newTestService(t, node, &stubCrystallizer{})
	runID := mustCreateRun(t, svc)

	_, err := svc.Act(context.Background(), runID, ActRequest{
		Action:    recorder.ActionTypeText,
		TargetRef: 2,
		Text:      "hunter2明文口令",
		SecretRef: "%vault:example.com/pwd%",
	})
	if err == nil {
		t.Fatal("text 与 secret_ref 并存应被拒绝")
	}
	if strings.Contains(err.Error(), "hunter2") {
		t.Errorf("错误信息回显了明文: %v", err)
	}
	if len(node.typeReqs) != 0 {
		t.Error("拒绝的请求不应触达驱动")
	}
}

// Scenario《拒绝非拟人动作类型》：白名单外动作拒绝且不执行任何浏览器操作；
// extract 也不得经 act 走。
func TestActRejectsNonWhitelistedActionWithoutBrowserCalls(t *testing.T) {
	node := newFakeNode()
	svc, store := newTestService(t, node, &stubCrystallizer{})
	runID := mustCreateRun(t, svc)
	baseline := len(node.callNames()) // CreateRun 的 LaunchSession

	for _, action := range []recorder.ActionType{"hover", "double_click", "raw_click", recorder.ActionExtract} {
		if _, err := svc.Act(context.Background(), runID, ActRequest{Action: action, TargetRef: 1}); err == nil {
			t.Errorf("动作 %q 应被拒绝", action)
		}
	}
	if calls := node.callNames(); len(calls) != baseline {
		t.Errorf("被拒动作触达了驱动: %v", calls[baseline:])
	}
	trace, _ := store.Get(runID)
	if len(trace.Entries()) != 0 {
		t.Error("被拒动作不应录制")
	}
}

// navigate：经 Navigate 执行，url 进输入标注，断言候选为 url_matches。
func TestActNavigateRecordsURLAssertion(t *testing.T) {
	node := newFakeNode()
	svc, store := newTestService(t, node, &stubCrystallizer{})
	runID := mustCreateRun(t, svc)

	if _, err := svc.Act(context.Background(), runID, ActRequest{
		Action: recorder.ActionNavigate,
		Intent: "打开搜索页",
		URL:    "https://example.com/search",
	}); err != nil {
		t.Fatalf("Act: %v", err)
	}
	if len(node.navigateReqs) != 1 || node.navigateReqs[0].GetUrl() != "https://example.com/search" {
		t.Fatalf("Navigate 请求异常: %+v", node.navigateReqs)
	}
	trace, _ := store.Get(runID)
	e := trace.Entries()[0]
	if len(e.Assertions) != 1 || e.Assertions[0].Kind != skillpkg.AssertURLMatches || e.Assertions[0].Expr != "https://example.com/search" {
		t.Errorf("navigate 断言候选异常: %+v", e.Assertions)
	}
	if e.Input == nil || e.Input.Source != recorder.SourceConstant {
		t.Errorf("navigate 输入标注异常: %+v", e.Input)
	}
}

// type 明文值命中意图参数：缺省标注为 intent_param 且 param_hint 填参数名；
// 断言候选为 value_equals。
func TestActTypeIntentParamAnnotation(t *testing.T) {
	node := newFakeNode()
	svc, store := newTestService(t, node, &stubCrystallizer{})
	runID := mustCreateRun(t, svc) // IntentParams: keyword→机械键盘

	if _, err := svc.Observe(context.Background(), runID); err != nil {
		t.Fatalf("Observe: %v", err)
	}
	if _, err := svc.Act(context.Background(), runID, ActRequest{
		Action:    recorder.ActionTypeText,
		Intent:    "输入搜索关键词",
		TargetRef: 2,
		Text:      "机械键盘",
	}); err != nil {
		t.Fatalf("Act: %v", err)
	}
	trace, _ := store.Get(runID)
	e := trace.Entries()[0]
	if e.Input == nil || e.Input.Source != recorder.SourceIntentParam || e.Input.ParamHint != "keyword" {
		t.Errorf("意图参数标注异常: %+v", e.Input)
	}
	if len(e.Assertions) != 1 || e.Assertions[0].Kind != skillpkg.AssertValueEquals || e.Assertions[0].Expr != "机械键盘" {
		t.Errorf("value_equals 断言候选异常: %+v", e.Assertions)
	}
}

// select/scroll/wait 的白名单映射：select→HumanClick（语义仍记 select）、
// scroll→HumanScroll、wait→轮询 Assert；均即时录制。
func TestActSelectScrollWaitMappings(t *testing.T) {
	node := newFakeNode()
	svc, store := newTestService(t, node, &stubCrystallizer{})
	runID := mustCreateRun(t, svc)
	if _, err := svc.Observe(context.Background(), runID); err != nil {
		t.Fatalf("Observe: %v", err)
	}

	if _, err := svc.Act(context.Background(), runID, ActRequest{
		Action: recorder.ActionSelect, Intent: "选中排序方式", TargetRef: 1, Option: "价格从低到高",
	}); err != nil {
		t.Fatalf("select: %v", err)
	}
	if _, err := svc.Act(context.Background(), runID, ActRequest{
		Action: recorder.ActionScroll, Intent: "滚到结果列表", TargetRef: 1, Delta: 600,
	}); err != nil {
		t.Fatalf("scroll: %v", err)
	}
	if _, err := svc.Act(context.Background(), runID, ActRequest{
		Action: recorder.ActionWait, Intent: "等结果加载", Condition: "element_visible:#results",
	}); err != nil {
		t.Fatalf("wait: %v", err)
	}

	if len(node.clickReqs) != 1 {
		t.Errorf("select 应映射为 HumanClick, 调用数 = %d", len(node.clickReqs))
	}
	if len(node.scrollReqs) != 1 || node.scrollReqs[0].GetTarget().GetId() != 1 {
		t.Errorf("HumanScroll 请求异常: %+v", node.scrollReqs)
	}
	if len(node.assertReqs) != 1 || node.assertReqs[0].GetAssertion().GetExpression() != "element_visible:#results" {
		t.Errorf("wait 应轮询 Assert: %+v", node.assertReqs)
	}

	trace, _ := store.Get(runID)
	entries := trace.Entries()
	if len(entries) != 3 {
		t.Fatalf("录制条目数 = %d, want 3", len(entries))
	}
	if entries[0].Action != recorder.ActionSelect || entries[0].Input.Value != "价格从低到高" {
		t.Errorf("select 语义/输入异常: %+v", entries[0])
	}
	if entries[1].Action != recorder.ActionScroll || entries[1].Input.Value != "600" {
		t.Errorf("scroll 语义/输入异常: %+v", entries[1])
	}
	if entries[2].Action != recorder.ActionWait {
		t.Errorf("wait 语义异常: %+v", entries[2])
	}
}

// wait 超时是失败边界：条件不成立到点即失败，失败的 act 不录制。
func TestActWaitTimeoutFailsWithoutRecording(t *testing.T) {
	node := newFakeNode()
	node.assertOK = false
	store := recorder.NewStore()
	// wait 依赖真实流逝的时钟判定超时，本测试不用冻结时钟。
	svc := NewExploreService(dialFake(t, node), store, &stubCrystallizer{})
	runID := mustCreateRun(t, svc)

	_, err := svc.Act(context.Background(), runID, ActRequest{
		Action: recorder.ActionWait, Intent: "等一个不会出现的元素",
		Condition: "element_visible:#ghost", TimeoutMS: 50,
	})
	if err == nil {
		t.Fatal("超时的 wait 应失败")
	}
	trace, _ := store.Get(runID)
	if len(trace.Entries()) != 0 {
		t.Error("失败的 act 不应录制")
	}
}
