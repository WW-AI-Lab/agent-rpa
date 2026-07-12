package middleware

import (
	"net"
	"net/http"
	"net/url"
	"strings"

	"github.com/gin-gonic/gin"
)

func SecurityHeaders() gin.HandlerFunc {
	return func(c *gin.Context) {
		h := c.Writer.Header()
		h.Set("Content-Security-Policy", "default-src 'none'; frame-ancestors 'none'; base-uri 'none'; form-action 'self'")
		h.Set("X-Frame-Options", "DENY")
		h.Set("Referrer-Policy", "no-referrer")
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("Cache-Control", "no-store")
		c.Next()
	}
}

// LoopbackSameOrigin 不信任 X-Forwarded-*。v1 没有反向代理信任模型，来源
// 与 authority 均以 daemon 直接接受的连接为准。
func LoopbackSameOrigin(authority string, respond ErrorResponder) gin.HandlerFunc {
	return func(c *gin.Context) {
		if !remoteIsLoopback(c.Request.RemoteAddr) || !allowedAuthority(c.Request.Host, authority) {
			abort(c, respond, http.StatusForbidden, "FORBIDDEN", "request is not allowed")
			return
		}
		origin := c.GetHeader("Origin")
		if origin != "" && !sameOrigin(origin, c.Request) {
			abort(c, respond, http.StatusForbidden, "FORBIDDEN", "request is not allowed")
			return
		}
		// 管理面没有 CORS。即使 preflight 声称同源也不应产生 CORS 响应。
		if c.Request.Method == http.MethodOptions {
			abort(c, respond, http.StatusForbidden, "FORBIDDEN", "request is not allowed")
			return
		}
		c.Next()
	}
}

func remoteIsLoopback(remote string) bool {
	host, _, err := net.SplitHostPort(remote)
	if err != nil {
		host = remote
	}
	host = strings.Trim(host, "[]")
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

func allowedAuthority(requestHost, configured string) bool {
	reqHost, reqPort, ok := splitAuthority(requestHost)
	if !ok || !loopbackHost(reqHost) {
		return false
	}
	if configured == "" {
		return true
	}
	cfgHost, cfgPort, ok := splitAuthority(configured)
	if !ok || cfgPort != reqPort {
		return false
	}
	// An unspecified listen host means any loopback spelling at the bound port.
	if cfgHost == "" || cfgHost == "0.0.0.0" || cfgHost == "::" {
		return true
	}
	return canonicalHost(cfgHost) == canonicalHost(reqHost)
}

func splitAuthority(authority string) (host, port string, ok bool) {
	if strings.ContainsAny(authority, "@/?#\\") {
		return "", "", false
	}
	host, port, err := net.SplitHostPort(authority)
	if err != nil || port == "" {
		return "", "", false
	}
	return strings.Trim(host, "[]"), port, true
}

func loopbackHost(host string) bool {
	if strings.EqualFold(host, "localhost") {
		return true
	}
	ip := net.ParseIP(strings.Trim(host, "[]"))
	return ip != nil && ip.IsLoopback()
}

func canonicalHost(host string) string {
	if strings.EqualFold(host, "localhost") {
		return "localhost"
	}
	if ip := net.ParseIP(strings.Trim(host, "[]")); ip != nil {
		return ip.String()
	}
	return strings.ToLower(host)
}

func sameOrigin(raw string, r *http.Request) bool {
	u, err := url.Parse(raw)
	if err != nil || u.User != nil || u.Path != "" || u.RawQuery != "" || u.Fragment != "" {
		return false
	}
	wantScheme := "http"
	if r.TLS != nil {
		wantScheme = "https"
	}
	return strings.EqualFold(u.Scheme, wantScheme) && authoritiesEqual(u.Host, r.Host)
}

func authoritiesEqual(a, b string) bool {
	ah, ap, ok := splitAuthority(a)
	if !ok {
		return false
	}
	bh, bp, ok := splitAuthority(b)
	return ok && ap == bp && canonicalHost(ah) == canonicalHost(bh)
}
