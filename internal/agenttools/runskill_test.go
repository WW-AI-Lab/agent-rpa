// runskill_test.go 守护 run_skill 的 0 Token 承诺与结局映射（任务 3.2 完成
// 标准：0 Token 返回/自愈耦合/解耦拒绝/deprecated 拒绝四组 + 信封/回调时序）。
// fake ReplayLauncher/SkillCatalog 只在本文件内定义（fake 先行，gate 5.1a
// 后由真实 orchestration 接线替换）。
package agenttools

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/WW-AI-Lab/Agent-RPA/internal/registry"
	"github.com/WW-AI-Lab/Agent-RPA/pkg/skillpkg"
)

// ---- fakes ----

type fakeCatalog struct {
	listings []*registry.SkillListing
	versions map[string]*registry.SkillVersion // key: ref@version
}

func (f *fakeCatalog) ListSkills(_ context.Context, _ registry.SkillListFilter) ([]*registry.SkillListing, error) {
	return f.listings, nil
}

func (f *fakeCatalog) GetSkill(_ context.Context, ref string) (*registry.Skill, error) {
	return nil, fmt.Errorf("%w: %s", registry.ErrSkillNotFound, ref)
}

func (f *fakeCatalog) GetVersion(_ context.Context, ref, version string) (*registry.SkillVersion, error) {
	sv, ok := f.versions[ref+"@"+version]
	if !ok {
		return nil, fmt.Errorf("%w: %s@%s", registry.ErrVersionNotFound, ref, version)
	}
	return sv, nil
}

func (f *fakeCatalog) ListVersions(_ context.Context, _ string) ([]*registry.SkillVersion, error) {
	return nil, nil
}

func (f *fakeCatalog) GetDiff(_ context.Context, _, _, _ string) (*skillpkg.Diff, error) {
	return nil, nil
}

// oneSkillCatalog 构造单技能 fake：published 版本 1.0.0 + 可选额外版本。
func oneSkillCatalog(ref string, extra map[string]skillpkg.Status) *fakeCatalog {
	versions := map[string]*registry.SkillVersion{
		ref + "@1.0.0": {SkillRef: ref, Version: "1.0.0", Status: skillpkg.StatusPublished},
	}
	for v, st := range extra {
		versions[ref+"@"+v] = &registry.SkillVersion{SkillRef: ref, Version: v, Status: st}
	}
	return &fakeCatalog{
		listings: []*registry.SkillListing{
			{Skill: registry.Skill{SkillRef: ref}, PublishedVersion: "1.0.0"},
		},
		versions: versions,
	}
}

type fakeLauncher struct {
	outcome *RunOutcome
	err     error
	gotReq  *RunSkillRequest
	// trace 与 Call 回调共享事件序列，供时序断言。
	trace *[]string
}

func (f *fakeLauncher) RunSkill(_ context.Context, req RunSkillRequest) (*RunOutcome, error) {
	f.gotReq = &req
	if f.trace != nil {
		*f.trace = append(*f.trace, "launch")
	}
	if f.err != nil {
		return nil, f.err
	}
	out := *f.outcome
	out.RunID = req.RunID
	return &out, nil
}

// tracedCall 构造带回调时序记录的 Call。
func tracedCall(args map[string]any, trace *[]string) *Call {
	return &Call{
		Tool: "run_skill",
		Args: args,
		RegisterRun: func(runID string) {
			*trace = append(*trace, "register:"+runID)
		},
		ReleaseRun: func(runID string) {
			*trace = append(*trace, "release:"+runID)
		},
	}
}

func runSkillDeps(catalog SkillCatalog, launcher ReplayLauncher) Deps {
	return Deps{Skills: catalog, Runs: launcher}
}

// ---- Scenario: 换参 0 Token 复用（旅程 B）----

