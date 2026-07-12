package handler

import (
	"errors"
	"io"
	"mime"
	"net/http"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"

	"github.com/WW-AI-Lab/Agent-RPA/internal/runmodel"
	"github.com/WW-AI-Lab/Agent-RPA/internal/webapi"
	artifactresolver "github.com/WW-AI-Lab/Agent-RPA/internal/webapi/artifact"
	"github.com/gin-gonic/gin"
)

var (
	downloadNamePattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,127}$`)
	stepDownloadPattern = regexp.MustCompile(`^step[0-9]+\.png$`)
	contentETagPattern  = regexp.MustCompile(`^"[a-f0-9]{64}"$`)

	allowedDownloadMIMEs = map[string]map[string]bool{
		".png":  {"image/png": true},
		".csv":  {"text/csv": true, "application/csv": true},
		".xlsx": {"application/vnd.openxmlformats-officedocument.spreadsheetml.sheet": true},
		".json": {"application/json": true},
	}
)

var errInvalidDownload = errors.New("webapi: invalid controlled download")

// RegisterDownloadRoutes registers only explicit controlled-download endpoints.
// The path name is used to select an already-recorded reference; it is never
// joined directly to a host path.
func RegisterDownloadRoutes(group *gin.RouterGroup, deps webapi.Dependencies) {
	group.GET("/runs/:run_id/artifacts/:name", runArtifactDownloadHandler(deps))
}

func runArtifactDownloadHandler(deps webapi.Dependencies) gin.HandlerFunc {
	return func(c *gin.Context) {
		runID := c.Param("run_id")
		name := c.Param("name")
		// Artifact producers use the same safe run-id alphabet as the filesystem
		// adapter. A strict step filename gate rejects encoded traversal before
		// any domain or filesystem port is invoked.
		if !safeDownloadRunID(runID) || !stepDownloadPattern.MatchString(name) {
			writeArtifactFailure(c, deps, http.StatusBadRequest, webapi.CodeInvalidArtifactRef, "invalid artifact reference", "")
			return
		}
		if deps.Runs == nil || deps.Artifacts == nil {
			writeArtifactFailure(c, deps, http.StatusServiceUnavailable, webapi.CodeCapabilityUnavailable, "artifact data source unavailable", "")
			return
		}
		run, err := deps.Runs.GetRun(c.Request.Context(), runID)
		if err != nil {
			if errors.Is(err, runmodel.ErrRunNotFound) {
				writeRunReadError(c, err)
			} else {
				writeArtifactFailure(c, deps, http.StatusInternalServerError, webapi.CodeInternal, "internal error", "")
			}
			return
		}
		if run == nil || run.RunID != runID {
			writeArtifactFailure(c, deps, http.StatusInternalServerError, webapi.CodeInternal, "internal error", "")
			return
		}

		ref := "artifact://run_" + runID + "/" + name
		approved := containsRef(run.Artifacts, ref)
		if !approved && deps.Trace != nil {
			steps, traceErr := deps.Trace.Trace(c.Request.Context(), runID)
			if traceErr != nil {
				writeArtifactFailure(c, deps, http.StatusInternalServerError, webapi.CodeInternal, "internal error", "")
				return
			}
			for _, step := range steps {
				if step.ArtifactURI == ref {
					approved = true
					break
				}
			}
		}
		if !approved {
			writeArtifactFailure(c, deps, http.StatusNotFound, webapi.CodeArtifactNotFound, "artifact not found", ref)
			return
		}

		controlled, err := deps.Artifacts.Open(c.Request.Context(), runID, ref)
		if err != nil {
			writeArtifactResolverError(c, deps, err)
			return
		}
		if controlled == nil || controlled.Ref != ref {
			if controlled != nil && controlled.Body != nil {
				_ = controlled.Body.Close()
			}
			writeArtifactFailure(c, deps, http.StatusInternalServerError, webapi.CodeInternal, "internal error", "")
			return
		}
		if err := ServeDownload(c, controlled); err != nil {
			if !c.Writer.Written() {
				writeArtifactResolverError(c, deps, err)
				return
			}
			c.Abort()
		}
	}
}

// ServeDownload streams a controlled artifact. Batch export/retry handlers can
// reuse it with the Artifact returned by BatchFacade, preserving one download
// boundary for MIME, metadata, cache and content-length checks.
func ServeDownload(c *gin.Context, controlled *webapi.Artifact) error {
	if controlled == nil || controlled.Body == nil {
		return errInvalidDownload
	}
	defer controlled.Body.Close()
	if err := validateDownloadMetadata(controlled); err != nil {
		return err
	}
	if validator, ok := controlled.Body.(interface{ Validate() error }); ok {
		// FSReader already validates before/after open; this is the transport-side
		// second check immediately before headers make the response observable.
		if err := validator.Validate(); err != nil {
			return err
		}
	}

	disposition := mime.FormatMediaType("attachment", map[string]string{"filename": controlled.Name})
	if disposition == "" {
		return errInvalidDownload
	}
	c.Header("Content-Type", controlled.ContentType)
	c.Header("Content-Disposition", disposition)
	c.Header("X-Content-Type-Options", "nosniff")
	c.Header("Cache-Control", "private, max-age=0, must-revalidate")
	c.Header("ETag", controlled.ETag)
	if ifNoneMatch(c.GetHeader("If-None-Match"), controlled.ETag) {
		c.Status(http.StatusNotModified)
		return nil
	}
	c.Header("Content-Length", strconv.FormatInt(controlled.Size, 10))
	c.Status(http.StatusOK)

	if controlled.Size > 0 {
		written, err := io.CopyN(c.Writer, controlled.Body, controlled.Size)
		if err != nil || written != controlled.Size {
			return errInvalidDownload
		}
	}
	var extra [1]byte
	n, readErr := controlled.Body.Read(extra[:])
	if n != 0 || (readErr != nil && !errors.Is(readErr, io.EOF)) {
		return errInvalidDownload
	}
	if validator, ok := controlled.Body.(interface{ Validate() error }); ok {
		if err := validator.Validate(); err != nil {
			return err
		}
	}
	return nil
}

func validateDownloadMetadata(controlled *webapi.Artifact) error {
	if !downloadNamePattern.MatchString(controlled.Name) || filepath.Base(controlled.Name) != controlled.Name || strings.ContainsAny(controlled.Name, "/\\\r\n") {
		return errInvalidDownload
	}
	ext := strings.ToLower(filepath.Ext(controlled.Name))
	allowedMIMEs, ok := allowedDownloadMIMEs[ext]
	if !ok {
		return errInvalidDownload
	}
	mediaType, _, err := mime.ParseMediaType(controlled.ContentType)
	if err != nil || !allowedMIMEs[strings.ToLower(mediaType)] {
		return errInvalidDownload
	}
	if controlled.Size < 0 || !contentETagPattern.MatchString(controlled.ETag) || strings.ContainsAny(controlled.ETag, "\r\n") {
		return errInvalidDownload
	}
	return nil
}

func ifNoneMatch(header, etag string) bool {
	for _, candidate := range strings.Split(header, ",") {
		candidate = strings.TrimSpace(candidate)
		if candidate == "*" || candidate == etag || strings.TrimPrefix(candidate, "W/") == etag {
			return true
		}
	}
	return false
}

func containsRef(refs []string, want string) bool {
	for _, ref := range refs {
		if ref == want {
			return true
		}
	}
	return false
}

func safeDownloadRunID(value string) bool {
	if value == "" || value == "." || value == ".." {
		return false
	}
	for _, char := range value {
		if (char >= 'a' && char <= 'z') || (char >= 'A' && char <= 'Z') || (char >= '0' && char <= '9') || char == '.' || char == '_' || char == '-' {
			continue
		}
		return false
	}
	return true
}

func writeArtifactResolverError(c *gin.Context, deps webapi.Dependencies, err error) {
	ref := artifactresolver.RefOf(err)
	switch kind, ok := artifactresolver.KindOf(err); {
	case ok && kind == artifactresolver.InvalidRef:
		writeArtifactFailure(c, deps, http.StatusBadRequest, webapi.CodeInvalidArtifactRef, "invalid artifact reference", ref)
	case ok && kind == artifactresolver.Forbidden:
		writeArtifactFailure(c, deps, http.StatusForbidden, webapi.CodeArtifactForbidden, "artifact access forbidden", ref)
	case ok && kind == artifactresolver.NotFound:
		writeArtifactFailure(c, deps, http.StatusNotFound, webapi.CodeArtifactNotFound, "artifact not found", ref)
	default:
		writeArtifactFailure(c, deps, http.StatusInternalServerError, webapi.CodeInternal, "internal error", "")
	}
}

func writeArtifactFailure(c *gin.Context, deps webapi.Dependencies, status int, code webapi.ErrorCode, message, ref string) {
	var details any
	if ref != "" && !strings.ContainsAny(ref, "\r\n") {
		details = map[string]any{"ref": ref}
	}
	payload := webapi.Envelope{
		Data:  nil,
		Error: &webapi.APIError{Code: code, Message: message, Details: details},
		Meta:  webapi.Meta{RequestID: readRequestID(c)},
	}
	if deps.Redactor != nil {
		payloadValue := deps.Redactor.RedactValue(payload)
		c.JSON(status, payloadValue)
		return
	}
	c.JSON(status, payload)
}
