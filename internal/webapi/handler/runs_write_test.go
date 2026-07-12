package handler

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sort"
	"testing"
	"time"

	"github.com/WW-AI-Lab/Agent-RPA/internal/orchestrator"
	"github.com/WW-AI-Lab/Agent-RPA/internal/policy"
	"github.com/WW-AI-Lab/Agent-RPA/internal/registry"
	"github.com/WW-AI-Lab/Agent-RPA/internal/runmodel"
	"github.com/WW-AI-Lab/Agent-RPA/internal/webapi"
	"github.com/WW-AI-Lab/Agent-RPA/pkg/skillpkg"
	"github.com/gin-gonic/gin"
)

type testEnvelope struct {
	Data  json.RawMessage  `json:"data"`
	Error *webapi.APIError `json:"error"`
	Meta  webapi.Meta      `json:"meta"`
}

func governanceRouter(deps webapi.Dependencies) http.Handler {
	gin.SetMode(gin.TestMode)
	engine := gin.New()
	RegisterGovernanceRoutes(engine.Group(webapi.APIPrefix), deps, webapi.DefaultConfig())
	return engine
}

func request(t *testing.T, h http.Handler, method, path, body, etag string) (*httptest.ResponseRecorder, testEnvelope) {
	t.Helper()
	req := httptest.NewRequest(method, path, bytes.NewBufferString(body))
	req.Header.Set(webapi.RequestIDHeader, "req_test")
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	if etag != "" {
		req.Header.Set("If-Match", etag)
	}
	rr := httptest.NewRecorder()
	h.ServeHTTP(rr, req)
	var envelope testEnvelope
	if rr.Code != http.StatusNotModified && rr.Body.Len() > 0 {
		if err := json.Unmarshal(rr.Body.Bytes(), &envelope); err != nil {
			t.Fatalf("decode envelope: %v body=%s", err, rr.Body.String())
		}
	}
	return rr, envelope
}

type fakeRunCommands struct {
	submitCalls, approveCalls, rejectCalls int
	request                                orchestrator.ExecRequest
	run                                    *runmodel.Run
	err                                    error
}

func (f *fakeRunCommands) Submit(_ context.Context, req orchestrator.ExecRequest) (*runmodel.Run, error) {
	f.submitCalls++
	f.request = req
	return f.run, f.err
}
func (f *fakeRunCommands) Approve(context.Context, string) (*runmodel.Run, error) {
	f.approveCalls++
	return f.run, f.err
}
func (f *fakeRunCommands) Reject(context.Context, string) (*runmodel.Run, error) {
	f.rejectCalls++
	return f.run, f.err
}

type governanceRunReader struct {
	run   *runmodel.Run
	err   error
	calls int
}

func (f *governanceRunReader) GetRun(context.Context, string) (*runmodel.Run, error) {
	f.calls++
	return f.run, f.err
}
func (*governanceRunReader) ListRunsPage(context.Context, runmodel.RunPageFilter) (runmodel.RunPage, error) {
	return runmodel.RunPage{}, nil
}
func (*governanceRunReader) ListHealEvents(context.Context, string) ([]*runmodel.HealEvent, error) {
	return nil, nil
}
func (*governanceRunReader) ListEscalations(context.Context, runmodel.EscalationFilter) ([]*runmodel.Escalation, error) {
	return nil, nil
}

