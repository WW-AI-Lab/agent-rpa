package middleware

import (
	"log/slog"
	"net/http"
	"time"

	"github.com/gin-gonic/gin"
)

func Recovery(respond ErrorResponder) gin.HandlerFunc {
	return func(c *gin.Context) {
		defer func() {
			if recover() != nil {
				c.Abort()
				respond(c, http.StatusInternalServerError, "INTERNAL_ERROR", "internal error", nil)
			}
		}()
		c.Next()
	}
}

func AccessLog(logger *slog.Logger, redactor Redactor, requestIDHeader string, now func() time.Time) gin.HandlerFunc {
	return func(c *gin.Context) {
		start := now()
		c.Next()
		route := c.FullPath()
		if route == "" {
			route = "unmatched"
		}
		logger.Info("web management request",
			"method", redactor.Redact(c.Request.Method),
			"route", redactor.Redact(route),
			"status", c.Writer.Status(),
			"duration_ms", now().Sub(start).Milliseconds(),
			"request_id", redactor.Redact(c.Request.Header.Get(requestIDHeader)),
		)
	}
}

// ResponseRedaction makes direct c.JSON calls from endpoint families pass the same
// redaction gate. It deliberately does not log or include request material.
func ResponseRedaction(redactor Redactor) gin.HandlerFunc {
	return func(c *gin.Context) {
		c.Writer = &redactingWriter{ResponseWriter: c.Writer, redactor: redactor}
		c.Next()
	}
}

type redactingWriter struct {
	gin.ResponseWriter
	redactor Redactor
}

func (w *redactingWriter) Write(data []byte) (int, error) {
	if isTextual(w.Header().Get("Content-Type")) {
		data = []byte(w.redactor.Redact(string(data)))
	}
	return w.ResponseWriter.Write(data)
}

func (w *redactingWriter) WriteString(value string) (int, error) {
	if isTextual(w.Header().Get("Content-Type")) {
		value = w.redactor.Redact(value)
	}
	return w.ResponseWriter.WriteString(value)
}

func (w *redactingWriter) WriteHeader(statusCode int) {
	for key, values := range w.Header() {
		for i := range values {
			values[i] = w.redactor.Redact(values[i])
		}
		w.Header()[key] = values
	}
	w.ResponseWriter.WriteHeader(statusCode)
}

func isTextual(contentType string) bool {
	return contentType == "" || len(contentType) >= 5 && contentType[:5] == "text/" ||
		len(contentType) >= 16 && contentType[:16] == "application/json"
}
