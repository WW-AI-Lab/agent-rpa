package webapi

import (
	"bytes"
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
)

const testAuthority = "127.0.0.1:7420"

type maskingRedactor struct{}

func (maskingRedactor) Redact(value string) string {
	return strings.ReplaceAll(value, "topsecret", "%vault:test%")
}
func (maskingRedactor) RedactValue(value any) any { return value }

func secureRequest(method, target string, body *bytes.Reader) *http.Request {
	var req *http.Request
	if body == nil {
		req = httptest.NewRequest(method, target, nil)
	} else {
		req = httptest.NewRequest(method, target, body)
	}
	req.RemoteAddr = "127.0.0.1:43123"
	req.Host = testAuthority
	return req
}

func testRouter(t *testing.T, now func() time.Time, logger *slog.Logger, register func(*gin.RouterGroup)) http.Handler {
	t.Helper()
	cfg := DefaultConfig()
	cfg.Authority = testAuthority
	cfg.JSONBodyLimit = 256
	cfg.UploadLimit = 1024
	cfg.CSRFTokenTTL = time.Minute
	return NewRouterWithOptions(register, RouterOptions{Config: cfg, Logger: logger, Redactor: maskingRedactor{}, Now: now})
}

func decodeEnvelope(t *testing.T, rec *httptest.ResponseRecorder) Envelope {
	t.Helper()
	var envelope Envelope
	if err := json.Unmarshal(rec.Body.Bytes(), &envelope); err != nil {
		t.Fatalf("decode envelope: %v; body=%s", err, rec.Body.String())
	}
	return envelope
}

func TestSecurityGateRejectsBeforeHandler(t *testing.T) {
	now := func() time.Time { return time.Unix(100, 0) }
	called := 0
	h := testRouter(t, now, nil, func(group *gin.RouterGroup) {
		group.GET("/probe", func(c *gin.Context) {
			called++
			WriteData(c, http.StatusOK, map[string]any{"ok": true}, Meta{}, maskingRedactor{})
		})
	})

	tests := []struct {
		name   string
		mutate func(*http.Request)
	}{
		{name: "remote", mutate: func(r *http.Request) { r.RemoteAddr = "203.0.113.8:9000" }},
		{name: "malicious host", mutate: func(r *http.Request) { r.Host = "evil.example:7420" }},
		{name: "wrong port", mutate: func(r *http.Request) { r.Host = "127.0.0.1:9999" }},
		{name: "cross origin", mutate: func(r *http.Request) { r.Header.Set("Origin", "http://evil.example:7420") }},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			req := secureRequest(http.MethodGet, "/api/v1/probe?token=topsecret", nil)
			tc.mutate(req)
			rec := httptest.NewRecorder()
			h.ServeHTTP(rec, req)
			if rec.Code != http.StatusForbidden || called != 0 {
				t.Fatalf("status=%d called=%d body=%s", rec.Code, called, rec.Body.String())
			}
			assertSecureEnvelope(t, rec, CodeForbidden)
		})
	}

	req := secureRequest(http.MethodOptions, "/api/v1/probe", nil)
	req.Header.Set("Origin", "http://"+testAuthority)
	req.Header.Set("Access-Control-Request-Method", http.MethodGet)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden || rec.Header().Get("Access-Control-Allow-Origin") != "" || called != 0 {
		t.Fatalf("preflight status=%d ACAO=%q called=%d", rec.Code, rec.Header().Get("Access-Control-Allow-Origin"), called)
	}
}

func TestCSRFBootstrapAndMutationMatrix(t *testing.T) {
	clock := time.Unix(100, 0)
	now := func() time.Time { return clock }
	called := 0
	h := testRouter(t, now, nil, func(group *gin.RouterGroup) {
		group.POST("/mutate", func(c *gin.Context) {
			called++
			c.JSON(http.StatusOK, Envelope{Data: map[string]any{"value": "topsecret"}, Meta: Meta{RequestID: c.GetHeader(RequestIDHeader)}})
		})
	})

	bootstrap := secureRequest(http.MethodGet, "/api/v1/csrf", nil)
	bootstrapRec := httptest.NewRecorder()
	h.ServeHTTP(bootstrapRec, bootstrap)
	if bootstrapRec.Code != http.StatusOK {
		t.Fatalf("bootstrap status=%d body=%s", bootstrapRec.Code, bootstrapRec.Body.String())
	}
	envelope := decodeEnvelope(t, bootstrapRec)
	payload, ok := envelope.Data.(map[string]any)
	if !ok || payload["csrf_token"] == "" || payload["csrf_token"] == "[REDACTED]" {
		t.Fatalf("csrf payload=%#v", envelope.Data)
	}
	token := payload["csrf_token"].(string)
	cookies := bootstrapRec.Result().Cookies()
	if len(cookies) != 1 || !cookies[0].HttpOnly || cookies[0].SameSite != http.SameSiteStrictMode {
		t.Fatalf("cookies=%#v", cookies)
	}

	mutation := func(origin, suppliedToken string, cookie *http.Cookie) *httptest.ResponseRecorder {
		req := secureRequest(http.MethodPost, "/api/v1/mutate", bytes.NewReader([]byte(`{}`)))
		req.Header.Set("Content-Type", "application/json")
		if origin != "" {
			req.Header.Set("Origin", origin)
		}
		if suppliedToken != "" {
			req.Header.Set(csrfHeader, suppliedToken)
		}
		if cookie != nil {
			req.AddCookie(cookie)
		}
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		return rec
	}

	for name, rec := range map[string]*httptest.ResponseRecorder{
		"missing origin": mutation("", token, cookies[0]),
		"missing token":  mutation("http://"+testAuthority, "", cookies[0]),
		"wrong token":    mutation("http://"+testAuthority, "wrong", cookies[0]),
		"missing cookie": mutation("http://"+testAuthority, token, nil),
	} {
		t.Run(name, func(t *testing.T) {
			if rec.Code != http.StatusForbidden {
				t.Fatalf("status=%d body=%s", rec.Code, rec.Body.String())
			}
		})
	}
	if called != 0 {
		t.Fatalf("rejected mutation reached handler %d times", called)
	}

	valid := mutation("http://"+testAuthority, token, cookies[0])
	if valid.Code != http.StatusOK || called != 1 || strings.Contains(valid.Body.String(), "topsecret") || !strings.Contains(valid.Body.String(), "%vault:test%") {
		t.Fatalf("valid status=%d called=%d body=%s", valid.Code, called, valid.Body.String())
	}
	clock = clock.Add(2 * time.Minute)
	expired := mutation("http://"+testAuthority, token, cookies[0])
	if expired.Code != http.StatusForbidden || called != 1 {
		t.Fatalf("expired status=%d called=%d", expired.Code, called)
	}
}

