package handler

import (
	"net/http"
	"sort"
	"time"

	"github.com/WW-AI-Lab/Agent-RPA/internal/orchestrator"
	"github.com/WW-AI-Lab/Agent-RPA/internal/webapi"
	"github.com/gin-gonic/gin"
)

type scheduleView struct {
	ID       string                   `json:"id"`
	Kind     orchestrator.TriggerKind `json:"kind"`
	Enabled  bool                     `json:"enabled"`
	NextFire time.Time                `json:"next_fire,omitempty"`
}

func listSchedules(deps webapi.Dependencies) gin.HandlerFunc {
	return func(c *gin.Context) {
		if deps.Scheduler == nil {
			writeFailure(c, deps, http.StatusServiceUnavailable, webapi.CodeCapabilityUnavailable, "scheduler capability unavailable", nil)
			return
		}
		if !queryOnly(c) {
			writeFailure(c, deps, http.StatusBadRequest, webapi.CodeInvalidRequest, "invalid schedule query", map[string]any{"field": "query"})
			return
		}
		views := scheduleViews(deps.Scheduler.List())
		etag, err := webapi.ETag(views)
		if err != nil {
			writeDomainFailure(c, deps, err)
			return
		}
		if etagRead(c, etag) {
			return
		}
		writeSuccess(c, deps, http.StatusOK, views, "")
	}
}

// getSchedule 返回单个 Schedule 的 canonical 表示及其资源级 ETag。
// route 由 composition owner 统一注册，避免本切片并发修改共享路由表。
func getSchedule(deps webapi.Dependencies) gin.HandlerFunc {
	return func(c *gin.Context) {
		if deps.Scheduler == nil {
			writeFailure(c, deps, http.StatusServiceUnavailable, webapi.CodeCapabilityUnavailable, "scheduler capability unavailable", nil)
			return
		}
		if !queryOnly(c) {
			writeFailure(c, deps, http.StatusBadRequest, webapi.CodeInvalidRequest, "invalid schedule", map[string]any{"field": "query"})
			return
		}
		id := c.Param("id")
		if !webapi.ValidIdentifier(id) {
			writeFailure(c, deps, http.StatusBadRequest, webapi.CodeInvalidRequest, "invalid schedule", map[string]any{"field": "id"})
			return
		}

		_, view, etag, ok, err := canonicalSchedule(deps.Scheduler, id)
		if err != nil {
			writeDomainFailure(c, deps, err)
			return
		}
		if !ok {
			writeFailure(c, deps, http.StatusNotFound, webapi.CodeNotFound, "schedule not found", nil)
			return
		}
		if etagRead(c, etag) {
			return
		}
		writeSuccess(c, deps, http.StatusOK, view, "")
	}
}

