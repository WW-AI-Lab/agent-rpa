package handler

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/WW-AI-Lab/Agent-RPA/internal/runmodel"
	"github.com/WW-AI-Lab/Agent-RPA/internal/webapi"
	"github.com/gin-gonic/gin"
)

type fakeRunReader struct {
	getRun        *runmodel.Run
	getErr        error
	pageFn        func(runmodel.RunPageFilter) (runmodel.RunPage, error)
	heals         []*runmodel.HealEvent
	escalations   []*runmodel.Escalation
	pageCalls     int
	getCalls      int
	healCalls     int
	escalateCalls int
}

type fakeRunManagementReader struct {
	page   webapi.RunManagementPage
	err    error
	filter runmodel.RunPageFilter
	calls  int
}

func (f *fakeRunManagementReader) ListRunManagementPage(_ context.Context, filter runmodel.RunPageFilter) (webapi.RunManagementPage, error) {
	f.calls++
	f.filter = filter
	return f.page, f.err
}

func (f *fakeRunReader) GetRun(context.Context, string) (*runmodel.Run, error) {
	f.getCalls++
	return f.getRun, f.getErr
}

func (f *fakeRunReader) ListRunsPage(_ context.Context, filter runmodel.RunPageFilter) (runmodel.RunPage, error) {
	f.pageCalls++
	if f.pageFn == nil {
		return runmodel.RunPage{}, nil
	}
	return f.pageFn(filter)
}

func (f *fakeRunReader) ListHealEvents(context.Context, string) ([]*runmodel.HealEvent, error) {
	f.healCalls++
	return f.heals, nil
}

func (f *fakeRunReader) ListEscalations(context.Context, runmodel.EscalationFilter) ([]*runmodel.Escalation, error) {
	f.escalateCalls++
	return f.escalations, nil
}

type maskingRedactor struct{ secret string }

func (r maskingRedactor) Redact(value string) string {
	return strings.ReplaceAll(value, r.secret, "***")
}

func (r maskingRedactor) RedactValue(value any) any {
	raw, _ := json.Marshal(value)
	var out any
	_ = json.Unmarshal([]byte(r.Redact(string(raw))), &out)
	return out
}

func readTestEngine(deps webapi.Dependencies) *gin.Engine {
	gin.SetMode(gin.ReleaseMode)
	engine := gin.New()
	RegisterReadRoutes(engine.Group(webapi.APIPrefix), deps)
	return engine
}

func performRead(engine http.Handler, method, target string, headers map[string]string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, target, nil)
	for key, value := range headers {
		req.Header.Set(key, value)
	}
	recorder := httptest.NewRecorder()
	engine.ServeHTTP(recorder, req)
	return recorder
}

func decodeEnvelope(t *testing.T, recorder *httptest.ResponseRecorder) webapi.Envelope {
	t.Helper()
	var envelope webapi.Envelope
	if err := json.Unmarshal(recorder.Body.Bytes(), &envelope); err != nil {
		t.Fatalf("decode envelope: %v; body=%s", err, recorder.Body.String())
	}
	return envelope
}

