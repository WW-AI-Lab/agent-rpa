package handler

import (
	"net/http"
	"time"

	"github.com/WW-AI-Lab/Agent-RPA/internal/webapi"
	artifactresolver "github.com/WW-AI-Lab/Agent-RPA/internal/webapi/artifact"
	"github.com/gin-gonic/gin"
)

type traceAvailability struct {
	Status webapi.Availability `json:"status"`
	Items  []traceStepDTO      `json:"items"`
}

type traceStepDTO struct {
	NodeID          string                     `json:"node_id"`
	Type            string                     `json:"type"`
	Intent          string                     `json:"intent"`
	Status          string                     `json:"status"`
	DurationMS      int64                      `json:"duration_ms"`
	LocatorAttempts []traceLocatorDTO          `json:"locator_attempts"`
	Assertions      []traceAssertionDTO        `json:"assertions"`
	ArtifactRef     string                     `json:"artifact_ref,omitempty"`
	Artifact        *webapi.ArtifactDescriptor `json:"artifact,omitempty"`
}

type traceLocatorDTO struct {
	Kind  string  `json:"kind"`
	Value string  `json:"value"`
	Rank  float64 `json:"rank"`
	Hit   bool    `json:"hit"`
}

type traceAssertionDTO struct {
	Kind   string `json:"kind"`
	Expr   string `json:"expr"`
	Passed bool   `json:"passed"`
	OnFail string `json:"on_fail"`
}

type networkAvailability struct {
	Status webapi.Availability `json:"status"`
	Items  []networkDTO        `json:"items"`
}

// networkDTO 刻意没有 URL、header、body、cookie 等字段；即使底层未来扩展，
// transport 形状也不会把敏感载荷带出 observability 边界。
type networkDTO struct {
	Domain     string    `json:"domain"`
	Method     string    `json:"method"`
	StatusCode int       `json:"status_code"`
	DurationMS int64     `json:"duration_ms"`
	At         time.Time `json:"at"`
}

func registerTraceRoutes(group *gin.RouterGroup, deps webapi.Dependencies) {
	group.GET("/runs/:run_id/trace", traceHandler(deps))
	group.GET("/runs/:run_id/network", networkHandler(deps))
}

func traceHandler(deps webapi.Dependencies) gin.HandlerFunc {
	return func(c *gin.Context) {
		runID := c.Param("run_id")
		if !webapi.ValidIdentifier(runID) {
			writeReadError(c, http.StatusBadRequest, webapi.CodeInvalidRequest, "invalid run_id")
			return
		}
		if deps.Runs == nil || deps.Trace == nil {
			writeReadError(c, http.StatusServiceUnavailable, webapi.CodeCapabilityUnavailable, "trace data source unavailable")
			return
		}
		if _, err := deps.Runs.GetRun(c.Request.Context(), runID); err != nil {
			writeRunReadError(c, err)
			return
		}
		steps, err := deps.Trace.Trace(c.Request.Context(), runID)
		if err != nil {
			writeReadError(c, http.StatusInternalServerError, webapi.CodeInternal, "internal error")
			return
		}
		items := make([]traceStepDTO, 0, len(steps))
		for _, step := range steps {
			locatorAttempts := make([]traceLocatorDTO, 0, len(step.LocatorAttempts))
			for _, attempt := range step.LocatorAttempts {
				locatorAttempts = append(locatorAttempts, traceLocatorDTO{Kind: attempt.Kind, Value: attempt.Value, Rank: attempt.Rank, Hit: attempt.Hit})
			}
			assertions := make([]traceAssertionDTO, 0, len(step.Assertions))
			for _, assertion := range step.Assertions {
				assertions = append(assertions, traceAssertionDTO{Kind: assertion.Kind, Expr: assertion.Expr, Passed: assertion.Passed, OnFail: assertion.OnFail})
			}
			item := traceStepDTO{
				NodeID: step.NodeID, Type: step.Type, Intent: step.Intent,
				Status: step.Status, DurationMS: step.Duration.Milliseconds(),
				LocatorAttempts: locatorAttempts, Assertions: assertions,
				ArtifactRef: step.ArtifactURI,
			}
			if step.ArtifactURI != "" {
				if descriptor, err := artifactresolver.Descriptor(runID, step.ArtifactURI); err == nil {
					item.Artifact = &descriptor
				}
			}
			items = append(items, item)
		}
		writeConditionalRead(c, deps, traceAvailability{Status: webapi.AvailabilityAvailable, Items: items}, webapi.Meta{RequestID: readRequestID(c)})
	}
}

func networkHandler(deps webapi.Dependencies) gin.HandlerFunc {
	return func(c *gin.Context) {
		runID := c.Param("run_id")
		if !webapi.ValidIdentifier(runID) {
			writeReadError(c, http.StatusBadRequest, webapi.CodeInvalidRequest, "invalid run_id")
			return
		}
		if deps.Runs == nil || deps.Trace == nil {
			writeReadError(c, http.StatusServiceUnavailable, webapi.CodeCapabilityUnavailable, "network data source unavailable")
			return
		}
		if _, err := deps.Runs.GetRun(c.Request.Context(), runID); err != nil {
			writeRunReadError(c, err)
			return
		}
		summaries, err := deps.Trace.NetworkSummaries(c.Request.Context(), runID)
		if err != nil {
			writeReadError(c, http.StatusInternalServerError, webapi.CodeInternal, "internal error")
			return
		}
		items := make([]networkDTO, 0, len(summaries))
		for _, summary := range summaries {
			items = append(items, networkDTO{
				Domain: summary.Domain, Method: summary.Method,
				StatusCode: summary.StatusCode, DurationMS: summary.Duration.Milliseconds(), At: summary.At,
			})
		}
		writeConditionalRead(c, deps, networkAvailability{Status: webapi.AvailabilityAvailable, Items: items}, webapi.Meta{RequestID: readRequestID(c)})
	}
}
