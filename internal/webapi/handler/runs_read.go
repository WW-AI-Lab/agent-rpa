package handler

import (
	"errors"
	"net/http"
	"time"

	"github.com/WW-AI-Lab/Agent-RPA/internal/runmodel"
	"github.com/WW-AI-Lab/Agent-RPA/internal/webapi"
	"github.com/gin-gonic/gin"
)

type runSummaryDTO struct {
	RunID        string          `json:"run_id"`
	Mode         runmodel.Mode   `json:"mode"`
	SkillRef     string          `json:"skill_ref"`
	Tier         string          `json:"tier,omitempty"`
	Status       runmodel.Status `json:"status"`
	RunTokenCost int64           `json:"run_token_cost"`
	CreatedAt    time.Time       `json:"created_at"`
	UpdatedAt    time.Time       `json:"updated_at"`
}

type runListDTO struct {
	Items []runSummaryDTO `json:"items"`
}

type transitionDTO struct {
	From   runmodel.Status `json:"from"`
	To     runmodel.Status `json:"to"`
	Reason string          `json:"reason"`
	At     time.Time       `json:"at"`
}

type checkpointSummaryDTO struct {
	NodeID     string    `json:"node_id"`
	BudgetUsed int64     `json:"budget_used"`
	At         time.Time `json:"at"`
}

type healEventDTO struct {
	ID             string               `json:"heal_event_id"`
	Step           string               `json:"step"`
	Level          runmodel.HealLevel   `json:"level"`
	Outcome        runmodel.HealOutcome `json:"outcome"`
	HealTokenCost  int64                `json:"heal_token_cost"`
	At             time.Time            `json:"at"`
	SkillChangeRef string               `json:"skill_change_ref,omitempty"`
}

type escalationDTO struct {
	ID          string                  `json:"escalation_id"`
	Kind        runmodel.EscalationKind `json:"kind"`
	Reason      string                  `json:"reason"`
	At          time.Time               `json:"at"`
	Disposition runmodel.Disposition    `json:"disposition"`
	DisposedAt  *time.Time              `json:"disposed_at,omitempty"`
}

type runDetailDTO struct {
	Run                runSummaryDTO         `json:"run"`
	ArtifactRefs       []string              `json:"artifact_refs"`
	Transitions        []transitionDTO       `json:"transitions"`
	Checkpoint         *checkpointSummaryDTO `json:"checkpoint,omitempty"`
	HealEvents         []healEventDTO        `json:"heal_events"`
	Escalations        []escalationDTO       `json:"escalations"`
	TotalHealTokenCost int64                 `json:"total_heal_token_cost"`
}

type runCursorFilter struct {
	Status   string `json:"status,omitempty"`
	Mode     string `json:"mode,omitempty"`
	SkillRef string `json:"skill_ref,omitempty"`
	Since    string `json:"since,omitempty"`
	Until    string `json:"until,omitempty"`
	Limit    int    `json:"limit"`
}

func registerRunReadRoutes(group *gin.RouterGroup, deps webapi.Dependencies) {
	group.GET("/runs", runListHandler(deps))
	group.GET("/runs/:run_id", runDetailHandler(deps))
}