func TestRunListUsesBoundedKeysetFilterAndBindsCursor(t *testing.T) {
	at := time.Date(2026, 7, 12, 1, 2, 3, 0, time.UTC)
	reader := &fakeRunReader{}
	reader.pageFn = func(filter runmodel.RunPageFilter) (runmodel.RunPage, error) {
		if filter.Limit != 2 || filter.Status != runmodel.StatusRunning || filter.Mode != runmodel.ModeReplay || filter.SkillRef != "skill:1" {
			t.Fatalf("unexpected filter: %#v", filter)
		}
		if reader.pageCalls == 1 {
			if !filter.AfterCreatedAt.IsZero() || filter.AfterRunID != "" {
				t.Fatalf("first page got cursor anchor: %#v", filter)
			}
			return runmodel.RunPage{Runs: []*runmodel.Run{
				{RunID: "run_1", Mode: runmodel.ModeReplay, SkillRef: "skill:1", Status: runmodel.StatusRunning, CreatedAt: at, UpdatedAt: at},
				{RunID: "run_2", Mode: runmodel.ModeReplay, SkillRef: "skill:1", Status: runmodel.StatusRunning, CreatedAt: at, UpdatedAt: at},
			}, HasMore: true}, nil
		}
		if !filter.AfterCreatedAt.Equal(at) || filter.AfterRunID != "run_2" {
			t.Fatalf("second page anchor = %#v", filter)
		}
		return runmodel.RunPage{Runs: []*runmodel.Run{{RunID: "run_3", Mode: runmodel.ModeReplay, SkillRef: "skill:1", Status: runmodel.StatusRunning, CreatedAt: at.Add(time.Second), UpdatedAt: at.Add(time.Second)}}}, nil
	}
	engine := readTestEngine(webapi.Dependencies{Runs: reader})
	base := "/api/v1/runs?status=running&mode=replay&skill_ref=skill:1&since=2026-07-12T00:00:00Z&until=2026-07-13T00:00:00Z&limit=2"
	first := performRead(engine, http.MethodGet, base, map[string]string{webapi.RequestIDHeader: "req-1"})
	if first.Code != http.StatusOK {
		t.Fatalf("first status=%d body=%s", first.Code, first.Body.String())
	}
	envelope := decodeEnvelope(t, first)
	if envelope.Meta.NextCursor == "" {
		t.Fatal("missing next_cursor")
	}
	second := performRead(engine, http.MethodGet, base+"&cursor="+envelope.Meta.NextCursor, nil)
	if second.Code != http.StatusOK || reader.pageCalls != 2 {
		t.Fatalf("second status=%d calls=%d body=%s", second.Code, reader.pageCalls, second.Body.String())
	}

	mismatch := performRead(engine, http.MethodGet, strings.Replace(base, "status=running", "status=failed", 1)+"&cursor="+envelope.Meta.NextCursor, nil)
	if mismatch.Code != http.StatusBadRequest || reader.pageCalls != 2 {
		t.Fatalf("cursor mismatch status=%d calls=%d", mismatch.Code, reader.pageCalls)
	}
	if got := decodeEnvelope(t, mismatch).Error.Code; got != webapi.CodeInvalidCursor {
		t.Fatalf("cursor mismatch code=%s", got)
	}
}

func TestRunListRejectsInvalidQueryBeforePort(t *testing.T) {
	reader := &fakeRunReader{}
	engine := readTestEngine(webapi.Dependencies{Runs: reader})
	for _, target := range []string{
		"/api/v1/runs?status=unknown",
		"/api/v1/runs?mode=invalid",
		"/api/v1/runs?limit=201",
		"/api/v1/runs?since=2026-07-13T00:00:00Z&until=2026-07-12T00:00:00Z",
		"/api/v1/runs?unexpected=true",
	} {
		recorder := performRead(engine, http.MethodGet, target, nil)
		if recorder.Code != http.StatusBadRequest {
			t.Fatalf("%s status=%d", target, recorder.Code)
		}
	}
	if reader.pageCalls != 0 {
		t.Fatalf("invalid queries reached port %d times", reader.pageCalls)
	}
}

func TestRunListPrefersSingleBoundedManagementPage(t *testing.T) {
	at := time.Date(2026, 7, 12, 3, 0, 0, 0, time.UTC)
	management := &fakeRunManagementReader{page: webapi.RunManagementPage{
		Items: []webapi.RunManagementSummary{{
			Run:           &runmodel.Run{RunID: "run_1", Mode: runmodel.ModeReplay, Status: runmodel.StatusNeedsHuman, TokenCost: 0, CreatedAt: at, UpdatedAt: at},
			HealTokenCost: 23, PendingApproval: true, HasException: true,
		}},
	}}
	legacy := &fakeRunReader{pageFn: func(runmodel.RunPageFilter) (runmodel.RunPage, error) {
		t.Fatal("legacy page must not be called when management port is assembled")
		return runmodel.RunPage{}, nil
	}}
	recorder := performRead(readTestEngine(webapi.Dependencies{Runs: legacy, RunManagement: management}), http.MethodGet, "/api/v1/runs?limit=7", nil)
	if recorder.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s", recorder.Code, recorder.Body.String())
	}
	body := recorder.Body.String()
	for _, want := range []string{`"run_token_cost":0`, `"heal_token_cost":23`, `"pending_approval":true`, `"has_exception":true`} {
		if !strings.Contains(body, want) {
			t.Fatalf("missing %s: %s", want, body)
		}
	}
	if management.calls != 1 || management.filter.Limit != 7 || legacy.pageCalls != 0 {
		t.Fatalf("management calls=%d filter=%+v legacy_calls=%d", management.calls, management.filter, legacy.pageCalls)
	}
}

