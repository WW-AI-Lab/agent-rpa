package daemon

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestServerOptionalHandlerMount(t *testing.T) {
	h := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/v1/system" {
			t.Fatalf("path = %q", r.URL.Path)
		}
		w.WriteHeader(http.StatusNoContent)
	})
	s := NewServer("127.0.0.1:0", StatusInfo{}, nil, nil, WithHandler("/api/v1/", h))
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/api/v1/system", nil)
	s.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusNoContent {
		t.Fatalf("status = %d", rec.Code)
	}
}

func TestServerWithoutOptionalHandlerPreservesStatusRoutes(t *testing.T) {
	s := NewServer("127.0.0.1:0", StatusInfo{}, nil, nil)
	s.SetPhase(PhaseReady)
	for path, want := range map[string]int{
		"/api/v1/system": http.StatusNotFound,
		"/healthz":       http.StatusOK,
		"/statusz":       http.StatusOK,
	} {
		rec := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodGet, path, nil)
		s.Handler().ServeHTTP(rec, req)
		if rec.Code != want {
			t.Errorf("GET %s status = %d, want %d", path, rec.Code, want)
		}
	}
}
