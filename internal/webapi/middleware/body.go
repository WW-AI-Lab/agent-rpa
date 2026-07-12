package middleware

import (
	"mime"
	"net/http"
	"strings"

	"github.com/gin-gonic/gin"
)

func BodyLimits(jsonLimit, uploadLimit int64, respond ErrorResponder) gin.HandlerFunc {
	return func(c *gin.Context) {
		method := c.Request.Method
		if method == http.MethodGet || method == http.MethodHead {
			c.Next()
			return
		}
		// fire 等无载荷 mutation 仍需 Origin+CSRF，但不要求伪造 JSON body。
		if c.Request.ContentLength == 0 && c.GetHeader("Content-Type") == "" {
			c.Next()
			return
		}
		mediaType, _, err := mime.ParseMediaType(c.GetHeader("Content-Type"))
		if err != nil {
			abort(c, respond, http.StatusUnsupportedMediaType, "INVALID_REQUEST", "unsupported content type")
			return
		}
		limit := jsonLimit
		switch strings.ToLower(mediaType) {
		case "application/json":
		case "multipart/form-data":
			if c.Request.Method != http.MethodPost || c.Request.URL.Path != "/api/v1/batches" {
				abort(c, respond, http.StatusUnsupportedMediaType, "INVALID_REQUEST", "unsupported content type")
				return
			}
			limit = uploadLimit
		default:
			abort(c, respond, http.StatusUnsupportedMediaType, "INVALID_REQUEST", "unsupported content type")
			return
		}
		if c.Request.ContentLength > limit {
			abort(c, respond, http.StatusRequestEntityTooLarge, "PAYLOAD_TOO_LARGE", "request body is too large")
			return
		}
		c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, limit)
		c.Next()
	}
}
