package webapi

import (
	"bytes"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
)

func TestCursorRoundTripAndFilterBinding(t *testing.T) {
	filter := struct{ Status string }{Status: "running"}
	want := Cursor{At: time.Date(2026, 7, 12, 1, 2, 3, 4, time.UTC), ID: "run_1"}
	raw, err := EncodeCursor(want, filter)
	if err != nil {
		t.Fatal(err)
	}
	got, err := DecodeCursor(raw, filter)
	if err != nil || !got.At.Equal(want.At) || got.ID != want.ID {
		t.Fatalf("DecodeCursor = %#v, %v", got, err)
	}
	if _, err := DecodeCursor(raw, struct{ Status string }{Status: "failed"}); !errors.Is(err, ErrInvalidCursor) {
		t.Fatalf("filter mismatch err = %v", err)
	}
}

func TestETagDeterministic(t *testing.T) {
	a, err := ETag(map[string]any{"status": "ok", "count": 1})
	if err != nil {
		t.Fatal(err)
	}
	b, _ := ETag(map[string]any{"count": 1, "status": "ok"})
	if a != b || !strings.HasPrefix(a, `"`) {
		t.Fatalf("etag mismatch: %q %q", a, b)
	}
}

func TestDecodeStrictJSONRejectsUnknownDuplicateTrailingAndOversize(t *testing.T) {
	type payload struct {
		Name string `json:"name"`
	}
	for name, body := range map[string]string{
		"unknown":   `{"name":"ok","extra":true}`,
		"duplicate": `{"name":"a","name":"b"}`,
		"trailing":  `{"name":"ok"}{}`,
	} {
		t.Run(name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodPost, "/", bytes.NewBufferString(body))
			req.Header.Set("Content-Type", "application/json")
			rec := httptest.NewRecorder()
			if err := DecodeStrictJSON(rec, req, 1024, &payload{}); err == nil {
				t.Fatal("expected error")
			}
		})
	}
	req := httptest.NewRequest(http.MethodPost, "/", bytes.NewBufferString(`{"name":"too long"}`))
	req.Header.Set("Content-Type", "application/json")
	if err := DecodeStrictJSON(httptest.NewRecorder(), req, 5, &payload{}); err == nil {
		t.Fatal("expected max bytes error")
	}
}

func TestNewRouterNeverStartsListener(t *testing.T) {
	called := false
	h := NewRouter(func(g *gin.RouterGroup) {
		g.GET("/system", func(c *gin.Context) {
			called = true
			c.Status(http.StatusNoContent)
		})
	})
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/api/v1/system", nil)
	req.RemoteAddr = "127.0.0.1:43123"
	req.Host = "127.0.0.1:7420"
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusNoContent || !called {
		t.Fatalf("status=%d called=%v", rec.Code, called)
	}
}
