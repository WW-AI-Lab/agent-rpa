package handler

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/WW-AI-Lab/Agent-RPA/internal/observability"
	"github.com/WW-AI-Lab/Agent-RPA/internal/runmodel"
	"github.com/WW-AI-Lab/Agent-RPA/internal/webapi"
)

type fakeMetricsReader struct {
	summary observability.MetricsSummary
	filters []observability.MetricsFilter
	calls   int
}

type fakeRunOverviewReader struct {
	result webapi.RunManagementOverview
	calls  int
}

func (f *fakeRunOverviewReader) RunManagementOverview(context.Context, runmodel.RunFilter) (webapi.RunManagementOverview, error) {
	f.calls++
	return f.result, nil
}

func (f *fakeMetricsReader) Summary(_ context.Context, filter observability.MetricsFilter) (observability.MetricsSummary, error) {
	f.calls++
	f.filters = append(f.filters, filter)
	return f.summary, nil
}

type fakeApprovalReader struct {
	pending []*runmodel.Escalation
	calls   int
}

func (f *fakeApprovalReader) CountEscalations(context.Context, runmodel.EscalationFilter) (int, error) {
	f.calls++
	return len(f.pending), nil
}

func (f *fakeApprovalReader) ListEscalationsPage(context.Context, runmodel.EscalationPageFilter) (runmodel.EscalationPage, error) {
	return runmodel.EscalationPage{Items: f.pending}, nil
}

func TestOverviewAggregatesRealPortsAndUsesBoundedLatestRuns(t *testing.T) {
	since := time.Date(2026, 7, 11, 0, 0, 0, 0, time.UTC)
	until := since.Add(24 * time.Hour)
	metrics := &fakeMetricsReader{summary: observability.MetricsSummary{
		Runs: 10, Succeeded: 8, Failed: 2, SuccessRate: .8,
		RunsWithHeal: 2, HealRate: .2, ReplayTokenAnomalies: 1, TotalTokens: 9,
	}}
	approvals := &fakeApprovalReader{pending: []*runmodel.Escalation{{ID: "esc_1"}}}
	runs := &fakeRunReader{}
	runs.pageFn = func(filter runmodel.RunPageFilter) (runmodel.RunPage, error) {
		if filter.Limit != recentRunLimit || !filter.Descending || !filter.Since.Equal(since) || !filter.Until.Equal(until) {
			t.Fatalf("overview run filter=%#v", filter)
		}
		return runmodel.RunPage{Runs: []*runmodel.Run{{RunID: "run_latest", Status: runmodel.StatusSucceeded, CreatedAt: until.Add(-time.Minute), UpdatedAt: until}}}, nil
	}
	target := "/api/v1/overview?since=" + since.Format(time.RFC3339) + "&until=" + until.Format(time.RFC3339)
	system := &fakeSystemReader{snapshot: webapi.SystemSnapshot{Ready: true, Components: map[string]string{"orchestrator": "running"}}}
	runOverview := &fakeRunOverviewReader{result: webapi.RunManagementOverview{HealTokenCost: 21}}
	recorder := performRead(readTestEngine(webapi.Dependencies{Runs: runs, Metrics: metrics, Approvals: approvals, System: system, RunOverview: runOverview}), http.MethodGet, target, nil)
	if recorder.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s", recorder.Code, recorder.Body.String())
	}
	var body struct {
		Data struct {
			Metrics struct {
				Runs                 int     `json:"runs"`
				SuccessRate          float64 `json:"success_rate"`
				ReplayTokenAnomalies int     `json:"replay_token_anomalies"`
			} `json:"metrics"`
			Pending struct {
				Count int `json:"count"`
			} `json:"pending_escalations"`
			Recent struct {
				Items []runSummaryDTO `json:"items"`
			} `json:"recent_runs"`
			Terminal overviewTerminalSection   `json:"terminal_distribution"`
			Tokens   overviewTokenSection      `json:"token_accounting"`
			Trend    webapi.CapabilityStatus   `json:"trend"`
			Health   overviewComponentsSection `json:"component_health"`
		} `json:"data"`
	}
	if err := json.Unmarshal(recorder.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	if body.Data.Metrics.Runs != 10 || body.Data.Metrics.SuccessRate != .8 || body.Data.Metrics.ReplayTokenAnomalies != 1 ||
		body.Data.Pending.Count != 1 || len(body.Data.Recent.Items) != 1 || body.Data.Terminal.Succeeded == nil || *body.Data.Terminal.Succeeded != 8 ||
		body.Data.Tokens.Replay.Tokens == nil || *body.Data.Tokens.Replay.Tokens != 9 || body.Data.Tokens.Heal.Tokens == nil || *body.Data.Tokens.Heal.Tokens != 21 ||
		body.Data.Trend.Status != webapi.AvailabilityUnavailable || body.Data.Health.Items["orchestrator"] != "running" {
		t.Fatalf("overview body=%s", recorder.Body.String())
	}
	if metrics.calls != 2 || metrics.filters[1].Mode != runmodel.ModeReplay || approvals.calls != 1 || runs.pageCalls != 1 || system.calls != 1 || runOverview.calls != 1 {
		t.Fatalf("port calls metrics/approvals/runs/system/overview=%d/%d/%d/%d/%d", metrics.calls, approvals.calls, runs.pageCalls, system.calls, runOverview.calls)
	}
	etag := recorder.Header().Get("ETag")
	if etag == "" {
		t.Fatal("overview missing ETag")
	}
	notModified := performRead(readTestEngine(webapi.Dependencies{Runs: runs, Metrics: metrics, Approvals: approvals, System: system, RunOverview: runOverview}), http.MethodGet, target, map[string]string{"If-None-Match": etag})
	if notModified.Code != http.StatusNotModified || notModified.Body.Len() != 0 {
		t.Fatalf("overview 304 status=%d body=%q", notModified.Code, notModified.Body.String())
	}
}