func runListHandler(deps webapi.Dependencies) gin.HandlerFunc {
	return func(c *gin.Context) {
		if deps.Runs == nil {
			writeReadError(c, http.StatusServiceUnavailable, webapi.CodeCapabilityUnavailable, "run data source unavailable")
			return
		}
		query, fingerprint, err := parseRunListQuery(c)
		if err != nil {
			code := webapi.CodeInvalidRequest
			if errors.Is(err, webapi.ErrInvalidCursor) {
				code = webapi.CodeInvalidCursor
			}
			writeReadError(c, http.StatusBadRequest, code, string(code))
			return
		}

		pageFilter := runmodel.RunPageFilter{
			RunFilter: runmodel.RunFilter{
				SkillRef: query.SkillRef, Status: runmodel.Status(query.Status), Mode: runmodel.Mode(query.Mode),
				Since: query.Since, Until: query.Until,
			},
			Limit: query.Limit,
		}
		if query.Cursor != "" {
			cursor, err := webapi.DecodeCursor(query.Cursor, fingerprint)
			if err != nil {
				writeReadError(c, http.StatusBadRequest, webapi.CodeInvalidCursor, "invalid cursor")
				return
			}
			pageFilter.AfterCreatedAt = cursor.At
			pageFilter.AfterRunID = cursor.ID
		}
		page, err := deps.Runs.ListRunsPage(c.Request.Context(), pageFilter)
		if err != nil {
			writeReadError(c, http.StatusInternalServerError, webapi.CodeInternal, "internal error")
			return
		}
		items := make([]runSummaryDTO, 0, len(page.Runs))
		for _, run := range page.Runs {
			if run != nil {
				items = append(items, summarizeRun(run))
			}
		}
		meta := webapi.Meta{RequestID: readRequestID(c)}
		if page.HasMore && len(page.Runs) > 0 {
			last := page.Runs[len(page.Runs)-1]
			meta.NextCursor, err = webapi.EncodeCursor(webapi.Cursor{At: last.CreatedAt, ID: last.RunID}, fingerprint)
			if err != nil {
				writeReadError(c, http.StatusInternalServerError, webapi.CodeInternal, "internal error")
				return
			}
		}
		writeConditionalRead(c, deps, runListDTO{Items: items}, meta)
	}
}

func runDetailHandler(deps webapi.Dependencies) gin.HandlerFunc {
	return func(c *gin.Context) {
		runID := c.Param("run_id")
		if !webapi.ValidIdentifier(runID) {
			writeReadError(c, http.StatusBadRequest, webapi.CodeInvalidRequest, "invalid run_id")
			return
		}
		if deps.Runs == nil {
			writeReadError(c, http.StatusServiceUnavailable, webapi.CodeCapabilityUnavailable, "run data source unavailable")
			return
		}
		run, err := deps.Runs.GetRun(c.Request.Context(), runID)
		if err != nil {
			writeRunReadError(c, err)
			return
		}
		heals, err := deps.Runs.ListHealEvents(c.Request.Context(), runID)
		if err != nil {
			writeReadError(c, http.StatusInternalServerError, webapi.CodeInternal, "internal error")
			return
		}
		escalations, err := deps.Runs.ListEscalations(c.Request.Context(), runmodel.EscalationFilter{RunID: runID})
		if err != nil {
			writeReadError(c, http.StatusInternalServerError, webapi.CodeInternal, "internal error")
			return
		}
		writeConditionalRead(c, deps, detailRun(run, heals, escalations), webapi.Meta{RequestID: readRequestID(c)})
	}
}

