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
	filter  observability.MetricsFilter
	calls   int
}

func (f *fakeMetricsReader) Summary(_ context.Context, filter observability.MetricsFilter) (observability.MetricsSummary, error) {
	f.calls++
	f.filter = filter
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
		RunsWithHeal: 2, HealRate: .2, ReplayTokenAnomalies: 1,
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
	recorder := performRead(readTestEngine(webapi.Dependencies{Runs: runs, Metrics: metrics, Approvals: approvals}), http.MethodGet, target, nil)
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
		} `json:"data"`
	}
	if err := json.Unmarshal(recorder.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	if body.Data.Metrics.Runs != 10 || body.Data.Metrics.SuccessRate != .8 || body.Data.Metrics.ReplayTokenAnomalies != 1 || body.Data.Pending.Count != 1 || len(body.Data.Recent.Items) != 1 {
		t.Fatalf("overview body=%s", recorder.Body.String())
	}
	if metrics.calls != 1 || approvals.calls != 1 || runs.pageCalls != 1 {
		t.Fatalf("port calls metrics/approvals/runs=%d/%d/%d", metrics.calls, approvals.calls, runs.pageCalls)
	}
	etag := recorder.Header().Get("ETag")
	if etag == "" {
		t.Fatal("overview missing ETag")
	}
	notModified := performRead(readTestEngine(webapi.Dependencies{Runs: runs, Metrics: metrics, Approvals: approvals}), http.MethodGet, target, map[string]string{"If-None-Match": etag})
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
	if count := strings.Count(body, `"status":"unavailable"`); count != 3 || !strings.Contains(body, `"reason":"NOT_ASSEMBLED"`) || strings.Contains(body, `"runs":0`) || strings.Contains(body, `"count":0`) {
		t.Fatalf("unavailable semantics missing: %s", body)
	}
}
