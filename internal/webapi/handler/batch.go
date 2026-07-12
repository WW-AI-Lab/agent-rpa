package handler

import (
	"errors"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/WW-AI-Lab/Agent-RPA/internal/batch"
	"github.com/WW-AI-Lab/Agent-RPA/internal/webapi"
	"github.com/WW-AI-Lab/Agent-RPA/internal/webapi/adapters"
	"github.com/gin-gonic/gin"
)

type batchTemplateDTO struct {
	SkillRef string `json:"skill_ref"`
	Format   string `json:"format"`
}

type batchSummaryDTO struct {
	BatchID      string            `json:"batch_id"`
	SkillRef     string            `json:"skill_ref"`
	Status       batch.BatchStatus `json:"status"`
	CreatedAt    time.Time         `json:"created_at"`
	TotalRows    int               `json:"total_rows,omitempty"`
	Succeeded    int               `json:"succeeded,omitempty"`
	Failed       int               `json:"failed,omitempty"`
	Skipped      int               `json:"skipped,omitempty"`
	Running      int               `json:"running,omitempty"`
	Pending      int               `json:"pending,omitempty"`
	ReplayTokens int64             `json:"replay_tokens"`
	HealTokens   int64             `json:"heal_tokens"`
}

type batchRowDTO struct {
	RowID      string          `json:"row_id"`
	Status     batch.RowStatus `json:"status"`
	RunID      string          `json:"run_id,omitempty"`
	Version    string          `json:"version,omitempty"`
	Reason     string          `json:"reason,omitempty"`
	DurationMS int64           `json:"duration_ms"`
}

type batchDetailDTO struct {
	Summary batchSummaryDTO `json:"summary"`
	Rows    []batchRowDTO   `json:"rows"`
}

type batchValidationDTO struct {
	Line   int    `json:"line"`
	RowID  string `json:"row_id"`
	Column string `json:"column"`
	Reason string `json:"reason"`
}

type batchListQuery struct {
	Status   batch.BatchStatus
	SkillRef string
	Limit    int
	Cursor   string
}

type batchCursorFilter struct {
	Status   batch.BatchStatus `json:"status,omitempty"`
	SkillRef string            `json:"skill_ref,omitempty"`
	Limit    int               `json:"limit"`
}

// RegisterOptionalRoutes registers skills and batch endpoints without changing
// their route shape when the optional upstream capabilities are unavailable.
func RegisterOptionalRoutes(group *gin.RouterGroup, deps webapi.Dependencies, cfg webapi.Config, uploadDir string) {
	registerSkillReadRoutes(group, deps)
	group.POST("/batch/templates", generateBatchTemplate(deps, cfg))
	group.POST("/batches", importBatch(deps, cfg, uploadDir))
	group.GET("/batches", listBatches(deps))
	group.GET("/batches/:batch_id", getBatch(deps))
	group.POST("/batches/:batch_id/start", startBatch(deps))
	group.GET("/batches/:batch_id/export", exportBatch(deps))
	group.GET("/batches/:batch_id/retry", retryBatchTemplate(deps))
}

func generateBatchTemplate(deps webapi.Dependencies, cfg webapi.Config) gin.HandlerFunc {
	return func(c *gin.Context) {
		if !batchAvailable(deps) {
			writeFailure(c, deps, http.StatusServiceUnavailable, webapi.CodeCapabilityUnavailable, "batch capability unavailable", nil)
			return
		}
		var request batchTemplateDTO
		if err := webapi.DecodeStrictJSON(c.Writer, c.Request, cfg.JSONBodyLimit, &request); err != nil {
			writeDecodeFailure(c, deps, err)
			return
		}
		format := batch.FileFormat(request.Format)
		if !webapi.ValidIdentifier(request.SkillRef) || format != batch.FormatCSV && format != batch.FormatXLSX {
			writeFailure(c, deps, http.StatusBadRequest, webapi.CodeInvalidRequest, "invalid batch template request", nil)
			return
		}
		artifact, err := deps.Batch.GenerateTemplate(c.Request.Context(), webapi.BatchTemplateRequest{SkillRef: request.SkillRef, Format: format})
		if err != nil {
			writeBatchFailure(c, deps, err)
			return
		}
		writeArtifact(c, deps, artifact)
	}
}

