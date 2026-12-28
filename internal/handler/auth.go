package handler

import (
	"context"
	"errors"
	"net/http"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/echo404/ledger-agent/internal/domain"
	"github.com/echo404/ledger-agent/internal/response"
)

const sessionCookieName = "ledger_session"

type authContextKey struct{}

// AuthService is the authentication capability required by handlers.
type AuthService interface {
	Login(ctx context.Context, username, password string) (domain.User, string, time.Time, error)
	Authenticate(ctx context.Context, token string) (domain.User, error)
	Logout(ctx context.Context, token string) error
	Metadata(ctx context.Context, userID string) (domain.LedgerMetadata, error)
}

// AuthHandlerConfig controls browser session cookie behavior.
type AuthHandlerConfig struct {
	CookieSecure   bool
	CookieSameSite string
}

// AuthHandler exposes login, logout, current-user and metadata endpoints.
type AuthHandler struct {
	auth   AuthService
	config AuthHandlerConfig
}

// NewAuthHandler constructs the authentication handler.
func NewAuthHandler(auth AuthService, config AuthHandlerConfig) *AuthHandler {
	return &AuthHandler{auth: auth, config: config}
}

type loginRequest struct {
	Username string `json:"username"`
	Password string `json:"password"`
}

// Login verifies credentials and sets an HttpOnly session cookie.
func (h *AuthHandler) Login(c *gin.Context) {
	var request loginRequest
	if err := c.ShouldBindJSON(&request); err != nil {
		response.Fail(c, response.CodeInvalidRequest, "")
		return
	}
	user, token, expiresAt, err := h.auth.Login(c.Request.Context(), request.Username, request.Password)
	if err != nil {
		if errors.Is(err, domain.ErrInvalidCredentials) {
			response.Fail(c, response.CodeInvalidCredentials, "")
			return
		}
		response.Fail(c, response.CodeInternalError, "")
		return
	}
	maxAge := int(time.Until(expiresAt).Seconds())
	if maxAge < 1 {
		maxAge = 1
	}
	http.SetCookie(c.Writer, &http.Cookie{
		Name:     sessionCookieName,
		Value:    token,
		Path:     "/",
		Expires:  expiresAt,
		MaxAge:   maxAge,
		HttpOnly: true,
		Secure:   h.config.CookieSecure,
		SameSite: parseSameSite(h.config.CookieSameSite),
	})
	response.OK(c, gin.H{"user": user, "expires_at": expiresAt})
}

// Logout revokes the current token when present and always clears the cookie.
func (h *AuthHandler) Logout(c *gin.Context) {
	if token, err := c.Cookie(sessionCookieName); err == nil {
		if err := h.auth.Logout(c.Request.Context(), token); err != nil {
			response.Fail(c, response.CodeInternalError, "")
			return
		}
	}
	http.SetCookie(c.Writer, &http.Cookie{
		Name: sessionCookieName, Value: "", Path: "/", Expires: time.Unix(1, 0), MaxAge: -1,
		HttpOnly: true, Secure: h.config.CookieSecure, SameSite: parseSameSite(h.config.CookieSameSite),
	})
	response.OK(c, gin.H{"logged_out": true})
}

// Me returns the user attached by RequireAuth.
func (h *AuthHandler) Me(c *gin.Context) {
	user, ok := currentUser(c)
	if !ok {
		response.Fail(c, response.CodeUnauthorized, "")
		return
	}
	response.OK(c, user)
}

// Metadata returns categories, payment methods, and the manual conversation.
func (h *AuthHandler) Metadata(c *gin.Context) {
	user, ok := currentUser(c)
	if !ok {
		response.Fail(c, response.CodeUnauthorized, "")
		return
	}
	metadata, err := h.auth.Metadata(c.Request.Context(), user.ID)
	if err != nil {
		response.Fail(c, response.CodeInternalError, "")
		return
	}
	response.OK(c, metadata)
}

// RequireAuth rejects missing, expired, revoked, or unknown session cookies.
func (h *AuthHandler) RequireAuth(c *gin.Context) {
	token, err := c.Cookie(sessionCookieName)
	if err != nil || token == "" {
		response.Fail(c, response.CodeUnauthorized, "")
		c.Abort()
		return
	}
	user, err := h.auth.Authenticate(c.Request.Context(), token)
	if err != nil {
		response.Fail(c, response.CodeUnauthorized, "")
		c.Abort()
		return
	}
	c.Set("auth.user", user)
	c.Next()
}

func currentUser(c *gin.Context) (domain.User, bool) {
	value, exists := c.Get("auth.user")
	if !exists {
		return domain.User{}, false
	}
	user, ok := value.(domain.User)
	return user, ok
}

func parseSameSite(value string) http.SameSite {
	switch value {
	case "strict":
		return http.SameSiteStrictMode
	case "none":
		return http.SameSiteNoneMode
	default:
		return http.SameSiteLaxMode
	}
}
