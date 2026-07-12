package handler

import (
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/WW-AI-Lab/Agent-RPA/internal/orchestrator"
	"github.com/WW-AI-Lab/Agent-RPA/internal/webapi"
	"github.com/gin-gonic/gin"
)

func scheduleReadRouter(deps webapi.Dependencies) http.Handler {
	gin.SetMode(gin.TestMode)
	engine := gin.New()
	group := engine.Group(webapi.APIPrefix)
	group.GET("/schedules", listSchedules(deps))
	group.GET("/schedules/:id", getSchedule(deps))
	group.PATCH("/schedules/:id", patchSchedule(deps, webapi.DefaultConfig()))
	return engine
}

func TestScheduleDetailETagIsAcceptedByPatch(t *testing.T) {
	next := time.Date(2026, 7, 13, 1, 0, 0, 0, time.UTC)
	fake := &fakeScheduler{items: []orchestrator.TriggerInfo{{ID: "nightly", Kind: orchestrator.TriggerCron, Enabled: true, NextFire: next}}}
	h := scheduleReadRouter(webapi.Dependencies{Scheduler: fake})

	detail := httptest.NewRecorder()
	h.ServeHTTP(detail, httptest.NewRequest(http.MethodGet, "/api/v1/schedules/nightly", nil))
	if detail.Code != http.StatusOK || detail.Header().Get("ETag") == "" {
		t.Fatalf("detail status=%d etag=%q body=%s", detail.Code, detail.Header().Get("ETag"), detail.Body.String())
	}

	rr, envelope := request(t, h, http.MethodPatch, "/api/v1/schedules/nightly", `{"enabled":false}`, detail.Header().Get("ETag"))
	if rr.Code != http.StatusOK || envelope.Error != nil || fake.setCalls != 1 || fake.setEnabled {
		t.Fatalf("patch status=%d set_calls=%d body=%s", rr.Code, fake.setCalls, rr.Body.String())
	}
}

func TestScheduleDetailConditionalAndStableFailures(t *testing.T) {
	fake := &fakeScheduler{items: []orchestrator.TriggerInfo{{ID: "nightly", Kind: orchestrator.TriggerCron, Enabled: true}}}
	h := scheduleReadRouter(webapi.Dependencies{Scheduler: fake})

	first := httptest.NewRecorder()
	h.ServeHTTP(first, httptest.NewRequest(http.MethodGet, "/api/v1/schedules/nightly", nil))
	req := httptest.NewRequest(http.MethodGet, "/api/v1/schedules/nightly", nil)
	req.Header.Set("If-None-Match", first.Header().Get("ETag"))
	notModified := httptest.NewRecorder()
	h.ServeHTTP(notModified, req)
	if notModified.Code != http.StatusNotModified || notModified.Body.Len() != 0 {
		t.Fatalf("conditional status=%d body=%q", notModified.Code, notModified.Body.String())
	}

	missing := httptest.NewRecorder()
	h.ServeHTTP(missing, httptest.NewRequest(http.MethodGet, "/api/v1/schedules/missing", nil))
	if missing.Code != http.StatusNotFound || !containsErrorCode(missing.Body.Bytes(), webapi.CodeNotFound) {
		t.Fatalf("missing status=%d body=%s", missing.Code, missing.Body.String())
	}

	collection := httptest.NewRecorder()
	h.ServeHTTP(collection, httptest.NewRequest(http.MethodGet, "/api/v1/schedules", nil))
	rr, envelope := request(t, h, http.MethodPatch, "/api/v1/schedules/nightly", `{"enabled":false}`, collection.Header().Get("ETag"))
	if rr.Code != http.StatusPreconditionFailed || envelope.Error == nil || envelope.Error.Code != webapi.CodePreconditionFailed || fake.setCalls != 0 {
		t.Fatalf("collection etag status=%d set_calls=%d body=%s", rr.Code, fake.setCalls, rr.Body.String())
	}
}

func containsErrorCode(raw []byte, code webapi.ErrorCode) bool {
	return stringContains(string(raw), `"code":"`+string(code)+`"`)
}

func stringContains(value, part string) bool {
	for i := 0; i+len(part) <= len(value); i++ {
		if value[i:i+len(part)] == part {
			return true
		}
	}
	return false
}