func TestOverviewMarksOptionalSourcesUnavailableInsteadOfFakeZero(t *testing.T) {
	recorder := performRead(readTestEngine(webapi.Dependencies{}), http.MethodGet, "/api/v1/overview", nil)
	if recorder.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s", recorder.Code, recorder.Body.String())
	}
	body := recorder.Body.String()
	if count := strings.Count(body, `"status":"unavailable"`); count < 8 || !strings.Contains(body, `"reason":"NOT_ASSEMBLED"`) ||
		!strings.Contains(body, `"reason":"NO_TIME_SERIES_SOURCE"`) || !strings.Contains(body, `"reason":"NO_AGGREGATE_SOURCE"`) ||
		strings.Contains(body, `"runs":0`) || strings.Contains(body, `"count":0`) || strings.Contains(body, `"tokens":0`) {
		t.Fatalf("unavailable semantics missing: %s", body)
	}
}

func TestOverviewRecentRunsUsesManagementSummaryWithoutNPlusOne(t *testing.T) {
	at := time.Date(2026, 7, 12, 1, 0, 0, 0, time.UTC)
	management := &fakeRunManagementReader{page: webapi.RunManagementPage{Items: []webapi.RunManagementSummary{{
		Run: &runmodel.Run{RunID: "run_1", CreatedAt: at, UpdatedAt: at}, HealTokenCost: 17, PendingApproval: true, HasException: true,
	}}}}
	recorder := performRead(readTestEngine(webapi.Dependencies{RunManagement: management}), http.MethodGet, "/api/v1/overview", nil)
	if recorder.Code != http.StatusOK || management.calls != 1 || management.filter.Limit != recentRunLimit || !management.filter.Descending {
		t.Fatalf("status=%d calls=%d filter=%+v body=%s", recorder.Code, management.calls, management.filter, recorder.Body.String())
	}
	for _, want := range []string{`"heal_token_cost":17`, `"pending_approval":true`, `"has_exception":true`} {
		if !strings.Contains(recorder.Body.String(), want) {
			t.Fatalf("missing %s: %s", want, recorder.Body.String())
		}
	}
}
