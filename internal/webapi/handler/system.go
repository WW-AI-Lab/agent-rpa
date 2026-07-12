package handler

import (
	"errors"
	"net/http"

	"github.com/WW-AI-Lab/Agent-RPA/internal/runmodel"
	"github.com/WW-AI-Lab/Agent-RPA/internal/webapi"
	"github.com/gin-gonic/gin"
)

// RegisterReadRoutes 注册只读管理端点。composition root 只需调用这一处，
// 共享 register.go 无需了解各 query family 的实现细节。
func RegisterReadRoutes(group *gin.RouterGroup, deps webapi.Dependencies) {
	group.GET("/overview", overviewHandler(deps))
	group.GET("/system", systemHandler(deps))
	registerRunReadRoutes(group, deps)
	registerTraceRoutes(group, deps)
}

func systemHandler(deps webapi.Dependencies) gin.HandlerFunc {
	return func(c *gin.Context) {
		if deps.System == nil {
			writeReadError(c, http.StatusServiceUnavailable, webapi.CodeCapabilityUnavailable, "system data source unavailable")
			return
		}
		snapshot, err := deps.System.Snapshot(c.Request.Context())
		if err != nil {
			writeReadError(c, http.StatusInternalServerError, webapi.CodeInternal, "internal error")
			return
		}
		writeConditionalRead(c, deps, snapshot, webapi.Meta{RequestID: readRequestID(c)})
	}
}

func writeConditionalRead(c *gin.Context, deps webapi.Dependencies, value any, meta webapi.Meta) {
	value = redactReadValue(deps, value)
	etag, err := webapi.ETag(value)
	if err != nil {
		writeReadError(c, http.StatusInternalServerError, webapi.CodeInternal, "internal error")
		return
	}
	c.Header("ETag", etag)
	if c.GetHeader("If-None-Match") == etag {
		c.Status(http.StatusNotModified)
		return
	}
	c.JSON(http.StatusOK, webapi.Envelope{Data: value, Error: nil, Meta: meta})
}

func writeReadError(c *gin.Context, status int, code webapi.ErrorCode, message string) {
	c.JSON(status, webapi.Envelope{
		Data:  nil,
		Error: &webapi.APIError{Code: code, Message: message},
		Meta:  webapi.Meta{RequestID: readRequestID(c)},
	})
}

func writeRunReadError(c *gin.Context, err error) {
	if errors.Is(err, runmodel.ErrRunNotFound) {
		writeReadError(c, http.StatusNotFound, webapi.CodeRunNotFound, "run not found")
		return
	}
	writeReadError(c, http.StatusInternalServerError, webapi.CodeInternal, "internal error")
}

func redactReadValue(deps webapi.Dependencies, value any) any {
	if deps.Redactor == nil {
		return value
	}
	return deps.Redactor.RedactValue(value)
}

func readRequestID(c *gin.Context) string {
	if value, ok := c.Get("request_id"); ok {
		if requestID, ok := value.(string); ok && requestID != "" {
			return requestID
		}
	}
	return c.GetHeader(webapi.RequestIDHeader)
}
