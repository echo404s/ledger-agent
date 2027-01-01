// Package router owns HTTP middleware, route registration, and endpoint
// binding. It contains no business logic or response handling.
package router

import (
	"github.com/gin-gonic/gin"

	"github.com/echo404/ledger-agent/internal/handler"
	"github.com/echo404/ledger-agent/internal/response"
	"github.com/echo404/ledger-agent/web"
)

// Dependencies are the HTTP handlers bound by the router.
type Dependencies struct {
	Health *handler.HealthHandler
	Ledger *handler.LedgerHandler
	Auth   *handler.AuthHandler
	Agent  *handler.AgentHandler
}

// New builds the HTTP routing table.
func New(dependencies Dependencies) *gin.Engine {
	engine := gin.New()
	_ = engine.SetTrustedProxies(nil)
	engine.Use(gin.CustomRecovery(func(c *gin.Context, _ any) {
		response.Fail(c, response.CodeInternalError, "")
		c.Abort()
	}))
	engine.HandleMethodNotAllowed = true
	engine.NoRoute(func(c *gin.Context) {
		response.Fail(c, response.CodeRouteNotFound, "")
	})
	engine.NoMethod(func(c *gin.Context) {
		response.Fail(c, response.CodeMethodNotAllowed, "")
	})

	engine.GET("/livez", dependencies.Health.Live)
	engine.GET("/healthz", dependencies.Health.Ready)
	web.Register(engine)

	engine.POST("/api/v1/auth/login", dependencies.Auth.Login)
	engine.POST("/api/v1/auth/logout", dependencies.Auth.Logout)
	protected := engine.Group("/api/v1")
	protected.Use(dependencies.Auth.RequireAuth)
	protected.GET("/auth/me", dependencies.Auth.Me)
	protected.GET("/meta", dependencies.Auth.Metadata)
	protected.POST("/actions/manual", dependencies.Ledger.CreateManualEntry)
	protected.GET("/actions/pending", dependencies.Ledger.GetPendingAction)
	protected.GET("/actions/:id", dependencies.Ledger.GetAction)
	protected.POST("/actions/:id/confirm", dependencies.Ledger.ConfirmAction)
	protected.POST("/actions/:id/cancel", dependencies.Ledger.CancelAction)
	protected.POST("/entries/:id/reverse", dependencies.Ledger.RequestEntryReversal)
	protected.POST("/entries/:id/correct", dependencies.Ledger.RequestEntryCorrection)
	protected.GET("/entries", dependencies.Ledger.ListEntries)
	protected.GET("/reports/categories", dependencies.Ledger.PeriodCategoryReport)
	protected.POST("/agent/messages", dependencies.Agent.SendMessage)
	return engine
}
