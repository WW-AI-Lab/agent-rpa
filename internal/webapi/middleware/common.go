package middleware

import "github.com/gin-gonic/gin"

type ErrorResponder func(c *gin.Context, status int, code, message string, details any)

type Redactor interface {
	Redact(string) string
	RedactValue(any) any
}

func abort(c *gin.Context, respond ErrorResponder, status int, code, message string) {
	c.Abort()
	respond(c, status, code, message, nil)
}