func importBatch(deps webapi.Dependencies, cfg webapi.Config, uploadDir string) gin.HandlerFunc {
	return func(c *gin.Context) {
		if !batchAvailable(deps) {
			writeFailure(c, deps, http.StatusServiceUnavailable, webapi.CodeCapabilityUnavailable, "batch capability unavailable", nil)
			return
		}
		request, err := parseBatchImportQuery(c)
		if err != nil {
			writeFailure(c, deps, http.StatusBadRequest, webapi.CodeInvalidRequest, "invalid batch import request", nil)
			return
		}
		upload, err := webapi.ReceiveMultipartFile(c.Writer, c.Request, webapi.MultipartOptions{
			TempDir: uploadDir, FieldName: "file", MaxBytes: cfg.UploadLimit, MaxFiles: 1,
			AllowedFormats: map[string][]string{
				".csv":  {"text/plain", "text/csv", "application/octet-stream"},
				".xlsx": {"application/zip", "application/vnd.openxmlformats-officedocument.spreadsheetml.sheet", "application/octet-stream"},
			},
			Timeout: cfg.UploadTimeout,
		})
		if err != nil {
			writeUploadFailure(c, deps, err)
			return
		}
		defer upload.Cleanup()
		request.Format = batch.FileFormat(upload.Format)
		request.FileRef = upload.Path
		view, err := deps.Batch.Import(c.Request.Context(), request)
		if err != nil {
			writeBatchFailure(c, deps, err)
			return
		}
		if view != nil && view.Validation != nil {
			issues := make([]batchValidationDTO, 0, len(view.Validation.Errors))
			for _, issue := range view.Validation.Errors {
				issues = append(issues, batchValidationDTO{Line: issue.Line, RowID: issue.RowID, Column: issue.Column, Reason: issue.Reason})
			}
			report := &webapi.BatchValidationReport{Status: webapi.AvailabilityUnavailable, Reason: "REPORT_STORE_UNAVAILABLE"}
			if view.ReportRef != "" {
				downloadURL, linkErr := webapi.ValidationReportDownloadURL(view.ReportRef)
				if linkErr == nil {
					report = &webapi.BatchValidationReport{Status: webapi.AvailabilityAvailable, ReportID: view.ReportRef, DownloadURL: downloadURL}
				}
			}
			view.Report = report
			writeFailure(c, deps, http.StatusUnprocessableEntity, webapi.CodeInvalidRequest, "batch validation failed", map[string]any{
				"rows": issues, "truncated": view.Validation.Truncated, "report_ref": view.ReportRef, "report": report,
			})
			return
		}
		if view == nil || view.Batch == nil {
			writeFailure(c, deps, http.StatusInternalServerError, webapi.CodeInternal, "internal error", nil)
			return
		}
		writeSuccess(c, deps, http.StatusCreated, projectBatchView(view), "")
	}
}