func parseRunListQuery(c *gin.Context) (webapi.RunListQuery, runCursorFilter, error) {
	values := c.Request.URL.Query()
	allowed := map[string]bool{"status": true, "mode": true, "skill_ref": true, "since": true, "until": true, "limit": true, "cursor": true}
	for key, entries := range values {
		if !allowed[key] || len(entries) != 1 {
			return webapi.RunListQuery{}, runCursorFilter{}, errors.New("invalid query")
		}
	}
	q := webapi.RunListQuery{Status: values.Get("status"), Mode: values.Get("mode"), SkillRef: values.Get("skill_ref"), Cursor: values.Get("cursor")}
	if q.Status != "" && !validRunStatus(runmodel.Status(q.Status)) {
		return webapi.RunListQuery{}, runCursorFilter{}, errors.New("invalid status")
	}
	if q.Mode != "" && !runmodel.Mode(q.Mode).Valid() {
		return webapi.RunListQuery{}, runCursorFilter{}, errors.New("invalid mode")
	}
	if q.SkillRef != "" && !webapi.ValidIdentifier(q.SkillRef) {
		return webapi.RunListQuery{}, runCursorFilter{}, errors.New("invalid skill_ref")
	}
	var err error
	if raw := values.Get("since"); raw != "" {
		q.Since, err = time.Parse(time.RFC3339Nano, raw)
		if err != nil {
			return webapi.RunListQuery{}, runCursorFilter{}, errors.New("invalid since")
		}
	}
	if raw := values.Get("until"); raw != "" {
		q.Until, err = time.Parse(time.RFC3339Nano, raw)
		if err != nil {
			return webapi.RunListQuery{}, runCursorFilter{}, errors.New("invalid until")
		}
	}
	if !q.Since.IsZero() && !q.Until.IsZero() && q.Until.Before(q.Since) {
		return webapi.RunListQuery{}, runCursorFilter{}, errors.New("invalid time range")
	}
	q.Limit, err = webapi.NormalizeLimit(values.Get("limit"))
	if err != nil {
		return webapi.RunListQuery{}, runCursorFilter{}, errors.New("invalid limit")
	}
	fingerprint := runCursorFilter{Status: q.Status, Mode: q.Mode, SkillRef: q.SkillRef, Limit: q.Limit}
	if !q.Since.IsZero() {
		fingerprint.Since = q.Since.UTC().Format(time.RFC3339Nano)
	}
	if !q.Until.IsZero() {
		fingerprint.Until = q.Until.UTC().Format(time.RFC3339Nano)
	}
	if q.Cursor != "" {
		if _, err := webapi.DecodeCursor(q.Cursor, fingerprint); err != nil {
			return webapi.RunListQuery{}, runCursorFilter{}, webapi.ErrInvalidCursor
		}
	}
	return q, fingerprint, nil
}

func validRunStatus(status runmodel.Status) bool {
	switch status {
	case runmodel.StatusQueued, runmodel.StatusAdmitted, runmodel.StatusRejected,
		runmodel.StatusRunning, runmodel.StatusHealing, runmodel.StatusNeedsHuman,
		runmodel.StatusSucceeded, runmodel.StatusFailed:
		return true
	default:
		return false
	}
}

func summarizeRun(run *runmodel.Run) runSummaryDTO {
	return runSummaryDTO{
		RunID: run.RunID, Mode: run.Mode, SkillRef: run.SkillRef, Tier: run.Tier,
		Status: run.Status, RunTokenCost: run.TokenCost,
		CreatedAt: run.CreatedAt, UpdatedAt: run.UpdatedAt,
	}
}

func detailRun(run *runmodel.Run, heals []*runmodel.HealEvent, escalations []*runmodel.Escalation) runDetailDTO {
	detail := runDetailDTO{
		Run: summarizeRun(run), ArtifactRefs: append([]string(nil), run.Artifacts...),
		Transitions: make([]transitionDTO, 0, len(run.Transitions)),
		HealEvents:  make([]healEventDTO, 0, len(heals)), Escalations: make([]escalationDTO, 0, len(escalations)),
	}
	for _, tr := range run.Transitions {
		detail.Transitions = append(detail.Transitions, transitionDTO{From: tr.From, To: tr.To, Reason: tr.Reason, At: tr.At})
	}
	if run.Checkpoint != nil {
		detail.Checkpoint = &checkpointSummaryDTO{NodeID: run.Checkpoint.NodeID, BudgetUsed: run.Checkpoint.BudgetUsed, At: run.Checkpoint.At}
	}
	for _, heal := range heals {
		if heal == nil {
			continue
		}
		detail.HealEvents = append(detail.HealEvents, healEventDTO{
			ID: heal.ID, Step: heal.Step, Level: heal.Level, Outcome: heal.Outcome,
			HealTokenCost: heal.TokenCost, At: heal.At, SkillChangeRef: heal.SkillChangeRef,
		})
		detail.TotalHealTokenCost += heal.TokenCost
	}
	for _, escalation := range escalations {
		if escalation == nil {
			continue
		}
		detail.Escalations = append(detail.Escalations, escalationDTO{
			ID: escalation.ID, Kind: escalation.Kind, Reason: escalation.Reason,
			At: escalation.At, Disposition: escalation.Disposition, DisposedAt: escalation.DisposedAt,
		})
	}
	return detail
}