func TestRunSkillZeroTokenShape(t *testing.T) {
	launcher := &fakeLauncher{outcome: &RunOutcome{
		Status:  "succeeded",
		Outputs: map[string]any{"items": []any{"a", "b"}},
		// TokenCost 0 + HealEvents nil：出口必须是 [] 而非 null。
	}}
	deps := runSkillDeps(oneSkillCatalog("search-and-compare@ecom-x", nil), launcher)

	payload, err := runSkill(context.Background(), deps,
		&Call{Args: map[string]any{"skill_ref": "search-and-compare@ecom-x", "inputs": map[string]any{"query": "机械键盘"}}})
	if err != nil {
		t.Fatalf("runSkill err = %v, want nil", err)
	}
	raw, jerr := json.Marshal(payload)
	if jerr != nil {
		t.Fatalf("marshal payload: %v", jerr)
	}
	body := string(raw)
	if !strings.Contains(body, `"heal_events":[]`) {
		t.Errorf("payload JSON = %s，want heal_events 序列化为 []（非 null）", body)
	}
	if !strings.Contains(body, `"cost":{"tokens":0}`) {
		t.Errorf("payload JSON = %s，want cost.tokens == 0", body)
	}
	if !strings.Contains(body, `"run_id":"run_`) {
		t.Errorf("payload JSON = %s，want run_ 前缀 run_id", body)
	}
	if strings.Contains(body, `"tier_escalated"`) {
		t.Errorf("payload JSON = %s，未升档不应出现 tier_escalated", body)
	}
	if got := launcher.gotReq.Inputs["query"]; got != "机械键盘" {
		t.Errorf("launcher 收到 inputs.query = %v, want 透传", got)
	}
}

// ---- Scenario: 自愈发生时 cost 与 heal_events 耦合（旅程 C）----

func TestRunSkillHealCoupling(t *testing.T) {
	launcher := &fakeLauncher{outcome: &RunOutcome{
		Status:    "succeeded",
		Outputs:   map[string]any{"ok": true},
		TokenCost: 120,
		HealEvents: []HealEvent{
			{Step: "node-3", Level: "L2", Outcome: "success", Note: "定位漂移修复", Tokens: 80},
			{Step: "node-7", Level: "L2", Outcome: "success", Note: "文案变更修复", Tokens: 40},
		},
	}}
	deps := runSkillDeps(oneSkillCatalog("s@x", nil), launcher)

	payload, err := runSkill(context.Background(), deps, &Call{Args: map[string]any{"skill_ref": "s@x"}})
	if err != nil {
		t.Fatalf("runSkill err = %v, want nil", err)
	}
	result, ok := payload.(runSkillResult)
	if !ok {
		t.Fatalf("payload 类型 %T, want runSkillResult", payload)
	}
	if result.Cost.Tokens != 120 {
		t.Errorf("cost.tokens = %d, want 120", result.Cost.Tokens)
	}
	if len(result.HealEvents) != 2 {
		t.Errorf("heal_events 长度 = %d, want 2", len(result.HealEvents))
	}
}

// L1 自愈 0 token + 非空 heal_events 是合法形态（反向不构成解耦）。
func TestRunSkillZeroTokenHealIsLegal(t *testing.T) {
	launcher := &fakeLauncher{outcome: &RunOutcome{
		Status:     "succeeded",
		HealEvents: []HealEvent{{Step: "node-1", Level: "L1", Outcome: "success"}},
	}}
	deps := runSkillDeps(oneSkillCatalog("s@x", nil), launcher)

	payload, err := runSkill(context.Background(), deps, &Call{Args: map[string]any{"skill_ref": "s@x"}})
	if err != nil {
		t.Fatalf("runSkill err = %v, want nil（L1 自愈 0 token 合法）", err)
	}
	result := payload.(runSkillResult)
	if result.Cost.Tokens != 0 || len(result.HealEvents) != 1 {
		t.Errorf("got cost=%d heal=%d, want 0/1", result.Cost.Tokens, len(result.HealEvents))
	}
}

// ---- Scenario: cost 与 heal_events 解耦被守护测试拒绝 ----

func TestRunSkillDecoupledCostRejected(t *testing.T) {
	launcher := &fakeLauncher{outcome: &RunOutcome{
		Status:    "succeeded",
		TokenCost: 50,
		// HealEvents 为空 → I-4 可见性约束违例，必须是协议级错误。
	}}
	deps := runSkillDeps(oneSkillCatalog("s@x", nil), launcher)

	payload, err := runSkill(context.Background(), deps, &Call{Args: map[string]any{"skill_ref": "s@x"}})
	if payload != nil || err == nil {
		t.Fatalf("got (%v, %v), want 协议级错误", payload, err)
	}
	var te *ToolError
	if errors.As(err, &te) {
		t.Fatalf("解耦缺陷进了语义信封 %v，want 协议级错误", te)
	}
	if !strings.Contains(err.Error(), "I-4") {
		t.Errorf("错误信息 %q 未指明 I-4 约束", err.Error())
	}
}

