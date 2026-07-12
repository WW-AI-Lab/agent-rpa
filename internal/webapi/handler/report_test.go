package handler

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/WW-AI-Lab/Agent-RPA/internal/webapi"
	"github.com/WW-AI-Lab/Agent-RPA/internal/webapi/reportstore"
	"github.com/gin-gonic/gin"
)

type reportStoreHandlerStub struct {
	artifact *webapi.Artifact
	err      error
	opens    int
}

func (s *reportStoreHandlerStub) Put(context.Context, webapi.ValidationReportInput) (*webapi.ValidationReportMetadata, error) {
	return nil, errors.New("unused")
}

func (s *reportStoreHandlerStub) Open(_ context.Context, _ string) (*webapi.Artifact, error) {
	s.opens++
	return s.artifact, s.err
}

func reportTestID() string {
	return "vr1.0123456789abcdef0123456789abcdef.0123456789abcdef.csv"
}

func reportTestRouter(deps webapi.Dependencies) *gin.Engine {
	gin.SetMode(gin.TestMode)
	router := gin.New()
	router.GET("/api/v1/batch-validation-reports/:report_id", ValidationReportDownloadHandler(deps))
	return router
}

func TestValidationReportDownloadAttachmentAndConditionalRead(t *testing.T) {
	body := []byte("query,_row_id\n[redacted],row-1\n")
	etag := `"a3d0b8d67d9fdb24331ad278c7e22960a9ac7fda6b716a14a3093981b8b76fca"`
	newArtifact := func() *webapi.Artifact {
		return &webapi.Artifact{Ref: reportTestID(), Name: "batch-validation-report.csv", ContentType: "text/csv; charset=utf-8", ETag: etag, Size: int64(len(body)), Body: io.NopCloser(bytes.NewReader(body))}
	}
	store := &reportStoreHandlerStub{artifact: newArtifact()}
	router := reportTestRouter(webapi.Dependencies{Reports: store})

	recorder := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/api/v1/batch-validation-reports/"+reportTestID(), nil)
	router.ServeHTTP(recorder, req)
	if recorder.Code != http.StatusOK || !bytes.Equal(recorder.Body.Bytes(), body) {
		t.Fatalf("status=%d body=%q", recorder.Code, recorder.Body.Bytes())
	}
	if got := recorder.Header().Get("Content-Disposition"); !strings.HasPrefix(got, "attachment;") || strings.Contains(got, "/") {
		t.Fatalf("unsafe disposition=%q", got)
	}
	if recorder.Header().Get("X-Content-Type-Options") != "nosniff" || recorder.Header().Get("Cache-Control") != "private, max-age=0, must-revalidate" || recorder.Header().Get("ETag") != etag {
		t.Fatalf("security headers=%v", recorder.Header())
	}

	store.artifact = newArtifact()
	recorder = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodGet, "/api/v1/batch-validation-reports/"+reportTestID(), nil)
	req.Header.Set("If-None-Match", etag)
	router.ServeHTTP(recorder, req)
	if recorder.Code != http.StatusNotModified || recorder.Body.Len() != 0 {
		t.Fatalf("conditional status=%d body=%q", recorder.Code, recorder.Body.String())
	}
}

func TestValidationReportDownloadStableErrorsAndNoPathLeak(t *testing.T) {
	cases := []struct {
		name   string
		deps   webapi.Dependencies
		path   string
		status int
		code   webapi.ErrorCode
	}{
		{name: "invalid", deps: webapi.Dependencies{Reports: &reportStoreHandlerStub{}}, path: "..%252fsecret", status: http.StatusBadRequest, code: webapi.CodeInvalidRequest},
		{name: "not found", deps: webapi.Dependencies{Reports: &reportStoreHandlerStub{err: reportstore.ErrReportNotFound}}, path: reportTestID(), status: http.StatusNotFound, code: webapi.CodeReportNotFound},
		{name: "unavailable", deps: webapi.Dependencies{}, path: reportTestID(), status: http.StatusServiceUnavailable, code: webapi.CodeReportUnavailable},
		{name: "private error", deps: webapi.Dependencies{Reports: &reportStoreHandlerStub{err: errors.New("open /private/data/web/report: permission denied")}}, path: reportTestID(), status: http.StatusServiceUnavailable, code: webapi.CodeReportUnavailable},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			router := reportTestRouter(tc.deps)
			recorder := httptest.NewRecorder()
			req := httptest.NewRequest(http.MethodGet, "/api/v1/batch-validation-reports/"+tc.path, nil)
			req.Header.Set(webapi.RequestIDHeader, "req_report_error")
			router.ServeHTTP(recorder, req)
			if recorder.Code != tc.status {
				t.Fatalf("status=%d body=%s", recorder.Code, recorder.Body.String())
			}
			var envelope webapi.Envelope
			if err := json.Unmarshal(recorder.Body.Bytes(), &envelope); err != nil {
				t.Fatal(err)
			}
			if envelope.Error == nil || envelope.Error.Code != tc.code || envelope.Meta.RequestID == "" {
				t.Fatalf("envelope=%+v", envelope)
			}
			if strings.Contains(recorder.Body.String(), "/private/") || strings.Contains(recorder.Body.String(), "permission denied") {
				t.Fatalf("response leaked host path: %s", recorder.Body.String())
			}
		})
	}
}

func TestValidationReportDownloadRejectsMaliciousIDBeforeStore(t *testing.T) {
	store := &reportStoreHandlerStub{}
	router := reportTestRouter(webapi.Dependencies{Reports: store})
	for _, path := range []string{"vr1.short.deadbeef.csv", "%252e%252e", "vr1.0123456789abcdef0123456789abcdef.0123456789abcdef.json"} {
		recorder := httptest.NewRecorder()
		router.ServeHTTP(recorder, httptest.NewRequest(http.MethodGet, "/api/v1/batch-validation-reports/"+path, nil))
		if recorder.Code != http.StatusBadRequest {
			t.Fatalf("path=%q status=%d body=%s", path, recorder.Code, recorder.Body.String())
		}
	}
	if store.opens != 0 {
		t.Fatalf("malicious IDs reached store %d times", store.opens)
	}
}