func listBatches(deps webapi.Dependencies) gin.HandlerFunc {
	return func(c *gin.Context) {
		if !batchAvailable(deps) {
			writeFailure(c, deps, http.StatusServiceUnavailable, webapi.CodeCapabilityUnavailable, "batch capability unavailable", nil)
			return
		}
		query, fingerprint, err := parseBatchListQuery(c)
		if err != nil {
			code := webapi.CodeInvalidRequest
			if errors.Is(err, webapi.ErrInvalidCursor) {
				code = webapi.CodeInvalidCursor
			}
			writeFailure(c, deps, http.StatusBadRequest, code, "invalid batch query", nil)
			return
		}
		filter := batch.BatchPageFilter{Status: query.Status, SkillRef: query.SkillRef, Limit: query.Limit}
		if query.Cursor != "" {
			cursor, err := webapi.DecodeCursor(query.Cursor, fingerprint)
			if err != nil {
				writeFailure(c, deps, http.StatusBadRequest, webapi.CodeInvalidCursor, "invalid cursor", nil)
				return
			}
			filter.AfterCreatedAt, filter.AfterBatchID = cursor.At, cursor.ID
		}
		page, err := deps.Batch.ListPage(c.Request.Context(), filter)
		if err != nil {
			writeBatchFailure(c, deps, err)
			return
		}
		views := make([]batchSummaryDTO, 0, len(page.Items))
		for _, item := range page.Items {
			if item == nil {
				continue
			}
			views = append(views, batchSummaryDTO{BatchID: item.BatchID, SkillRef: item.SkillRef, Status: item.Status, CreatedAt: item.CreatedAt})
		}
		next := ""
		if page.HasMore && len(views) > 0 {
			last := views[len(views)-1]
			next, err = webapi.EncodeCursor(webapi.Cursor{At: last.CreatedAt, ID: last.BatchID}, fingerprint)
			if err != nil {
				writeBatchFailure(c, deps, err)
				return
			}
		}
		writeConditionalRead(c, deps, struct {
			Items []batchSummaryDTO `json:"items"`
		}{views}, webapi.Meta{RequestID: readRequestID(c), NextCursor: next})
	}
}

func getBatch(deps webapi.Dependencies) gin.HandlerFunc {
	return func(c *gin.Context) {
		if !validBatchPath(c, deps) {
			return
		}
		view, err := deps.Batch.Get(c.Request.Context(), c.Param("batch_id"))
		if err != nil {
			writeBatchFailure(c, deps, err)
			return
		}
		if view == nil || view.Batch == nil {
			writeFailure(c, deps, http.StatusInternalServerError, webapi.CodeInternal, "internal error", nil)
			return
		}
		writeConditionalRead(c, deps, projectBatchView(view), webapi.Meta{RequestID: readRequestID(c)})
	}
}

func startBatch(deps webapi.Dependencies) gin.HandlerFunc {
	return func(c *gin.Context) {
		if !validBatchPath(c, deps) {
			return
		}
		view, err := deps.Batch.Start(c.Request.Context(), c.Param("batch_id"))
		if err != nil {
			writeBatchFailure(c, deps, err)
			return
		}
		if view == nil || view.Batch == nil {
			writeFailure(c, deps, http.StatusInternalServerError, webapi.CodeInternal, "internal error", nil)
			return
		}
		writeSuccess(c, deps, http.StatusOK, projectBatchView(view), "")
	}
}

func exportBatch(deps webapi.Dependencies) gin.HandlerFunc {
	return func(c *gin.Context) {
		if !validBatchPath(c, deps, "format") {
			return
		}
		if !queryOnly(c, "format") {
			writeFailure(c, deps, http.StatusBadRequest, webapi.CodeInvalidRequest, "invalid batch export query", nil)
			return
		}
		format := batch.FileFormat(c.DefaultQuery("format", string(batch.FormatCSV)))
		if format != batch.FormatCSV && format != batch.FormatXLSX && format != batch.FormatJSON {
			writeFailure(c, deps, http.StatusBadRequest, webapi.CodeInvalidRequest, "invalid batch export format", nil)
			return
		}
		artifact, err := deps.Batch.Export(c.Request.Context(), c.Param("batch_id"), format)
		if err != nil {
			writeBatchFailure(c, deps, err)
			return
		}
		writeArtifact(c, deps, artifact)
	}
}

func retryBatchTemplate(deps webapi.Dependencies) gin.HandlerFunc {
	return func(c *gin.Context) {
		if !validBatchPath(c, deps) {
			return
		}
		artifact, err := deps.Batch.RetryTemplate(c.Request.Context(), c.Param("batch_id"))
		if err != nil {
			writeBatchFailure(c, deps, err)
			return
		}
		writeArtifact(c, deps, artifact)
	}
}