func TestCreateRunStrictValidationAndPortMapping(t *testing.T) {
	commands := &fakeRunCommands{run: &runmodel.Run{RunID: "run_1", Mode: runmodel.ModeReplay, SkillRef: "buy@shop", Status: runmodel.StatusRejected}}
	h := governanceRouter(webapi.Dependencies{RunCommands: commands})
	body := `{"mode":"replay","skill_ref":"buy@shop","inputs":{"password":"%vault:shop.password%"},"tier":"T1","identity":"buyer_1","domain":"shop.example","high_risk":true}`
	rr, envelope := request(t, h, http.MethodPost, "/api/v1/runs", body, "")
	if rr.Code != http.StatusCreated || envelope.Error != nil {
		t.Fatalf("status=%d body=%s", rr.Code, rr.Body.String())
	}
	if commands.submitCalls != 1 || commands.request.Origin != orchestrator.OriginManual || commands.request.Domain != "shop.example" || commands.request.Identity.Profile != "buyer_1" {
		t.Fatalf("Submit mapping=%+v calls=%d", commands.request, commands.submitCalls)
	}

	commands.submitCalls = 0
	rr, envelope = request(t, h, http.MethodPost, "/api/v1/runs", `{"mode":"replay","skill_ref":"buy@shop","domain":"shop.example","unknown":1}`, "")
	if rr.Code != http.StatusBadRequest || envelope.Error.Code != webapi.CodeInvalidRequest || commands.submitCalls != 0 {
		t.Fatalf("unknown field status=%d calls=%d body=%s", rr.Code, commands.submitCalls, rr.Body.String())
	}
	rr, envelope = request(t, h, http.MethodPost, "/api/v1/runs", `{"mode":"replay","skill_ref":"buy@shop","domain":"shop.example","inputs":{"password":"hunter2"}}`, "")
	if rr.Code != http.StatusBadRequest || envelope.Error.Code != webapi.CodeInvalidRequest || commands.submitCalls != 0 {
		t.Fatalf("plaintext status=%d calls=%d body=%s", rr.Code, commands.submitCalls, rr.Body.String())
	}
}

type fakeApprovals struct {
	items []*runmodel.Escalation
	calls int
}

func (f *fakeApprovals) CountEscalations(context.Context, runmodel.EscalationFilter) (int, error) {
	return len(f.items), nil
}

func (f *fakeApprovals) ListEscalationsPage(_ context.Context, filter runmodel.EscalationPageFilter) (runmodel.EscalationPage, error) {
	f.calls++
	items := append([]*runmodel.Escalation(nil), f.items...)
	sort.Slice(items, func(i, j int) bool {
		if items[i].At.Equal(items[j].At) {
			return items[i].ID > items[j].ID
		}
		return items[i].At.After(items[j].At)
	})
	var filtered []*runmodel.Escalation
	for _, item := range items {
		if !filter.AfterAt.IsZero() && (item.At.After(filter.AfterAt) || item.At.Equal(filter.AfterAt) && item.ID >= filter.AfterID) {
			continue
		}
		filtered = append(filtered, item)
	}
	hasMore := len(filtered) > filter.Limit
	if hasMore {
		filtered = filtered[:filter.Limit]
	}
	return runmodel.EscalationPage{Items: filtered, HasMore: hasMore}, nil
}

func TestApprovalsStableCursorAndConditionalRead(t *testing.T) {
	at := time.Date(2026, 7, 12, 1, 2, 3, 0, time.UTC)
	fake := &fakeApprovals{items: []*runmodel.Escalation{
		{ID: "esc_a", RunID: "run_a", Kind: runmodel.EscalationNeedsHuman, At: at, Disposition: runmodel.DispositionPending},
		{ID: "esc_c", RunID: "run_c", Kind: runmodel.EscalationNeedsApproval, At: at, Disposition: runmodel.DispositionPending},
		{ID: "esc_b", RunID: "run_b", Kind: runmodel.EscalationNeedsHuman, At: at, Disposition: runmodel.DispositionPending},
	}}
	h := governanceRouter(webapi.Dependencies{Approvals: fake})
	rr, first := request(t, h, http.MethodGet, "/api/v1/approvals?limit=2", "", "")
	if rr.Code != http.StatusOK || first.Meta.NextCursor == "" {
		t.Fatalf("first status=%d body=%s", rr.Code, rr.Body.String())
	}
	var firstItems []approvalView
	if err := json.Unmarshal(first.Data, &firstItems); err != nil || len(firstItems) != 2 || firstItems[0].EscalationID != "esc_c" || firstItems[1].EscalationID != "esc_b" {
		t.Fatalf("first items=%+v err=%v", firstItems, err)
	}
	rr, second := request(t, h, http.MethodGet, "/api/v1/approvals?limit=2&cursor="+first.Meta.NextCursor, "", "")
	var secondItems []approvalView
	_ = json.Unmarshal(second.Data, &secondItems)
	if rr.Code != http.StatusOK || len(secondItems) != 1 || secondItems[0].EscalationID != "esc_a" {
		t.Fatalf("second status=%d items=%+v body=%s", rr.Code, secondItems, rr.Body.String())
	}

	req := httptest.NewRequest(http.MethodGet, "/api/v1/approvals?limit=2", nil)
	req.Header.Set("If-None-Match", rr.Header().Get("ETag"))
	// 这里的 ETag 来自第二页，筛选表示不同，不能命中第一页。
	notModified := httptest.NewRecorder()
	h.ServeHTTP(notModified, req)
	if notModified.Code == http.StatusNotModified {
		t.Fatal("不同 page 表示不应错误命中 ETag")
	}
}