// ---- Scenario: deprecated 技能拒绝回放 ----

func TestRunSkillDeprecatedRejected(t *testing.T) {
	catalog := oneSkillCatalog("old@x", map[string]skillpkg.Status{"0.9.0": skillpkg.StatusDeprecated})
	launcher := &fakeLauncher{}
	deps := runSkillDeps(catalog, launcher)

	_, err := runSkill(context.Background(), deps, &Call{Args: map[string]any{"skill_ref": "old@x@0.9.0"}})
	var te *ToolError
	if !errors.As(err, &te) || te.Code != CodeSkillDeprecated {
		t.Fatalf("err = %v, want SKILL_DEPRECATED 信封", err)
	}
	if !strings.Contains(te.Message, "explore_task") {
		t.Errorf("message = %q，应指引改用 explore_task 重探索", te.Message)
	}
	if launcher.gotReq != nil {
		t.Error("deprecated 版本不应发起回放")
	}
}

// ---- Scenario: skill_ref 不存在 / 无 published 版本 ----

func TestRunSkillNotFound(t *testing.T) {
	deps := runSkillDeps(oneSkillCatalog("exists@x", nil), &fakeLauncher{})

	cases := []struct {
		name     string
		skillRef string
		wantMsg  string
	}{
		{"技能不存在", "ghost@x", "不存在"},
		{"显式版本不存在", "exists@x@9.9.9", "不存在"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := runSkill(context.Background(), deps, &Call{Args: map[string]any{"skill_ref": tc.skillRef}})
			var te *ToolError
			if !errors.As(err, &te) || te.Code != CodeSkillNotFound {
				t.Fatalf("err = %v, want SKILL_NOT_FOUND 信封", err)
			}
			if !strings.Contains(te.Message, tc.wantMsg) {
				t.Errorf("message = %q, want 含 %q", te.Message, tc.wantMsg)
			}
		})
	}
}

func TestRunSkillNoPublishedVersion(t *testing.T) {
	catalog := &fakeCatalog{
		listings: []*registry.SkillListing{
			{Skill: registry.Skill{SkillRef: "draft-only@x"}, PublishedVersion: ""},
		},
	}
	deps := runSkillDeps(catalog, &fakeLauncher{})

	_, err := runSkill(context.Background(), deps, &Call{Args: map[string]any{"skill_ref": "draft-only@x"}})
	var te *ToolError
	if !errors.As(err, &te) || te.Code != CodeSkillNotFound {
		t.Fatalf("err = %v, want SKILL_NOT_FOUND 信封", err)
	}
	if !strings.Contains(te.Message, "published") {
		t.Errorf("message = %q，应说明无 published 版本", te.Message)
	}
}

// ---- Scenario: 命中审批点显式返回（NEEDS_HUMAN / NEEDS_APPROVAL）----

func TestRunSkillNeedsHuman(t *testing.T) {
	launcher := &fakeLauncher{outcome: &RunOutcome{
		Status:     "needs_human",
		Escalation: &EscalationInfo{Kind: "needs_human", Reason: "captcha"},
	}}
	deps := runSkillDeps(oneSkillCatalog("s@x", nil), launcher)

	_, err := runSkill(context.Background(), deps, &Call{Args: map[string]any{"skill_ref": "s@x"}})
	var te *ToolError
	if !errors.As(err, &te) || te.Code != CodeNeedsHuman {
		t.Fatalf("err = %v, want NEEDS_HUMAN 信封", err)
	}
	if te.Reason != "captcha" {
		t.Errorf("reason = %q, want captcha", te.Reason)
	}
	if te.RunID == "" || !strings.HasPrefix(te.RunID, "run_") {
		t.Errorf("run_id = %q，审批回环必须携带 run_id", te.RunID)
	}
}

