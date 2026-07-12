package middleware

import (
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"net/http"
	"sync"
	"time"

	"github.com/gin-gonic/gin"
)

type csrfEntry struct {
	tokenHash [sha256.Size]byte
	expiresAt time.Time
}

type CSRFManager struct {
	mu     sync.Mutex
	tokens map[[sha256.Size]byte]csrfEntry
	ttl    time.Duration
	now    func() time.Time
}

func NewCSRFManager(ttl time.Duration, now func() time.Time) *CSRFManager {
	return &CSRFManager{tokens: make(map[[sha256.Size]byte]csrfEntry), ttl: ttl, now: now}
}

func (m *CSRFManager) Bootstrap(cookieName string, write func(*gin.Context, string)) gin.HandlerFunc {
	return func(c *gin.Context) {
		session := secureToken()
		token := secureToken()
		now := m.now()
		key := sha256.Sum256([]byte(session))
		m.mu.Lock()
		m.pruneLocked(now)
		m.tokens[key] = csrfEntry{tokenHash: sha256.Sum256([]byte(token)), expiresAt: now.Add(m.ttl)}
		m.mu.Unlock()

		http.SetCookie(c.Writer, &http.Cookie{
			Name: cookieName, Value: session, Path: "/api/v1", MaxAge: int(m.ttl.Seconds()),
			HttpOnly: true, Secure: c.Request.TLS != nil, SameSite: http.SameSiteStrictMode,
		})
		write(c, token)
	}
}

func (m *CSRFManager) Protect(header, cookieName string, respond ErrorResponder) gin.HandlerFunc {
	return func(c *gin.Context) {
		if c.Request.Method == http.MethodGet || c.Request.Method == http.MethodHead {
			c.Next()
			return
		}
		// Browser mutations must positively prove same-origin; absence is not accepted.
		if c.GetHeader("Origin") == "" {
			abort(c, respond, http.StatusForbidden, "CSRF_INVALID", "CSRF validation failed")
			return
		}
		cookie, err := c.Request.Cookie(cookieName)
		if err != nil || !m.valid(cookie.Value, c.GetHeader(header)) {
			abort(c, respond, http.StatusForbidden, "CSRF_INVALID", "CSRF validation failed")
			return
		}
		c.Next()
	}
}

func (m *CSRFManager) valid(session, token string) bool {
	if session == "" || token == "" {
		return false
	}
	now := m.now()
	key := sha256.Sum256([]byte(session))
	want := sha256.Sum256([]byte(token))
	m.mu.Lock()
	defer m.mu.Unlock()
	m.pruneLocked(now)
	entry, ok := m.tokens[key]
	return ok && now.Before(entry.expiresAt) && subtle.ConstantTimeCompare(entry.tokenHash[:], want[:]) == 1
}

func (m *CSRFManager) pruneLocked(now time.Time) {
	for key, entry := range m.tokens {
		if !now.Before(entry.expiresAt) {
			delete(m.tokens, key)
		}
	}
}

func secureToken() string {
	var raw [32]byte
	if _, err := rand.Read(raw[:]); err != nil {
		panic("webapi: secure CSRF token generation failed")
	}
	return base64.RawURLEncoding.EncodeToString(raw[:])
}