func TestRunListLegacyFallbackKeepsSummaryFieldsOptional(t *testing.T) {
	at := time.Date(2026, 7, 12, 3, 0, 0, 0, time.UTC)
	legacy := &fakeRunReader{pageFn: func(runmodel.RunPageFilter) (runmodel.RunPage, error) {
		return runmodel.RunPage{Runs: []*runmodel.Run{{RunID: "run_legacy", CreatedAt: at, UpdatedAt: at}}}, nil
	}}
	recorder := performRead(readTestEngine(webapi.Dependencies{Runs: legacy}), http.MethodGet, "/api/v1/runs", nil)
	if recorder.Code != http.StatusOK || legacy.pageCalls != 1 {
		t.Fatalf("status=%d calls=%d body=%s", recorder.Code, legacy.pageCalls, recorder.Body.String())
	}
	for _, absent := range []string{`"heal_token_cost"`, `"pending_approval"`, `"has_exception"`} {
		if strings.Contains(recorder.Body.String(), absent) {
			t.Fatalf("legacy fallback fabricated %s: %s", absent, recorder.Body.String())
		}
	}
}

func TestRunDetailAggregatesSafeFieldsAndRedactsFreeText(t *testing.T) {
	at := time.Date(2026, 7, 12, 1, 0, 0, 0, time.UTC)
	reader := &fakeRunReader{
		getRun: &runmodel.Run{
			RunID: "run_1", Mode: runmodel.ModeReplay, SkillRef: "skill:1", Inputs: map[string]any{
				"query": "phone", "password": "%vault:shop.password%", "api_token": "unregistered-token",
				"nested": map[string]any{"note": "secret", "cookie": "session-cookie", "proxy_credentials": "proxy-secret", "seed": "identity-seed"},
			},
			Identity: runmodel.Identity{Profile: "buyer_alias", Seed: "identity-seed"}, Status: runmodel.StatusSucceeded,
			Transitions: []runmodel.Transition{{From: runmodel.StatusRunning, To: runmodel.StatusSucceeded, Reason: "secret", At: at}},
			Checkpoint:  &runmodel.Checkpoint{NodeID: "node-1", Progress: "secret", BudgetUsed: 2, At: at},
			Artifacts:   []string{"artifact://run_run_1/step1.png"}, CreatedAt: at.Add(-time.Minute), UpdatedAt: at,
		},
		heals:       []*runmodel.HealEvent{{ID: "heal_1", RunID: "run_1", Step: "node-1", Level: runmodel.HealL2, Outcome: runmodel.HealSucceeded, TokenCost: 12, At: at}},
		escalations: []*runmodel.Escalation{{ID: "esc_1", RunID: "run_1", Kind: runmodel.EscalationNeedsApproval, Reason: "secret", At: at, Disposition: runmodel.DispositionPending}},
	}
	engine := readTestEngine(webapi.Dependencies{Runs: reader, Redactor: maskingRedactor{secret: "secret"}})
	recorder := performRead(engine, http.MethodGet, "/api/v1/runs/run_1", map[string]string{webapi.RequestIDHeader: "req-1"})
	if recorder.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s", recorder.Code, recorder.Body.String())
	}
	body := recorder.Body.String()
	for _, forbidden := range []string{"unregistered-token", "session-cookie", "proxy-secret", "identity-seed", `"api_token"`, `"cookie"`, `"proxy_credentials"`, `"seed"`, `"identity"`, `"progress"`} {
		if strings.Contains(body, forbidden) {
			t.Fatalf("response leaked %q: %s", forbidden, body)
		}
	}
	if !strings.Contains(body, `"total_heal_token_cost":12`) || !strings.Contains(body, `"reason":"***"`) ||
		!strings.Contains(body, `"input_summary"`) || !strings.Contains(body, `"query":"phone"`) ||
		!strings.Contains(body, `"password":"%vault:shop.password%"`) || !strings.Contains(body, `"identity_alias":"buyer_alias"`) ||
		!strings.Contains(body, `"download_url":"/api/v1/runs/run_1/artifacts/step1.png?disposition=attachment"`) {
		t.Fatalf("missing ledger/redaction: %s", body)
	}
	if reader.getCalls != 1 || reader.healCalls != 1 || reader.escalateCalls != 1 {
		t.Fatalf("port calls get/heal/esc=%d/%d/%d", reader.getCalls, reader.healCalls, reader.escalateCalls)
	}
}

func TestRunDetailNotFoundUsesStableSafeError(t *testing.T) {
	reader := &fakeRunReader{getErr: errors.Join(runmodel.ErrRunNotFound, errors.New("/host/private/praxis.db"))}
	recorder := performRead(readTestEngine(webapi.Dependencies{Runs: reader}), http.MethodGet, "/api/v1/runs/run_missing", nil)
	if recorder.Code != http.StatusNotFound {
		t.Fatalf("status=%d body=%s", recorder.Code, recorder.Body.String())
	}
	envelope := decodeEnvelope(t, recorder)
	if envelope.Error.Code != webapi.CodeRunNotFound || strings.Contains(recorder.Body.String(), "/host/private") {
		t.Fatalf("unsafe not found response: %s", recorder.Body.String())
	}
}