func parseBatchImportQuery(c *gin.Context) (webapi.BatchImportRequest, error) {
	if !queryOnly(c, "skill_ref", "dry_run_rows", "key_columns", "identities", "heal_budget_tokens") {
		return webapi.BatchImportRequest{}, errors.New("invalid query")
	}
	request := webapi.BatchImportRequest{SkillRef: c.Query("skill_ref")}
	if !webapi.ValidIdentifier(request.SkillRef) {
		return webapi.BatchImportRequest{}, errors.New("invalid skill_ref")
	}
	var err error
	if raw := c.Query("dry_run_rows"); raw != "" {
		request.DryRunRows, err = strconv.Atoi(raw)
		if err != nil || request.DryRunRows < 0 || request.DryRunRows > 3 {
			return webapi.BatchImportRequest{}, errors.New("invalid dry_run_rows")
		}
	}
	if raw := c.Query("heal_budget_tokens"); raw != "" {
		request.HealBudgetTokens, err = strconv.ParseInt(raw, 10, 64)
		if err != nil || request.HealBudgetTokens < 0 {
			return webapi.BatchImportRequest{}, errors.New("invalid heal_budget_tokens")
		}
	}
	request.KeyColumns = splitQueryList(c.Query("key_columns"))
	request.Identities = splitQueryList(c.Query("identities"))
	for _, value := range append(append([]string(nil), request.KeyColumns...), request.Identities...) {
		if !webapi.ValidIdentifier(value) {
			return webapi.BatchImportRequest{}, errors.New("invalid batch option")
		}
	}
	return request, nil
}

func parseBatchListQuery(c *gin.Context) (batchListQuery, batchCursorFilter, error) {
	if !queryOnly(c, "status", "skill_ref", "limit", "cursor") {
		return batchListQuery{}, batchCursorFilter{}, errors.New("invalid query")
	}
	query := batchListQuery{Status: batch.BatchStatus(c.Query("status")), SkillRef: c.Query("skill_ref"), Cursor: c.Query("cursor")}
	if query.Status != "" && !validBatchStatus(query.Status) {
		return batchListQuery{}, batchCursorFilter{}, errors.New("invalid status")
	}
	if query.SkillRef != "" && !webapi.ValidIdentifier(query.SkillRef) {
		return batchListQuery{}, batchCursorFilter{}, errors.New("invalid skill_ref")
	}
	var err error
	query.Limit, err = webapi.NormalizeLimit(c.Query("limit"))
	if err != nil {
		return batchListQuery{}, batchCursorFilter{}, webapi.ErrInvalidCursor
	}
	fingerprint := batchCursorFilter{Status: query.Status, SkillRef: query.SkillRef, Limit: query.Limit}
	if query.Cursor != "" {
		if _, err := webapi.DecodeCursor(query.Cursor, fingerprint); err != nil {
			return batchListQuery{}, batchCursorFilter{}, webapi.ErrInvalidCursor
		}
	}
	return query, fingerprint, nil
}

func validBatchStatus(status batch.BatchStatus) bool {
	switch status {
	case batch.BatchCreated, batch.BatchDryRun, batch.BatchRunning, batch.BatchPaused, batch.BatchStopped, batch.BatchCompleted:
		return true
	default:
		return false
	}
}

func splitQueryList(raw string) []string {
	if raw == "" {
		return nil
	}
	parts := strings.Split(raw, ",")
	for i := range parts {
		parts[i] = strings.TrimSpace(parts[i])
	}
	return parts
}

func batchAvailable(deps webapi.Dependencies) bool {
	return deps.Batch != nil && deps.Batch.Available()
}

func validBatchPath(c *gin.Context, deps webapi.Dependencies, allowedQuery ...string) bool {
	if !batchAvailable(deps) {
		writeFailure(c, deps, http.StatusServiceUnavailable, webapi.CodeCapabilityUnavailable, "batch capability unavailable", nil)
		return false
	}
	if !queryOnly(c, allowedQuery...) || !webapi.ValidIdentifier(c.Param("batch_id")) {
		writeFailure(c, deps, http.StatusBadRequest, webapi.CodeInvalidRequest, "invalid batch request", nil)
		return false
	}
	return true
}

