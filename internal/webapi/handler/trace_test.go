package handler

import (
	"context"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/WW-AI-Lab/Agent-RPA/internal/observability"
	"github.com/WW-AI-Lab/Agent-RPA/internal/runmodel"
	"github.com/WW-AI-Lab/Agent-RPA/internal/webapi"
)

type fakeTraceReader struct {
	steps        []observability.StepTrace
	network      []observability.NetworkSummary
	traceCalls   int
	networkCalls int
}

func (f *fakeTraceReader) Trace(context.Context, string) ([]observability.StepTrace, error) {
	f.traceCalls++
	return f.steps, nil
}

func (f *fakeTraceReader) NetworkSummaries(context.Context, string) ([]observability.NetworkSummary, error) {
	f.networkCalls++
	return f.network, nil
}

func TestTracePreservesOrderAndRedactsFreeText(t *testing.T) {
	runs := &fakeRunReader{getRun: &runmodel.Run{RunID: "run_1"}}
	trace := &fakeTraceReader{steps: []observability.StepTrace{
		{NodeID: "node-1", Intent: "type secret", Status: "succeeded", LocatorAttempts: []observability.StepLocatorAttempt{{Kind: "css", Value: "secret"}}},
		{NodeID: "node-2", Intent: "click", Status: "succeeded", ArtifactURI: "artifact://run_run_1/step2.png", Assertions: []observability.StepAssertion{{Kind: "text", Expr: "secret", Passed: true}}},
	}}
	engine := readTestEngine(webapi.Dependencies{Runs: runs, Trace: trace, Redactor: maskingRedactor{secret: "secret"}})
	recorder := performRead(engine, http.MethodGet, "/api/v1/runs/run_1/trace", nil)
	if recorder.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s", recorder.Code, recorder.Body.String())
	}
	body := recorder.Body.String()
	if strings.Contains(body, "secret") || !strings.Contains(body, `"node_id":"node-1"`) || strings.Index(body, "node-1") > strings.Index(body, "node-2") {
		t.Fatalf("trace unsafe or reordered: %s", body)
	}
	if !strings.Contains(body, `"preview_url":"/api/v1/runs/run_1/artifacts/step2.png?disposition=inline"`) || strings.Contains(body, "file://") {
		t.Fatalf("trace descriptor missing or unsafe: %s", body)
	}
}

func TestNetworkDTOCannotExposeURLHeadersOrBody(t *testing.T) {
	runs := &fakeRunReader{getRun: &runmodel.Run{RunID: "run_1"}}
	trace := &fakeTraceReader{network: []observability.NetworkSummary{{
		Domain: "example.com", Method: "GET", StatusCode: 200, Duration: 12 * time.Millisecond,
		At: time.Date(2026, 7, 12, 1, 0, 0, 0, time.UTC),
	}}}
	recorder := performRead(readTestEngine(webapi.Dependencies{Runs: runs, Trace: trace}), http.MethodGet, "/api/v1/runs/run_1/network", nil)
	if recorder.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s", recorder.Code, recorder.Body.String())
	}
	body := recorder.Body.String()
	if !strings.Contains(body, `"domain":"example.com"`) || !strings.Contains(body, `"duration_ms":12`) {
		t.Fatalf("missing safe network fields: %s", body)
	}
	for _, forbidden := range []string{"url", "header", "body", "cookie", "authorization", "token="} {
		if strings.Contains(strings.ToLower(body), forbidden) {
			t.Fatalf("network response contains forbidden field %q: %s", forbidden, body)
		}
	}
}

func TestTraceDistinguishesEmptyFromUnavailableAndChecksRunFirst(t *testing.T) {
	runs := &fakeRunReader{getRun: &runmodel.Run{RunID: "run_1"}}
	trace := &fakeTraceReader{}
	empty := performRead(readTestEngine(webapi.Dependencies{Runs: runs, Trace: trace}), http.MethodGet, "/api/v1/runs/run_1/trace", nil)
	if empty.Code != http.StatusOK || !strings.Contains(empty.Body.String(), `"status":"available"`) || !strings.Contains(empty.Body.String(), `"items":[]`) {
		t.Fatalf("empty semantics: status=%d body=%s", empty.Code, empty.Body.String())
	}
	unavailable := performRead(readTestEngine(webapi.Dependencies{Runs: runs}), http.MethodGet, "/api/v1/runs/run_1/trace", nil)
	if unavailable.Code != http.StatusServiceUnavailable || decodeEnvelope(t, unavailable).Error.Code != webapi.CodeCapabilityUnavailable {
		t.Fatalf("unavailable semantics: status=%d body=%s", unavailable.Code, unavailable.Body.String())
	}

	missingRuns := &fakeRunReader{getErr: runmodel.ErrRunNotFound}
	missingTrace := &fakeTraceReader{}
	missing := performRead(readTestEngine(webapi.Dependencies{Runs: missingRuns, Trace: missingTrace}), http.MethodGet, "/api/v1/runs/run_missing/trace", nil)
	if missing.Code != http.StatusNotFound || missingTrace.traceCalls != 0 {
		t.Fatalf("missing run status=%d trace_calls=%d", missing.Code, missingTrace.traceCalls)
	}
}
