package handler

import (
	"errors"
	"net/http"

	"github.com/WW-AI-Lab/Agent-RPA/internal/webapi"
	"github.com/WW-AI-Lab/Agent-RPA/internal/webapi/reportstore"
	"github.com/gin-gonic/gin"
)

// ValidationReportDownloadHandler is exported for the composition-owned route
// registration. The handler accepts only an opaque report ID and delegates all
// filesystem ownership and integrity checks to ValidationReportStore.
func ValidationReportDownloadHandler(deps webapi.Dependencies) gin.HandlerFunc {
	return func(c *gin.Context) {
		reportID := c.Param("report_id")
		if !queryOnly(c) || !reportstore.ValidID(reportID) {
			writeFailure(c, deps, http.StatusBadRequest, webapi.CodeInvalidRequest, "invalid validation report id", nil)
			return
		}
		if deps.Reports == nil {
			writeFailure(c, deps, http.StatusServiceUnavailable, webapi.CodeReportUnavailable, "validation report unavailable", nil)
			return
		}
		artifact, err := deps.Reports.Open(c.Request.Context(), reportID)
		if err != nil {
			writeReportFailure(c, deps, err)
			return
		}
		if artifact == nil || artifact.Ref != reportID {
			if artifact != nil && artifact.Body != nil {
				_ = artifact.Body.Close()
			}
			writeFailure(c, deps, http.StatusServiceUnavailable, webapi.CodeReportUnavailable, "validation report unavailable", nil)
			return
		}
		if err := ServeDownload(c, artifact); err != nil {
			if !c.Writer.Written() {
				writeReportFailure(c, deps, err)
				return
			}
			c.Abort()
		}
	}
}

func writeReportFailure(c *gin.Context, deps webapi.Dependencies, err error) {
	switch {
	case errors.Is(err, reportstore.ErrInvalidReportID):
		writeFailure(c, deps, http.StatusBadRequest, webapi.CodeInvalidRequest, "invalid validation report id", nil)
	case errors.Is(err, reportstore.ErrReportNotFound):
		writeFailure(c, deps, http.StatusNotFound, webapi.CodeReportNotFound, "validation report not found", nil)
	default:
		writeFailure(c, deps, http.StatusServiceUnavailable, webapi.CodeReportUnavailable, "validation report unavailable", nil)
	}
}
