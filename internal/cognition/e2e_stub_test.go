// e2e_stub_test.go 是任务 4.4 的端到端桩路径演练（design 风险项验证）：
// 用 fake adapter 走通 (a) detached relocate（L2 自愈桩时序：信封→脱敏→
// 裁剪→Invoke→schema 校验→审计）与 (b) detached plan（explorer 分流），
// 确认七操作签名与信封形状对 M1/M2 消费方无缺口。
// 与 router_test.go 的分支级单测不同，这里断言的是整条管线的组合行为。
package cognition_test

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/WW-AI-Lab/Agent-RPA/internal/cognition"
	"github.com/WW-AI-Lab/Agent-RPA/internal/cognition/contracttest"
)

// e2eRegistry 是最小内存注册表：生产版注册表装配属 M5 agent-driver-adapters，
// 桩路径只需要按名解析的语义。
type e2eRegistry struct{ m map[string]cognition.Adapter }

func (r *e2eRegistry) Register(name string, a cognition.Adapter) error {
	r.m[name] = a
	return nil
}
func (r *e2eRegistry) Resolve(name string) (cognition.Adapter, bool) {
	a, ok := r.m[name]
	return a, ok
}
func (r *e2eRegistry) Names() []string {
	names := make([]string, 0, len(r.m))
	for n := range r.m {
		names = append(names, n)
	}
	return names
}

type e2eAuditLog struct{ entries []cognition.AuditEntry }

func (l *e2eAuditLog) Record(e cognition.AuditEntry) { l.entries = append(l.entries, e) }

// TestE2EStubDetachedRelocate 演练 L2 自愈桩时序。healer fake 声明
// vision=false，让"脱敏→裁剪"两级都在路径上留下可断言的痕迹。
func TestE2EStubDetachedRelocate(t *testing.T) {
	healer := contracttest.NewFakeAdapter()
	healer.Caps.Vision = false

	reg := &e2eRegistry{m: map[string]cognition.Adapter{
		"fake-healer":              healer,
		cognition.HumanAdapterName: cognition.NewHumanEscalationAdapter(),
	}}
	audit := &e2eAuditLog{}
	router := cognition.NewRouter(
		reg,
		cognition.NewMCPServerStub(), // 桩会话源：无会话表，一切按 detached
		cognition.NewSanitizer([]string{"s3cr3t-value"}),
		cognition.NewReturnValidator(),
		audit,
		true,
		cognition.DriverRef{Adapter: "fake-healer", BudgetTokens: 4000},
		cognition.DriverRef{Adapter: ""},
	)

	env := &cognition.Envelope{
		RequestType: cognition.RequestRelocate,
		RunID:       "run-e2e-relocate",
		SkillRef:    "search-and-compare@ecom-x@1.0.0",
		Step:        &cognition.StepRef{Idx: 2, Intent: "在搜索框输入关键词"},
		MultimodalCtx: &cognition.MultimodalContext{
			ScreenshotArtifact: "artifact://run-e2e-relocate/step2.png",
			AXTree:             `combobox "搜索" value=s3cr3t-value ref=17`,
			DOMExcerpt:         `<input type="password" value="s3cr3t-value"> %vault:site.password%`,
			Candidates:         []cognition.Candidate{{Ref: 17, Role: "combobox", Name: "搜索"}},
		},
		ReturnSchema: cognition.SchemaLocatorBundle,
		Relocate: &cognition.RelocateInput{
			StepIntent:     "在搜索框输入关键词",
			FailedLocators: []cognition.Locator{{Strategy: "css", Value: "#search", Confidence: 0.3}},
		},
	}

	res, err := router.Dispatch(context.Background(), env)
	if err != nil {
		t.Fatalf("Dispatch: %v", err)
	}
	if res.NeedsHuman {
		t.Fatalf("期望自动结果，实际 NeedsHuman: %+v", res.Escalation)
	}
	bundle, ok := res.Value.(*cognition.LocatorBundle)
	if !ok || len(bundle.Locators) == 0 {
		t.Fatalf("期望非空 *LocatorBundle，得到 %T", res.Value)
	}

	// 适配器收到的信封必须已脱敏、已按能力裁剪、预算已注入。
	got := healer.LastEnvelope()
	if got == nil {
		t.Fatal("healer 未被调用")
	}
	if got.MultimodalCtx.ScreenshotArtifact != "" {
		t.Error("vision=false 时 screenshot 通道应被裁剪")
	}
	if got.MultimodalCtx.AXTree == "" || got.MultimodalCtx.Candidates == nil {
		t.Error("裁剪不得移除文本通道（ax_tree/candidates）")
	}
	if strings.Contains(got.MultimodalCtx.AXTree, "s3cr3t-value") ||
		strings.Contains(got.MultimodalCtx.DOMExcerpt, "s3cr3t-value") {
		t.Error("已知机密值不得进入文本通道")
	}
	if !strings.Contains(got.MultimodalCtx.DOMExcerpt, "%vault:site.password%") {
		t.Error("vault 占位符必须原样透传、不得解析")
	}
	if got.Constraints.BudgetTokens != 4000 {
		t.Errorf("budget_tokens = %d, want 4000（DriverRef 注入）", got.Constraints.BudgetTokens)
	}
	if got.Constraints.AllowWriteActions {
		t.Error("allow_write_actions 必须默认 false")
	}
	// 调用方持有的原信封不得被管线改写。
	if env.MultimodalCtx.ScreenshotArtifact == "" || env.Constraints.BudgetTokens != 0 {
		t.Error("原始信封被路由管线改写")
	}

	// 审计：恰一条成功条目，模型缺省 fable-5，token 计在外部 Agent 侧。
	if len(audit.entries) != 1 {
		t.Fatalf("审计条目数 = %d, want 1", len(audit.entries))
	}
	e := audit.entries[0]
	if e.Model != cognition.DefaultModel || !e.SchemaValid ||
		e.RunID != "run-e2e-relocate" || e.RequestType != cognition.RequestRelocate ||
		e.Usage.Total() <= 0 {
		t.Errorf("审计条目字段不完整: %+v", e)
	}
}

