package handler

import (
	"context"
	"net/http"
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
