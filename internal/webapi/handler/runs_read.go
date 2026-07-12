package handler

import (
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/WW-AI-Lab/Agent-RPA/internal/runmodel"
	"github.com/WW-AI-Lab/Agent-RPA/internal/webapi"
	artifactresolver "github.com/WW-AI-Lab/Agent-RPA/internal/webapi/artifact"
	"github.com/gin-gonic/gin"
)

type runSummaryDTO struct {
	RunID           string          `json:"run_id"`
	Mode            runmodel.Mode   `json:"mode"`
	SkillRef        string          `json:"skill_ref"`
	Tier            string          `json:"tier,omitempty"`
	Status          runmodel.Status `json:"status"`
	RunTokenCost    int64           `json:"run_token_cost"`
	HealTokenCost   *int64          `json:"heal_token_cost,omitempty"`
	PendingApproval *bool           `json:"pending_approval,omitempty"`
	HasException    *bool           `json:"has_exception,omitempty"`
	CreatedAt       time.Time       `json:"created_at"`
	UpdatedAt       time.Time       `json:"updated_at"`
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
	Run                runSummaryDTO               `json:"run"`
	InputSummary       map[string]any              `json:"input_summary,omitempty"`
	IdentityAlias      string                      `json:"identity_alias,omitempty"`
	ArtifactRefs       []string                    `json:"artifact_refs"`
	Artifacts          []webapi.ArtifactDescriptor `json:"artifacts,omitempty"`
	Transitions        []transitionDTO             `json:"transitions"`
	Checkpoint         *checkpointSummaryDTO       `json:"checkpoint,omitempty"`
	HealEvents         []healEventDTO              `json:"heal_events"`
	Escalations        []escalationDTO             `json:"escalations"`
	TotalHealTokenCost int64                       `json:"total_heal_token_cost"`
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
		if deps.RunManagement == nil && deps.Runs == nil {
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
		items, hasMore, last, err := listRunSummaries(c, deps, pageFilter)
		if err != nil {
			writeReadError(c, http.StatusInternalServerError, webapi.CodeInternal, "internal error")
			return
		}
		meta := webapi.Meta{RequestID: readRequestID(c)}
		if hasMore && last != nil {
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

func summarizeManagedRun(summary webapi.RunManagementSummary) runSummaryDTO {
	view := summarizeRun(summary.Run)
	view.HealTokenCost = &summary.HealTokenCost
	view.PendingApproval = &summary.PendingApproval
	view.HasException = &summary.HasException
	return view
}

func listRunSummaries(c *gin.Context, deps webapi.Dependencies, filter runmodel.RunPageFilter) ([]runSummaryDTO, bool, *runmodel.Run, error) {
	if deps.RunManagement != nil {
		page, err := deps.RunManagement.ListRunManagementPage(c.Request.Context(), filter)
		if err != nil {
			return nil, false, nil, err
		}
		items := make([]runSummaryDTO, 0, len(page.Items))
		var last *runmodel.Run
		for _, summary := range page.Items {
			if summary.Run == nil {
				continue
			}
			items = append(items, summarizeManagedRun(summary))
			last = summary.Run
		}
		return items, page.HasMore, last, nil
	}

	page, err := deps.Runs.ListRunsPage(c.Request.Context(), filter)
	if err != nil {
		return nil, false, nil, err
	}
	items := make([]runSummaryDTO, 0, len(page.Runs))
	var last *runmodel.Run
	for _, run := range page.Runs {
		if run == nil {
			continue
		}
		items = append(items, summarizeRun(run))
		last = run
	}
	return items, page.HasMore, last, nil
}

func detailRun(run *runmodel.Run, heals []*runmodel.HealEvent, escalations []*runmodel.Escalation) runDetailDTO {
	detail := runDetailDTO{
		Run: summarizeRun(run), InputSummary: safeInputSummary(run.Inputs), IdentityAlias: run.Identity.Profile,
		ArtifactRefs: append([]string(nil), run.Artifacts...),
		Transitions:  make([]transitionDTO, 0, len(run.Transitions)),
		HealEvents:   make([]healEventDTO, 0, len(heals)), Escalations: make([]escalationDTO, 0, len(escalations)),
	}
	for _, ref := range run.Artifacts {
		if descriptor, err := artifactresolver.Descriptor(run.RunID, ref); err == nil {
			detail.Artifacts = append(detail.Artifacts, descriptor)
		}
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

// safeInputSummary 先删除身份与传输凭据类字段，再交给统一 Redactor 处理
// 其余自由文本。这样即使 Redactor 未登记某个 seed/token，Review 响应也
// 不会把该字段带到序列化边界。
func safeInputSummary(inputs map[string]any) map[string]any {
	if len(inputs) == 0 {
		return nil
	}
	raw, err := json.Marshal(inputs)
	if err != nil {
		return nil
	}
	var normalized map[string]any
	if err := json.Unmarshal(raw, &normalized); err != nil {
		return nil
	}
	return pruneSensitiveInputs(normalized)
}

func pruneSensitiveInputs(inputs map[string]any) map[string]any {
	out := make(map[string]any, len(inputs))
	for key, value := range inputs {
		kind := inputFieldKind(key)
		if kind == inputFieldForbidden {
			continue
		}
		if kind == inputFieldSecret && !isVaultPlaceholder(value) {
			out[key] = "[REDACTED]"
			continue
		}
		switch nested := value.(type) {
		case map[string]any:
			out[key] = pruneSensitiveInputs(nested)
		case []any:
			out[key] = pruneSensitiveSlice(nested)
		default:
			out[key] = value
		}
	}
	return out
}

func pruneSensitiveSlice(values []any) []any {
	out := make([]any, len(values))
	for i, value := range values {
		switch nested := value.(type) {
		case map[string]any:
			out[i] = pruneSensitiveInputs(nested)
		case []any:
			out[i] = pruneSensitiveSlice(nested)
		default:
			out[i] = value
		}
	}
	return out
}

type inputFieldSafety uint8

const (
	inputFieldSafe inputFieldSafety = iota
	inputFieldSecret
	inputFieldForbidden
)

func inputFieldKind(key string) inputFieldSafety {
	normalized := strings.ToLower(key)
	normalized = strings.NewReplacer("_", "", "-", "", ".", "", " ", "").Replace(normalized)
	for _, forbidden := range []string{"seed", "cookie", "authorization", "bearer", "token", "proxy", "credential", "identity"} {
		if strings.Contains(normalized, forbidden) {
			return inputFieldForbidden
		}
	}
	switch normalized {
	case "password", "passwd", "secret", "apikey":
		return inputFieldSecret
	default:
		return inputFieldSafe
	}
}

func isVaultPlaceholder(value any) bool {
	text, ok := value.(string)
	return ok && strings.HasPrefix(text, "%vault:") && strings.HasSuffix(text, "%")
}