func TestRunSkillNeedsApproval(t *testing.T) {
	launcher := &fakeLauncher{outcome: &RunOutcome{
		Status: "needs_human",
		Escalation: &EscalationInfo{
			Kind:   "needs_approval",
			Reason: "high_risk_pending_approval",
			Action: "提交订单（金额 ¥1999）",
		},
	}}
	deps := runSkillDeps(oneSkillCatalog("s@x", nil), launcher)

	_, err := runSkill(context.Background(), deps, &Call{Args: map[string]any{"skill_ref": "s@x"}})
	var te *ToolError
	if !errors.As(err, &te) || te.Code != CodeNeedsApproval {
		t.Fatalf("err = %v, want NEEDS_APPROVAL 信封", err)
	}
	if te.RunID == "" {
		t.Error("NEEDS_APPROVAL 必须携带 run_id 供 approve 回环")
	}
	if !strings.Contains(te.Message, "提交订单") {
		t.Errorf("message = %q，应描述待批动作", te.Message)
	}
}

// ---- Scenario: rejected / failed 状态映射 + 升档信号 ----

func TestRunSkillStatusEnvelopes(t *testing.T) {
	cases := []struct {
		status   string
		wantCode Code
	}{
		{"rejected", CodePolicyRejected},
		{"failed", CodeRunFailed},
	}
	for _, tc := range cases {
		t.Run(tc.status, func(t *testing.T) {
			launcher := &fakeLauncher{outcome: &RunOutcome{
				Status:        tc.status,
				Reason:        "why",
				TierEscalated: &TierChange{From: "T1", To: "T2"},
			}}
			deps := runSkillDeps(oneSkillCatalog("s@x", nil), launcher)
			_, err := runSkill(context.Background(), deps, &Call{Args: map[string]any{"skill_ref": "s@x"}})
			var te *ToolError
			if !errors.As(err, &te) || te.Code != tc.wantCode {
				t.Fatalf("err = %v, want %s 信封", err, tc.wantCode)
			}
			if te.Reason != "why" || te.RunID == "" {
				t.Errorf("信封 reason=%q run_id=%q, want 透传 reason + 非空 run_id", te.Reason, te.RunID)
			}
			if te.From != "T1" || te.To != "T2" {
				t.Errorf("升档 from/to = %q/%q, want T1/T2（TIER_ESCALATED 附着于状态信封）", te.From, te.To)
			}
		})
	}
}

// 成功 + 升档：payload 附 tier_escalated 字段。
func TestRunSkillSucceededWithTierEscalation(t *testing.T) {
	launcher := &fakeLauncher{outcome: &RunOutcome{
		Status:        "succeeded",
		TierEscalated: &TierChange{From: "T0", To: "T1"},
	}}
	deps := runSkillDeps(oneSkillCatalog("s@x", nil), launcher)

	payload, err := runSkill(context.Background(), deps, &Call{Args: map[string]any{"skill_ref": "s@x"}})
	if err != nil {
		t.Fatalf("runSkill err = %v", err)
	}
	raw, _ := json.Marshal(payload)
	if !strings.Contains(string(raw), `"tier_escalated":{"from":"T0","to":"T1"}`) {
		t.Errorf("payload JSON = %s，want tier_escalated 字段", raw)
	}
}

// ---- Scenario: skill_ref 版本后缀解析 ----

func TestRunSkillVersionSuffixParsing(t *testing.T) {
	catalog := oneSkillCatalog("search-and-compare@ecom-x",
		map[string]skillpkg.Status{"1.0.1": skillpkg.StatusPublished})
	launcher := &fakeLauncher{outcome: &RunOutcome{Status: "succeeded"}}
	deps := runSkillDeps(catalog, launcher)

	_, err := runSkill(context.Background(), deps, &Call{Args: map[string]any{
		"skill_ref": "search-and-compare@ecom-x@1.0.1",
		"identity":  "id-a",
		"tier":      "T1",
	}})
	if err != nil {
		t.Fatalf("runSkill err = %v", err)
	}
	req := launcher.gotReq
	if req.SkillRef != "search-and-compare@ecom-x" || req.Version != "1.0.1" {
		t.Errorf("请求 ref/version = %q/%q, want search-and-compare@ecom-x / 1.0.1", req.SkillRef, req.Version)
	}
	if req.Identity != "id-a" || req.Tier != "T1" {
		t.Errorf("identity/tier = %q/%q, want 透传", req.Identity, req.Tier)
	}
}

