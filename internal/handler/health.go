// Package handler translates HTTP requests and responses. It delegates
// business decisions to service interfaces and contains no persistence code.
package handler

import (
	"context"
	"net/http"

	"github.com/gin-gonic/gin"
)

// HealthService is the application capability used by HealthHandler.
type HealthService interface {
	Check(ctx context.Context) error
}

// HealthHandler exposes liveness and readiness endpoints.
type HealthHandler struct {
	version string
	health  HealthService
}

// NewHealthHandler constructs the HTTP handler for health endpoints.
func NewHealthHandler(version string, health HealthService) *HealthHandler {
	return &HealthHandler{version: version, health: health}
}

// Live reports that the process can serve requests and does not depend on
// external systems.
func (h *HealthHandler) Live(c *gin.Context) {
	c.Header("Cache-Control", "no-store")
	c.JSON(http.StatusOK, liveResponse{Status: "ok"})
}

// Ready reports whether dependencies required to serve traffic are healthy.
// Internal dependency errors are deliberately not exposed to the client.
func (h *HealthHandler) Ready(c *gin.Context) {
	c.Header("Cache-Control", "no-store")
	response := healthResponse{
		Version: h.version,
		Checks:  map[string]string{"database": "ok"},
	}
	if h.health == nil || h.health.Check(c.Request.Context()) != nil {
		response.Status = "unavailable"
		response.Checks["database"] = "unavailable"
		c.JSON(http.StatusServiceUnavailable, response)
		return
	}
	response.Status = "ok"
	c.JSON(http.StatusOK, response)
}

type liveResponse struct {
	Status string `json:"status"`
}

type healthResponse struct {
	Status  string            `json:"status"`
	Version string            `json:"version"`
	Checks  map[string]string `json:"checks"`
}
