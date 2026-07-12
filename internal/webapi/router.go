package webapi

import (
	"log/slog"
	"net/http"
	"time"

	webmiddleware "github.com/WW-AI-Lab/Agent-RPA/internal/webapi/middleware"
	"github.com/gin-gonic/gin"
)

const (
	csrfHeader     = "X-CSRF-Token"
	csrfCookieName = "praxis_csrf_session"
)

// RouterOptions 是 HTTP transport 的安全装配输入。Config.Authority 应由
// daemon 的实际 listen authority 注入，不能从请求 Host 反向推导。
type RouterOptions struct {
	Config   Config
	Logger   *slog.Logger
	Redactor Redactor
	Now      func() time.Time
}

// NewRouter 只创建无默认日志/Recovery 的 Gin Engine 与版本化 route group。
// 安全中间件和 endpoint 注册由 composition root 显式注入；本函数从不监听。
func NewRouter(register func(*gin.RouterGroup)) http.Handler {
	return NewRouterWithOptions(register, RouterOptions{Config: DefaultConfig()})
}

// NewRouterWithOptions 只返回 http.Handler；监听与生命周期仍由 daemon 拥有。
func NewRouterWithOptions(register func(*gin.RouterGroup), options RouterOptions) http.Handler {
	gin.SetMode(gin.ReleaseMode)
	cfg := options.Config
	if cfg.JSONBodyLimit <= 0 {
		cfg.JSONBodyLimit = DefaultJSONBodyLimit
	}
	if cfg.UploadLimit <= 0 {
		cfg.UploadLimit = DefaultConfig().UploadLimit
	}
	if cfg.CSRFTokenTTL <= 0 {
		cfg.CSRFTokenTTL = DefaultConfig().CSRFTokenTTL
	}
	if options.Now == nil {
		options.Now = time.Now
	}
	if options.Logger == nil {
		options.Logger = slog.New(slog.DiscardHandler)
	}
	redactor := options.Redactor
	if redactor == nil {
		redactor = conservativeRedactor{}
	}
	respond := func(c *gin.Context, status int, code, message string, details any) {
		writeFailure(c, status, ErrorCode(code), message, details, redactor)
	}
	csrf := webmiddleware.NewCSRFManager(cfg.CSRFTokenTTL, options.Now)

	engine := gin.New()
	group := engine.Group(APIPrefix)
	group.Use(
		webmiddleware.ResponseRedaction(redactor),
		webmiddleware.RequestID(RequestIDHeader),
		webmiddleware.SecurityHeaders(),
		webmiddleware.AccessLog(options.Logger, redactor, RequestIDHeader, options.Now),
		webmiddleware.Recovery(respond),
		webmiddleware.LoopbackSameOrigin(cfg.Authority, respond),
		webmiddleware.BodyLimits(cfg.JSONBodyLimit, cfg.UploadLimit, respond),
		csrf.Protect(csrfHeader, csrfCookieName, respond),
	)
	group.GET("/csrf", csrf.Bootstrap(csrfCookieName, func(c *gin.Context, token string) {
		writeSuccess(c, http.StatusOK, map[string]any{"csrf_token": token}, Meta{}, redactor)
	}))
	// 显式占住整个 v1 preflight 面，确保 Gin 不会在进入安全 group 前直接 404。
	group.OPTIONS("/*path", func(c *gin.Context) {
		writeFailure(c, http.StatusForbidden, CodeForbidden, "request is not allowed", nil, redactor)
	})
	if register != nil {
		register(group)
	}
	return engine
}
