// Package router owns HTTP middleware, route registration, and endpoint
// binding. It contains no business logic or response handling.
package router

import (
	"github.com/gin-gonic/gin"

	"github.com/echo404/ledger-agent/internal/handler"
)

// Dependencies are the HTTP handlers bound by the router.
type Dependencies struct {
	Health *handler.HealthHandler
}

// New builds the HTTP routing table.
func New(dependencies Dependencies) *gin.Engine {
	engine := gin.New()
	_ = engine.SetTrustedProxies(nil)
	engine.Use(gin.Recovery())

	engine.GET("/livez", dependencies.Health.Live)
	engine.GET("/healthz", dependencies.Health.Ready)
	return engine
}