func TestDecisionConflictPreventsDuplicateCommand(t *testing.T) {
	reader := &governanceRunReader{run: &runmodel.Run{RunID: "run_1", Status: runmodel.StatusSucceeded}}
	commands := &fakeRunCommands{run: reader.run}
	h := governanceRouter(webapi.Dependencies{Runs: reader, RunCommands: commands})
	rr, envelope := request(t, h, http.MethodPost, "/api/v1/runs/run_1/decision", `{"decision":"approve"}`, "")
	if rr.Code != http.StatusConflict || envelope.Error.Code != webapi.CodeConflict || commands.approveCalls != 0 {
		t.Fatalf("status=%d calls=%d body=%s", rr.Code, commands.approveCalls, rr.Body.String())
	}

	reader.run.Status = runmodel.StatusNeedsHuman
	rr, envelope = request(t, h, http.MethodPost, "/api/v1/runs/run_1/decision", `{"decision":"approve"}`, "")
	if rr.Code != http.StatusOK || envelope.Error != nil || commands.approveCalls != 1 {
		t.Fatalf("status=%d calls=%d body=%s", rr.Code, commands.approveCalls, rr.Body.String())
	}
}

type fakeSkills struct {
	version *registry.SkillVersion
}

func (*fakeSkills) ListSkillsPage(context.Context, registry.SkillPageFilter) (registry.SkillPage, error) {
	return registry.SkillPage{}, nil
}
func (*fakeSkills) GetSkill(context.Context, string) (*registry.Skill, error) { return nil, nil }
func (f *fakeSkills) GetVersion(context.Context, string, string) (*registry.SkillVersion, error) {
	return f.version, nil
}
func (*fakeSkills) ListVersions(context.Context, string) ([]*registry.SkillVersion, error) {
	return nil, nil
}
func (*fakeSkills) GetDiff(context.Context, string, string, string) (*skillpkg.Diff, error) {
	return nil, nil
}
func (*fakeSkills) GetTrustScore(context.Context, string) (float64, error) { return 0, nil }

type fakeSkillCommands struct {
	calls    int
	skillRef string
	version  string
	to       skillpkg.Status
	evidence *registry.ShadowReplayEvidence
	err      error
}

func (f *fakeSkillCommands) TransitionStatus(_ context.Context, skillRef, version string, to skillpkg.Status, evidence *registry.ShadowReplayEvidence) error {
	f.calls++
	f.skillRef, f.version, f.to, f.evidence = skillRef, version, to, evidence
	return f.err
}

func governanceByIDRouter(deps webapi.Dependencies) http.Handler {
	gin.SetMode(gin.TestMode)
	engine := gin.New()
	group := engine.Group(webapi.APIPrefix)
	RegisterGovernanceRoutes(group, deps, webapi.DefaultConfig())
	RegisterSkillByIDTransitionRoute(group, deps, webapi.DefaultConfig())
	return engine
}

func TestSkillByIDTransitionReusesETagGateAndDoesNotSynthesizeEvidence(t *testing.T) {
	const skillRef = "folder/search@ecom-x"
	version := &registry.SkillVersion{
		SkillRef: skillRef, Version: "1.0.0", Status: skillpkg.StatusPublished, Document: []byte(`{"safe":true}`),
		Evidence: &registry.ShadowReplayEvidenceSummary{RunRef: "run_shadow", AllAssertions: true, Summary: "ALL_ASSERTIONS_PASSED", RecordedAt: time.Unix(1, 0).UTC()},
	}
	reader, commands := &fakeSkills{version: version}, &fakeSkillCommands{}
	h := governanceByIDRouter(webapi.Dependencies{Skills: reader, SkillCommands: commands})
	skillID, _ := webapi.EncodeSkillID(skillRef)
	path := "/api/v1/skills/by-id/" + skillID + "/versions/1.0.0/transition"
	body := `{"to":"deprecated"}`

	for _, etag := range []string{"", `"stale"`} {
		rr, envelope := request(t, h, http.MethodPost, path, body, etag)
		if rr.Code != http.StatusPreconditionFailed || envelope.Error == nil || commands.calls != 0 {
			t.Fatalf("etag=%q status=%d calls=%d body=%s", etag, rr.Code, commands.calls, rr.Body.String())
		}
	}
	review, _ := reviewVersion(version)
	etag, _ := webapi.ETag(review)
	rr, envelope := request(t, h, http.MethodPost, path, body, etag)
	if rr.Code != http.StatusOK || envelope.Error != nil || commands.calls != 1 || commands.skillRef != skillRef || commands.version != "1.0.0" || commands.to != skillpkg.StatusDeprecated || commands.evidence != nil {
		t.Fatalf("status=%d command=%+v body=%s", rr.Code, commands, rr.Body.String())
	}
}