func projectBatchView(view *webapi.BatchView) batchDetailDTO {
	if view == nil || view.Batch == nil {
		return batchDetailDTO{}
	}
	detail := batchDetailDTO{Summary: batchSummaryDTO{
		BatchID: view.Batch.BatchID, SkillRef: view.Batch.SkillRef, Status: view.Batch.Status, CreatedAt: view.Batch.CreatedAt,
	}, Rows: make([]batchRowDTO, 0, len(view.Rows))}
	for _, row := range view.Rows {
		if row == nil {
			continue
		}
		detail.Summary.TotalRows++
		switch row.Status {
		case batch.RowSuccess:
			detail.Summary.Succeeded++
		case batch.RowFailed:
			detail.Summary.Failed++
		case batch.RowSkipped:
			detail.Summary.Skipped++
		case batch.RowRunning:
			detail.Summary.Running++
		case batch.RowPending:
			detail.Summary.Pending++
		}
		detail.Rows = append(detail.Rows, batchRowDTO{
			RowID: row.RowID, Status: row.Status, RunID: row.RunID, Version: row.Version,
			Reason: row.Reason, DurationMS: row.Duration.Milliseconds(),
		})
	}
	if view.Result != nil {
		detail.Summary.ReplayTokens = view.Result.Tokens.ReplayTokens
		detail.Summary.HealTokens = view.Result.Tokens.HealTokens
	}
	return detail
}

func writeArtifact(c *gin.Context, deps webapi.Dependencies, artifact *webapi.Artifact) {
	if err := ServeDownload(c, artifact); err != nil {
		if !c.Writer.Written() {
			writeFailure(c, deps, http.StatusInternalServerError, webapi.CodeInternal, "internal error", nil)
			return
		}
		c.Abort()
	}
}

func writeUploadFailure(c *gin.Context, deps webapi.Dependencies, err error) {
	var tooLarge *http.MaxBytesError
	switch {
	case errors.As(err, &tooLarge):
		writeFailure(c, deps, http.StatusRequestEntityTooLarge, webapi.CodePayloadTooLarge, "batch upload too large", nil)
	case errors.Is(err, webapi.ErrUnsupportedUploadFormat):
		writeFailure(c, deps, http.StatusUnsupportedMediaType, webapi.CodeUnsupportedBatchFile, "unsupported batch file", nil)
	default:
		writeFailure(c, deps, http.StatusBadRequest, webapi.CodeInvalidRequest, "invalid batch upload", nil)
	}
}

func writeBatchFailure(c *gin.Context, deps webapi.Dependencies, err error) {
	var tooLarge *http.MaxBytesError
	var notPublished *batch.NotPublishedError
	switch {
	case errors.Is(err, adapters.ErrCapabilityUnavailable), errors.Is(err, batch.ErrListUnavailable):
		writeFailure(c, deps, http.StatusServiceUnavailable, webapi.CodeCapabilityUnavailable, "batch capability unavailable", nil)
	case errors.Is(err, batch.ErrBatchNotFound):
		writeFailure(c, deps, http.StatusNotFound, webapi.CodeBatchNotFound, "batch not found", nil)
	case errors.As(err, &tooLarge):
		writeFailure(c, deps, http.StatusRequestEntityTooLarge, webapi.CodePayloadTooLarge, "batch upload too large", nil)
	case errors.As(err, &notPublished):
		writeFailure(c, deps, http.StatusConflict, webapi.CodeConflict, "skill has no published version", nil)
	case errors.Is(err, webapi.ErrUnsupportedUploadFormat):
		writeFailure(c, deps, http.StatusUnsupportedMediaType, webapi.CodeUnsupportedBatchFile, "unsupported batch file", nil)
	default:
		writeFailure(c, deps, http.StatusInternalServerError, webapi.CodeInternal, "internal error", nil)
	}
}