func patchSchedule(deps webapi.Dependencies, cfg webapi.Config) gin.HandlerFunc {
	return func(c *gin.Context) {
		if deps.Scheduler == nil {
			writeFailure(c, deps, http.StatusServiceUnavailable, webapi.CodeCapabilityUnavailable, "scheduler capability unavailable", nil)
			return
		}
		if !queryOnly(c) {
			writeFailure(c, deps, http.StatusBadRequest, webapi.CodeInvalidRequest, "invalid schedule", map[string]any{"field": "query"})
			return
		}
		id := c.Param("id")
		if !webapi.ValidIdentifier(id) {
			writeFailure(c, deps, http.StatusBadRequest, webapi.CodeInvalidRequest, "invalid schedule", map[string]any{"field": "id"})
			return
		}
		var req webapi.SchedulePatchRequest
		if err := webapi.DecodeStrictJSON(c.Writer, c.Request, cfg.JSONBodyLimit, &req); err != nil {
			writeDecodeFailure(c, deps, err)
			return
		}
		if req.Enabled == nil {
			writeFailure(c, deps, http.StatusBadRequest, webapi.CodeInvalidRequest, "invalid schedule patch", map[string]any{"field": "enabled"})
			return
		}

		_, _, currentETag, ok, err := canonicalSchedule(deps.Scheduler, id)
		if err != nil {
			writeDomainFailure(c, deps, err)
			return
		}
		if !ok {
			writeFailure(c, deps, http.StatusNotFound, webapi.CodeNotFound, "schedule not found", nil)
			return
		}
		if !ifMatch(c.GetHeader("If-Match"), currentETag) {
			writeFailure(c, deps, http.StatusPreconditionFailed, webapi.CodePreconditionFailed, "schedule changed", nil)
			return
		}
		if err := deps.Scheduler.SetEnabled(id, *req.Enabled); err != nil {
			writeDomainFailure(c, deps, err)
			return
		}
		_, view, etag, ok, err := canonicalSchedule(deps.Scheduler, id)
		if err != nil {
			writeDomainFailure(c, deps, err)
			return
		}
		if !ok {
			writeFailure(c, deps, http.StatusNotFound, webapi.CodeNotFound, "schedule not found", nil)
			return
		}
		c.Header("ETag", etag)
		writeSuccess(c, deps, http.StatusOK, view, "")
	}
}

func fireSchedule(deps webapi.Dependencies) gin.HandlerFunc {
	return func(c *gin.Context) {
		if deps.Scheduler == nil {
			writeFailure(c, deps, http.StatusServiceUnavailable, webapi.CodeCapabilityUnavailable, "scheduler capability unavailable", nil)
			return
		}
		if !queryOnly(c) {
			writeFailure(c, deps, http.StatusBadRequest, webapi.CodeInvalidRequest, "invalid schedule", map[string]any{"field": "query"})
			return
		}
		id := c.Param("id")
		if !webapi.ValidIdentifier(id) {
			writeFailure(c, deps, http.StatusBadRequest, webapi.CodeInvalidRequest, "invalid schedule", map[string]any{"field": "id"})
			return
		}
		if c.Request.ContentLength > 0 {
			writeFailure(c, deps, http.StatusBadRequest, webapi.CodeInvalidRequest, "schedule fire does not accept a body", nil)
			return
		}
		run, err := deps.Scheduler.Fire(c.Request.Context(), id)
		if err != nil {
			writeDomainFailure(c, deps, err)
			return
		}
		if run == nil {
			writeFailure(c, deps, http.StatusInternalServerError, webapi.CodeInternal, "internal error", nil)
			return
		}
		writeSuccess(c, deps, http.StatusCreated, newRunCommandView(run), "")
	}
}

func scheduleViews(items []orchestrator.TriggerInfo) []scheduleView {
	sort.Slice(items, func(i, j int) bool { return items[i].ID < items[j].ID })
	views := make([]scheduleView, 0, len(items))
	for _, item := range items {
		views = append(views, newScheduleView(item))
	}
	return views
}

func newScheduleView(item orchestrator.TriggerInfo) scheduleView {
	return scheduleView{ID: item.ID, Kind: item.Kind, Enabled: item.Enabled, NextFire: item.NextFire}
}

func canonicalSchedule(scheduler webapi.SchedulerFacade, id string) (orchestrator.TriggerInfo, scheduleView, string, bool, error) {
	item, ok := findSchedule(scheduler.List(), id)
	if !ok {
		return orchestrator.TriggerInfo{}, scheduleView{}, "", false, nil
	}
	view := newScheduleView(item)
	etag, err := webapi.ETag(view)
	if err != nil {
		return orchestrator.TriggerInfo{}, scheduleView{}, "", false, err
	}
	return item, view, etag, true, nil
}

func findSchedule(items []orchestrator.TriggerInfo, id string) (orchestrator.TriggerInfo, bool) {
	for _, item := range items {
		if item.ID == id {
			return item, true
		}
	}
	return orchestrator.TriggerInfo{}, false
}
