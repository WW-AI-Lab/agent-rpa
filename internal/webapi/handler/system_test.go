package handler

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/WW-AI-Lab/Agent-RPA/internal/webapi"
)

type fakeSystemReader struct {
	snapshot webapi.SystemSnapshot
	calls    int
}

func (f *fakeSystemReader) Snapshot(context.Context) (webapi.SystemSnapshot, error) {
	f.calls++
	return f.snapshot, nil
}

func TestSystemETagReturnsBodyless304(t *testing.T) {
	reader := &fakeSystemReader{snapshot: webapi.SystemSnapshot{
		APIVersion: "v1", ManagementAPIReady: true,
		Version: "v1", StartedAt: time.Date(2026, 7, 12, 0, 0, 0, 0, time.UTC), Ready: true,
		Components:   map[string]string{"orchestrator": "running"},
		DataSources:  map[string]webapi.CapabilityStatus{"observability": {Status: webapi.AvailabilityAvailable}},
		Capabilities: map[string]webapi.CapabilityStatus{"batch": {Status: webapi.AvailabilityUnavailable, Reason: "NOT_ASSEMBLED"}},
	}}
	engine := readTestEngine(webapi.Dependencies{System: reader})
	first := performRead(engine, http.MethodGet, "/api/v1/system", map[string]string{webapi.RequestIDHeader: "req-1"})
	if first.Code != http.StatusOK || first.Header().Get("ETag") == "" {
		t.Fatalf("status=%d etag=%q body=%s", first.Code, first.Header().Get("ETag"), first.Body.String())
	}
	second := performRead(engine, http.MethodGet, "/api/v1/system", map[string]string{"If-None-Match": first.Header().Get("ETag")})
	if second.Code != http.StatusNotModified || second.Body.Len() != 0 {
		t.Fatalf("304 status=%d body=%q", second.Code, second.Body.String())
	}
}

func TestSystemContractProjectsVersionReadinessAndOptionalCapabilities(t *testing.T) {
	for _, configured := range []bool{false, true} {
		t.Run(map[bool]string{false: "unconfigured", true: "configured"}[configured], func(t *testing.T) {
			reader := &fakeSystemReader{snapshot: webapi.SystemSnapshot{
				APIVersion: "v1", ManagementAPIReady: true, Version: "1.2.3", Ready: true,
				Components: map[string]string{"orchestrator": "running"},
				DataSources: map[string]webapi.CapabilityStatus{
					"run_model": {Status: webapi.AvailabilityAvailable},
					"registry":  {Status: webapi.AvailabilityUnavailable, Reason: "NOT_ASSEMBLED"},
				},
				Capabilities: map[string]webapi.CapabilityStatus{
					"mcp": {Status: webapi.AvailabilityUnavailable, Reason: "DISABLED"},
				},
				Cognition: webapi.CognitionStatus{Configured: configured},
			}}
			recorder := performRead(readTestEngine(webapi.Dependencies{System: reader}), http.MethodGet, "/api/v1/system", nil)
			if recorder.Code != http.StatusOK || reader.calls != 1 {
				t.Fatalf("status=%d calls=%d body=%s", recorder.Code, reader.calls, recorder.Body.String())
			}
			var body struct {
				Data webapi.SystemSnapshot `json:"data"`
			}
			if err := json.Unmarshal(recorder.Body.Bytes(), &body); err != nil {
				t.Fatal(err)
			}
			if body.Data.APIVersion != "v1" || !body.Data.ManagementAPIReady || body.Data.Cognition.Configured != configured ||
				body.Data.Capabilities["mcp"].Reason != "DISABLED" || body.Data.DataSources["registry"].Status != webapi.AvailabilityUnavailable {
				t.Fatalf("contract drift: %s", recorder.Body.String())
			}
			lower := strings.ToLower(recorder.Body.String())
			for _, forbidden := range []string{"api_key", "llm_key", "endpoint", "model_name", "authorization", "bearer "} {
				if strings.Contains(lower, forbidden) {
					t.Fatalf("system response leaked config field %q: %s", forbidden, recorder.Body.String())
				}
			}
		})
	}
}

func TestSystemResponseUsesUnifiedRedactorForStatusText(t *testing.T) {
	reader := &fakeSystemReader{snapshot: webapi.SystemSnapshot{
		APIVersion: "v1", Components: map[string]string{"cognition": "secret"},
	}}
	recorder := performRead(readTestEngine(webapi.Dependencies{System: reader, Redactor: maskingRedactor{secret: "secret"}}), http.MethodGet, "/api/v1/system", nil)
	if recorder.Code != http.StatusOK || strings.Contains(recorder.Body.String(), "secret") || !strings.Contains(recorder.Body.String(), `"cognition":"***"`) {
		t.Fatalf("redaction status=%d body=%s", recorder.Code, recorder.Body.String())
	}
}