func TestStrictJSONAndBodyLimitRejectBeforeDomainCall(t *testing.T) {
	now := func() time.Time { return time.Unix(100, 0) }
	called := 0
	h := testRouter(t, now, nil, func(group *gin.RouterGroup) {
		group.POST("/decode", func(c *gin.Context) {
			var value struct {
				Name string `json:"name"`
			}
			if err := DecodeStrictJSON(c.Writer, c.Request, 256, &value); err != nil {
				WriteAPIError(c, err, maskingRedactor{})
				return
			}
			called++
			WriteData(c, http.StatusOK, value, Meta{}, maskingRedactor{})
		})
	})
	cookie, token := bootstrapCSRF(t, h)

	for name, body := range map[string]string{
		"unknown":            `{"name":"ok","extra":true}`,
		"duplicate":          `{"name":"a","name":"b"}`,
		"semantic duplicate": `{"name":"a","Name":"b"}`,
		"trailing":           `{"name":"ok"}{}`,
		"type":               `{"name":42}`,
		"oversize":           `{"name":"` + strings.Repeat("x", 300) + `"}`,
	} {
		t.Run(name, func(t *testing.T) {
			req := secureRequest(http.MethodPost, "/api/v1/decode", bytes.NewReader([]byte(body)))
			req.Header.Set("Content-Type", "application/json")
			req.Header.Set("Origin", "http://"+testAuthority)
			req.Header.Set(csrfHeader, token)
			req.AddCookie(cookie)
			rec := httptest.NewRecorder()
			h.ServeHTTP(rec, req)
			want := http.StatusBadRequest
			if name == "oversize" {
				want = http.StatusRequestEntityTooLarge
			}
			if rec.Code != want || called != 0 {
				t.Fatalf("status=%d want=%d called=%d body=%s", rec.Code, want, called, rec.Body.String())
			}
		})
	}
}

func TestRecoveryErrorRedactionHeadersAndAccessLog(t *testing.T) {
	var logs bytes.Buffer
	logger := slog.New(slog.NewJSONHandler(&logs, nil))
	now := func() time.Time { return time.Unix(100, 0) }
	h := testRouter(t, now, logger, func(group *gin.RouterGroup) {
		group.GET("/panic", func(*gin.Context) { panic("SQL postgres://user:topsecret@db /Users/example/private") })
	})
	req := secureRequest(http.MethodGet, "/api/v1/panic?password=topsecret", nil)
	req.Header.Set("Authorization", "Bearer topsecret")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("status=%d body=%s", rec.Code, rec.Body.String())
	}
	assertSecureEnvelope(t, rec, CodeInternal)
	for _, header := range []string{"Content-Security-Policy", "X-Frame-Options", "Referrer-Policy", "X-Content-Type-Options"} {
		if rec.Header().Get(header) == "" {
			t.Errorf("missing security header %s", header)
		}
	}
	combined := rec.Body.String() + logs.String()
	for _, forbidden := range []string{"topsecret", "postgres://", "/Users/example", "password="} {
		if strings.Contains(combined, forbidden) {
			t.Errorf("sensitive value %q leaked in %s", forbidden, combined)
		}
	}
	for _, allowedField := range []string{"method", "route", "status", "duration_ms", "request_id"} {
		if !strings.Contains(logs.String(), allowedField) {
			t.Errorf("access log missing %q: %s", allowedField, logs.String())
		}
	}
}

func bootstrapCSRF(t *testing.T, h http.Handler) (*http.Cookie, string) {
	t.Helper()
	req := secureRequest(http.MethodGet, "/api/v1/csrf", nil)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	envelope := decodeEnvelope(t, rec)
	token := envelope.Data.(map[string]any)["csrf_token"].(string)
	return rec.Result().Cookies()[0], token
}

func assertSecureEnvelope(t *testing.T, rec *httptest.ResponseRecorder, code ErrorCode) {
	t.Helper()
	envelope := decodeEnvelope(t, rec)
	if envelope.Error == nil || envelope.Error.Code != code || envelope.Meta.RequestID == "" || envelope.Meta.RequestID != rec.Header().Get(RequestIDHeader) {
		t.Fatalf("envelope=%#v request-id=%q", envelope, rec.Header().Get(RequestIDHeader))
	}
	if rec.Header().Get("Access-Control-Allow-Origin") != "" {
		t.Fatalf("unexpected CORS header")
	}
}