// TestE2EStubDetachedPlan 演练 explorer 分流：plan 必须走 default_explorer
// 而非 default_healer，返回 SubTasks。
func TestE2EStubDetachedPlan(t *testing.T) {
	healer := contracttest.NewFakeAdapter()
	explorer := contracttest.NewFakeAdapter()

	reg := &e2eRegistry{m: map[string]cognition.Adapter{
		"fake-healer":              healer,
		"fake-explorer":            explorer,
		cognition.HumanAdapterName: cognition.NewHumanEscalationAdapter(),
	}}
	audit := &e2eAuditLog{}
	router := cognition.NewRouter(
		reg, cognition.NewMCPServerStub(), cognition.NewSanitizer(nil),
		cognition.NewReturnValidator(), audit, true,
		cognition.DriverRef{Adapter: "fake-healer", BudgetTokens: 4000},
		cognition.DriverRef{Adapter: "fake-explorer", Model: "custom-model", BudgetTokens: 200000},
	)

	res, err := router.Dispatch(context.Background(), &cognition.Envelope{
		RequestType:  cognition.RequestPlan,
		RunID:        "run-e2e-plan",
		ReturnSchema: cognition.SchemaSubTasks,
		Plan:         &cognition.PlanInput{Goal: "搜索商品并比价"},
	})
	if err != nil {
		t.Fatalf("Dispatch: %v", err)
	}
	tasks, ok := res.Value.(*cognition.SubTasks)
	if !ok || len(tasks.Items) == 0 {
		t.Fatalf("期望非空 *SubTasks，得到 %T", res.Value)
	}

	if len(healer.Invocations()) != 0 {
		t.Error("plan 请求不得分流到 default_healer")
	}
	got := explorer.LastEnvelope()
	if got == nil {
		t.Fatal("explorer 未被调用")
	}
	if got.Constraints.BudgetTokens != 200000 {
		t.Errorf("budget_tokens = %d, want 200000（per_run 预算注入）", got.Constraints.BudgetTokens)
	}
	if len(audit.entries) != 1 || audit.entries[0].Model != "custom-model" {
		t.Errorf("审计应记录显式配置的模型，得到 %+v", audit.entries)
	}
}

// TestE2EStubPayloadMismatch 守护 proto oneof 的运行期镜像（6.1 跟进项 D-9）：
// payload 与 request_type 错位的信封必须在出站前被拒绝。
func TestE2EStubPayloadMismatch(t *testing.T) {
	reg := &e2eRegistry{m: map[string]cognition.Adapter{
		"fake-healer": contracttest.NewFakeAdapter(),
	}}
	router := cognition.NewRouter(
		reg, nil, nil, cognition.NewReturnValidator(), nil, true,
		cognition.DriverRef{Adapter: "fake-healer"},
		cognition.DriverRef{Adapter: "fake-healer"},
	)

	_, err := router.Dispatch(context.Background(), &cognition.Envelope{
		RequestType:  cognition.RequestRelocate,
		RunID:        "run-mismatch",
		ReturnSchema: cognition.SchemaLocatorBundle,
		// 错位 payload：relocate 请求带 plan 输入。
		Plan: &cognition.PlanInput{Goal: "不该出现"},
	})
	if !errors.Is(err, cognition.ErrInvalidEnvelope) {
		t.Fatalf("期望 ErrInvalidEnvelope，得到 %v", err)
	}
}