func TestSkillByIDTransitionStaysBehindRouterCSRF(t *testing.T) {
	const authority = "127.0.0.1:7331"
	const skillRef = "folder/search@ecom-x"
	version := &registry.SkillVersion{SkillRef: skillRef, Version: "1.0.0", Status: skillpkg.StatusTrialing, Document: []byte(`{"safe":true}`)}
	commands := &fakeSkillCommands{}
	cfg := webapi.DefaultConfig()
	cfg.Authority = authority
	h := webapi.NewRouterWithOptions(func(group *gin.RouterGroup) {
		RegisterSkillByIDTransitionRoute(group, webapi.Dependencies{Skills: &fakeSkills{version: version}, SkillCommands: commands}, cfg)
	}, webapi.RouterOptions{Config: cfg})
	skillID, _ := webapi.EncodeSkillID(skillRef)
	req := httptest.NewRequest(http.MethodPost, "http://"+authority+"/api/v1/skills/by-id/"+skillID+"/versions/1.0.0/transition", bytes.NewBufferString(`{"to":"published"}`))
	req.Host = authority
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Origin", "http://"+authority)
	rr := httptest.NewRecorder()
	h.ServeHTTP(rr, req)
	if rr.Code != http.StatusForbidden || commands.calls != 0 {
		t.Fatalf("status=%d calls=%d body=%s", rr.Code, commands.calls, rr.Body.String())
	}
}

func TestSkillTransitionRequiresETagAndPassesEvidence(t *testing.T) {
	version := &registry.SkillVersion{SkillRef: "buy@shop", Version: "1.0.0", Status: skillpkg.StatusTrialing, Document: []byte(`{"safe":true}`)}
	reader, commands := &fakeSkills{version: version}, &fakeSkillCommands{}
	h := governanceRouter(webapi.Dependencies{Skills: reader, SkillCommands: commands})
	body := `{"to":"published","evidence":{"run_ref":"run_shadow","all_assertions":true,"summary":"all passed"}}`
	rr, envelope := request(t, h, http.MethodPost, "/api/v1/skills/buy@shop/versions/1.0.0/transition", body, "")
	if rr.Code != http.StatusPreconditionFailed || envelope.Error.Code != webapi.CodePreconditionFailed || commands.calls != 0 {
		t.Fatalf("missing if-match status=%d calls=%d body=%s", rr.Code, commands.calls, rr.Body.String())
	}
	review, _ := reviewVersion(version)
	etag, _ := webapi.ETag(review)
	rr, envelope = request(t, h, http.MethodPost, "/api/v1/skills/buy@shop/versions/1.0.0/transition", body, etag)
	if rr.Code != http.StatusOK || envelope.Error != nil || commands.calls != 1 || commands.to != skillpkg.StatusPublished || commands.evidence == nil || commands.evidence.RunRef != "run_shadow" {
		t.Fatalf("status=%d calls=%d evidence=%+v body=%s", rr.Code, commands.calls, commands.evidence, rr.Body.String())
	}
}

type fakePolicies struct {
	items       []*policy.SitePolicy
	get         *policy.SitePolicy
	getErr      error
	getCalls    int
	upsertCalls int
	upserted    *policy.SitePolicy
}

func (f *fakePolicies) List(context.Context) ([]*policy.SitePolicy, error) { return f.items, nil }
func (f *fakePolicies) Get(context.Context, string) (*policy.SitePolicy, error) {
	f.getCalls++
	return f.get, f.getErr
}
func (f *fakePolicies) Upsert(_ context.Context, p *policy.SitePolicy) error {
	f.upsertCalls++
	f.upserted = p
	return nil
}