func TestSplitVersionSuffix(t *testing.T) {
	cases := []struct {
		in, ref, version string
	}{
		{"name@site@1.0.1", "name@site", "1.0.1"},
		{"name@site", "name@site", ""},
		{"name@1.2.3", "name", "1.2.3"},
		{"name@site.example.com", "name@site.example.com", ""},
		{"plain", "plain", ""},
	}
	for _, tc := range cases {
		ref, version := splitVersionSuffix(tc.in)
		if ref != tc.ref || version != tc.version {
			t.Errorf("splitVersionSuffix(%q) = (%q, %q), want (%q, %q)",
				tc.in, ref, version, tc.ref, tc.version)
		}
	}
}

// ---- Scenario: RegisterRun/ReleaseRun 回调时序 ----

func TestRunSkillCallbackSequence(t *testing.T) {
	t.Run("succeeded：register → launch → release", func(t *testing.T) {
		var trace []string
		launcher := &fakeLauncher{outcome: &RunOutcome{Status: "succeeded"}, trace: &trace}
		deps := runSkillDeps(oneSkillCatalog("s@x", nil), launcher)

		if _, err := runSkill(context.Background(), deps,
			tracedCall(map[string]any{"skill_ref": "s@x"}, &trace)); err != nil {
			t.Fatalf("runSkill err = %v", err)
		}
		if len(trace) != 3 || !strings.HasPrefix(trace[0], "register:") ||
			trace[1] != "launch" || !strings.HasPrefix(trace[2], "release:") {
			t.Fatalf("回调时序 = %v, want [register:<id> launch release:<id>]", trace)
		}
		if trace[0][len("register:"):] != trace[2][len("release:"):] {
			t.Errorf("register/release 的 run_id 不一致：%v", trace)
		}
		if wantID := launcher.gotReq.RunID; trace[0] != "register:"+wantID {
			t.Errorf("登记的 run_id %q 与请求 RunID %q 不一致", trace[0], wantID)
		}
	})

	t.Run("needs_human：只 register 不 release", func(t *testing.T) {
		var trace []string
		launcher := &fakeLauncher{outcome: &RunOutcome{
			Status:     "needs_human",
			Escalation: &EscalationInfo{Kind: "needs_human", Reason: "captcha"},
		}, trace: &trace}
		deps := runSkillDeps(oneSkillCatalog("s@x", nil), launcher)

		_, err := runSkill(context.Background(), deps,
			tracedCall(map[string]any{"skill_ref": "s@x"}, &trace))
		var te *ToolError
		if !errors.As(err, &te) {
			t.Fatalf("err = %v, want 信封", err)
		}
		if len(trace) != 2 || !strings.HasPrefix(trace[0], "register:") || trace[1] != "launch" {
			t.Fatalf("回调时序 = %v, want [register:<id> launch]（Run 未终态不 release）", trace)
		}
	})
}

// ---- 依赖缺席与协议错误透传 ----

func TestRunSkillUnavailableWhenDepsNil(t *testing.T) {
	for _, deps := range []Deps{
		{},
		{Skills: oneSkillCatalog("s@x", nil)},
		{Runs: &fakeLauncher{}},
	} {
		_, err := runSkill(context.Background(), deps, &Call{Args: map[string]any{"skill_ref": "s@x"}})
		var te *ToolError
		if !errors.As(err, &te) || te.Code != CodeUnavailable {
			t.Errorf("deps=%+v err = %v, want UNAVAILABLE 信封", deps, err)
		}
	}
}

func TestRunSkillLauncherErrorPassthrough(t *testing.T) {
	sentinel := errors.New("回放器输入校验：缺必填 query")
	launcher := &fakeLauncher{err: sentinel}
	deps := runSkillDeps(oneSkillCatalog("s@x", nil), launcher)

	_, err := runSkill(context.Background(), deps, &Call{Args: map[string]any{"skill_ref": "s@x"}})
	if !errors.Is(err, sentinel) {
		t.Fatalf("err = %v, want 原样透传 %v", err, sentinel)
	}
	var te *ToolError
	if errors.As(err, &te) {
		t.Error("协议级错误不应被包成语义信封")
	}
}

func TestRunSkillMissingSkillRef(t *testing.T) {
	deps := runSkillDeps(oneSkillCatalog("s@x", nil), &fakeLauncher{})
	_, err := runSkill(context.Background(), deps, &Call{Args: map[string]any{}})
	var ba *ErrBadArg
	if !errors.As(err, &ba) || ba.Param != "skill_ref" {
		t.Fatalf("err = %v, want skill_ref 参数错误", err)
	}
}
