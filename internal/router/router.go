// Package router owns HTTP middleware, route registration, and endpoint
// binding. It contains no business logic or response handling.
package router

import (
	"github.com/gin-gonic/gin"

	"github.com/echo404/ledger-agent/internal/handler"
	"github.com/echo404/ledger-agent/internal/response"
)

// Dependencies are the HTTP handlers bound by the router.
type Dependencies struct {
	Health *handler.HealthHandler
	Ledger *handler.LedgerHandler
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
	engine.POST("/api/v1/actions/manual", dependencies.Ledger.CreateManualEntry)
	engine.POST("/api/v1/actions/:id/confirm", dependencies.Ledger.ConfirmAction)
	engine.POST("/api/v1/actions/:id/cancel", dependencies.Ledger.CancelAction)
	engine.POST("/api/v1/entries/:id/reverse", dependencies.Ledger.RequestEntryReversal)
	engine.POST("/api/v1/entries/:id/correct", dependencies.Ledger.RequestEntryCorrection)
	engine.GET("/api/v1/entries", dependencies.Ledger.ListEntries)
	engine.GET("/api/v1/reports/categories", dependencies.Ledger.PeriodCategoryReport)
	return engine
}