func TestPolicyValidationAndIfMatchPreserveOriginal(t *testing.T) {
	current := policy.DefaultPolicy("shop.example")
	fake := &fakePolicies{get: &current}
	h := governanceRouter(webapi.Dependencies{Policies: fake})
	bad := `{"rate_per_sec":-1,"max_concurrency":1,"allow_high_risk":false,"budget_tokens":100}`
	rr, envelope := request(t, h, http.MethodPut, "/api/v1/policies/shop.example", bad, `"stale"`)
	if rr.Code != http.StatusBadRequest || envelope.Error.Code != webapi.CodeInvalidRequest || fake.getCalls != 0 || fake.upsertCalls != 0 {
		t.Fatalf("invalid status=%d get=%d upsert=%d body=%s", rr.Code, fake.getCalls, fake.upsertCalls, rr.Body.String())
	}

	good := `{"rate_per_sec":2,"max_concurrency":3,"forbidden_zones":["/pay"],"allow_high_risk":false,"budget_tokens":500}`
	currentETag, _ := webapi.ETag(newPolicyView(&current, "explicit"))
	rr, envelope = request(t, h, http.MethodPut, "/api/v1/policies/shop.example", good, currentETag)
	if rr.Code != http.StatusOK || envelope.Error != nil || fake.upsertCalls != 1 || fake.upserted.RatePerSec != 2 {
		t.Fatalf("valid status=%d upsert=%d policy=%+v body=%s", rr.Code, fake.upsertCalls, fake.upserted, rr.Body.String())
	}
}

func TestPolicyReadReturnsConservativeDefaultWithoutWrite(t *testing.T) {
	fake := &fakePolicies{getErr: policy.ErrPolicyNotFound}
	h := governanceRouter(webapi.Dependencies{Policies: fake})
	rr, envelope := request(t, h, http.MethodGet, "/api/v1/policies/new.example", "", "")
	if rr.Code != http.StatusOK || envelope.Error != nil || fake.getCalls != 1 || fake.upsertCalls != 0 {
		t.Fatalf("status=%d get=%d upsert=%d body=%s", rr.Code, fake.getCalls, fake.upsertCalls, rr.Body.String())
	}
	var view policyView
	if err := json.Unmarshal(envelope.Data, &view); err != nil || view.Source != "default" || view.MaxConcurrency != policy.DefaultMaxConcurrency {
		t.Fatalf("view=%+v err=%v", view, err)
	}
}

type fakeScheduler struct {
	items      []orchestrator.TriggerInfo
	setCalls   int
	setID      string
	setEnabled bool
	fireCalls  int
	run        *runmodel.Run
	err        error
}

func (f *fakeScheduler) List() []orchestrator.TriggerInfo {
	return append([]orchestrator.TriggerInfo(nil), f.items...)
}
func (f *fakeScheduler) SetEnabled(id string, enabled bool) error {
	f.setCalls++
	f.setID, f.setEnabled = id, enabled
	return f.err
}
func (f *fakeScheduler) Fire(context.Context, string) (*runmodel.Run, error) {
	f.fireCalls++
	return f.run, f.err
}

func TestSchedulePatchAndFireDelegateOnlyFacade(t *testing.T) {
	current := orchestrator.TriggerInfo{ID: "nightly", Kind: orchestrator.TriggerCron, Enabled: true, NextFire: time.Now().UTC()}
	fake := &fakeScheduler{items: []orchestrator.TriggerInfo{current}, run: &runmodel.Run{RunID: "run_fire", Mode: runmodel.ModeReplay, Status: runmodel.StatusRejected}}
	h := governanceRouter(webapi.Dependencies{Scheduler: fake})
	etag, _ := webapi.ETag(newScheduleView(current))
	rr, envelope := request(t, h, http.MethodPatch, "/api/v1/schedules/nightly", `{"enabled":false}`, etag)
	if rr.Code != http.StatusOK || envelope.Error != nil || fake.setCalls != 1 || fake.setID != "nightly" || fake.setEnabled {
		t.Fatalf("patch status=%d calls=%d body=%s", rr.Code, fake.setCalls, rr.Body.String())
	}
	rr, envelope = request(t, h, http.MethodPost, "/api/v1/schedules/nightly/fire", "", "")
	if rr.Code != http.StatusCreated || envelope.Error != nil || fake.fireCalls != 1 {
		t.Fatalf("fire status=%d calls=%d body=%s", rr.Code, fake.fireCalls, rr.Body.String())
	}
}
