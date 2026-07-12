package middleware

import (
	"crypto/rand"
	"encoding/hex"

	"github.com/gin-gonic/gin"
)

// RequestID 始终在服务端生成，避免把带换行或敏感内容的客户端值带入日志。
func RequestID(header string) gin.HandlerFunc {
	return func(c *gin.Context) {
		var raw [16]byte
		if _, err := rand.Read(raw[:]); err != nil {
			panic("webapi: secure request id generation failed")
		}
		id := hex.EncodeToString(raw[:])
		c.Request.Header.Set(header, id)
		c.Header(header, id)
		c.Set("request_id", id)
		c.Next()
	}
}
