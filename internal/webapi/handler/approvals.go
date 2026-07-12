package handler

import (
	"errors"
	"net/http"
	"time"

	"github.com/WW-AI-Lab/Agent-RPA/internal/orchestrator"
	"github.com/WW-AI-Lab/Agent-RPA/internal/runmodel"
	"github.com/WW-AI-Lab/Agent-RPA/internal/webapi"
	"github.com/gin-gonic/gin"
)

type approvalView struct {
	EscalationID string                  `json:"escalation_id"`
	RunID        string                  `json:"run_id"`
	Kind         runmodel.EscalationKind `json:"kind"`
	Reason       string                  `json:"reason"`
	CreatedAt    time.Time               `json:"created_at"`
	Disposition  runmodel.Disposition    `json:"disposition"`
}

var approvalCursorFilter = struct {
	Disposition string `json:"disposition"`
}{Disposition: string(runmodel.DispositionPending)}

func listApprovals(deps webapi.Dependencies) gin.HandlerFunc {
	return func(c *gin.Context) {
		if deps.Approvals == nil {
			writeFailure(c, deps, http.StatusServiceUnavailable, webapi.CodeCapabilityUnavailable, "approval data source unavailable", nil)
			return
		}
		if !queryOnly(c, "limit", "cursor") {
			writeFailure(c, deps, http.StatusBadRequest, webapi.CodeInvalidRequest, "invalid approval query", map[string]any{"field": "query"})
			return
		}
		limit, err := webapi.NormalizeLimit(c.Query("limit"))
		if err != nil {
			writeFailure(c, deps, http.StatusBadRequest, webapi.CodeInvalidCursor, "invalid pagination limit", map[string]any{"field": "limit"})
			return
		}
		var anchor webapi.Cursor
		if raw := c.Query("cursor"); raw != "" {
			anchor, err = webapi.DecodeCursor(raw, approvalCursorFilter)
			if err != nil {
				writeFailure(c, deps, http.StatusBadRequest, webapi.CodeInvalidCursor, "invalid cursor", nil)
				return
			}
		}

		pageFilter := runmodel.EscalationPageFilter{
			EscalationFilter: runmodel.EscalationFilter{Disposition: runmodel.DispositionPending},
			Limit:            limit, Descending: true,
		}
		if !anchor.At.IsZero() {
			pageFilter.AfterAt, pageFilter.AfterID = anchor.At, anchor.ID
		}
		page, err := deps.Approvals.ListEscalationsPage(c.Request.Context(), pageFilter)
		if err != nil {
			writeDomainFailure(c, deps, err)
			return
		}
		views := make([]approvalView, 0, len(page.Items))
		for _, item := range page.Items {
			if item == nil {
				continue
			}
			views = append(views, newApprovalView(item))
		}
		next := ""
		if page.HasMore && len(views) > 0 {
			last := views[len(views)-1]
			next, err = webapi.EncodeCursor(webapi.Cursor{At: last.CreatedAt, ID: last.EscalationID}, approvalCursorFilter)
			if err != nil {
				writeDomainFailure(c, deps, err)
				return
			}
		}
		etag, err := webapi.ETag(struct {
			Items []approvalView `json:"items"`
			Next  string         `json:"next"`
		}{views, next})
		if err != nil {
			writeDomainFailure(c, deps, err)
			return
		}
		if etagRead(c, etag) {
			return
		}
		writeSuccess(c, deps, http.StatusOK, views, next)
	}
}

func decideRun(deps webapi.Dependencies, cfg webapi.Config) gin.HandlerFunc {
	return func(c *gin.Context) {
		if deps.RunCommands == nil {
			writeFailure(c, deps, http.StatusServiceUnavailable, webapi.CodeCapabilityUnavailable, "run command capability unavailable", nil)
			return
		}
		if !queryOnly(c) {
			writeFailure(c, deps, http.StatusBadRequest, webapi.CodeInvalidRequest, "invalid run decision", map[string]any{"field": "query"})
			return
		}
		runID := c.Param("run_id")
		if !webapi.ValidIdentifier(runID) {
			writeFailure(c, deps, http.StatusBadRequest, webapi.CodeInvalidRequest, "invalid run decision", map[string]any{"field": "run_id"})
			return
		}
		var req webapi.DecisionRequest
		if err := webapi.DecodeStrictJSON(c.Writer, c.Request, cfg.JSONBodyLimit, &req); err != nil {
			writeDecodeFailure(c, deps, err)
			return
		}
		if req.Decision != "approve" && req.Decision != "reject" {
			writeFailure(c, deps, http.StatusBadRequest, webapi.CodeInvalidRequest, "invalid run decision", map[string]any{"field": "decision"})
			return
		}

		if deps.Runs != nil {
			current, err := deps.Runs.GetRun(c.Request.Context(), runID)
			if err != nil {
				writeDomainFailure(c, deps, err)
				return
			}
			if current.Status != runmodel.StatusNeedsHuman {
				writeFailure(c, deps, http.StatusConflict, webapi.CodeConflict, "run is not pending approval", map[string]any{"current_status": current.Status})
				return
			}
		}

		var (
			run *runmodel.Run
			err error
		)
		if req.Decision == "approve" {
			run, err = deps.RunCommands.Approve(c.Request.Context(), runID)
		} else {
			run, err = deps.RunCommands.Reject(c.Request.Context(), runID)
		}
		if err != nil {
			if errors.Is(err, orchestrator.ErrRunNotPaused) {
				details := map[string]any{}
				if deps.Runs != nil {
					if current, readErr := deps.Runs.GetRun(c.Request.Context(), runID); readErr == nil {
						details["current_status"] = current.Status
					}
				}
				writeFailure(c, deps, http.StatusConflict, webapi.CodeConflict, "run is not pending approval", details)
				return
			}
			writeDomainFailure(c, deps, err)
			return
		}
		if run == nil {
			writeFailure(c, deps, http.StatusInternalServerError, webapi.CodeInternal, "internal error", nil)
			return
		}
		writeSuccess(c, deps, http.StatusOK, newRunCommandView(run), "")
	}
}

func newApprovalView(item *runmodel.Escalation) approvalView {
	return approvalView{
		EscalationID: item.ID,
		RunID:        item.RunID,
		Kind:         item.Kind,
		Reason:       item.Reason,
		CreatedAt:    item.At,
		Disposition:  item.Disposition,
	}
}

func queryOnly(c *gin.Context, allowed ...string) bool {
	allow := make(map[string]struct{}, len(allowed))
	for _, key := range allowed {
		allow[key] = struct{}{}
	}
	for key, values := range c.Request.URL.Query() {
		if _, ok := allow[key]; !ok || len(values) != 1 {
			return false
		}
	}
	return true
}

func etagRead(c *gin.Context, etag string) bool {
	c.Header("ETag", etag)
	if c.GetHeader("If-None-Match") == etag {
		c.Status(http.StatusNotModified)
		return true
	}
	return false
}
