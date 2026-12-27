package httpapi

import (
	"context"
	"net/http"

	"github.com/gin-gonic/gin"
)

// ReadinessChecker reports whether a required dependency is available.
type ReadinessChecker interface {
	Check(ctx context.Context) error
}

// Options contains the dependencies needed by the HTTP layer.
type Options struct {
	Version   string
	Readiness ReadinessChecker
}

// NewRouter builds the HTTP handler tree. It has no global mutable state
// beyond Gin's mode setting configured by the caller.
func NewRouter(opts Options) *gin.Engine {
	router := gin.New()
	_ = router.SetTrustedProxies(nil)
	router.Use(gin.Recovery())

	router.GET("/livez", liveHandler)
	router.GET("/healthz", healthHandler(opts.Version, opts.Readiness))
	return router
}

func liveHandler(c *gin.Context) {
	c.Header("Cache-Control", "no-store")
	c.JSON(http.StatusOK, gin.H{"status": "ok"})
}

func healthHandler(version string, readiness ReadinessChecker) gin.HandlerFunc {
	return func(c *gin.Context) {
		c.Header("Cache-Control", "no-store")
		response := healthResponse{
			Version: version,
			Checks:  map[string]string{"database": "ok"},
		}
		if readiness == nil || readiness.Check(c.Request.Context()) != nil {
			response.Status = "unavailable"
			response.Checks["database"] = "unavailable"
			c.JSON(http.StatusServiceUnavailable, response)
			return
		}
		response.Status = "ok"
		c.JSON(http.StatusOK, response)
	}
}

type healthResponse struct {
	Status  string            `json:"status"`
	Version string            `json:"version"`
	Checks  map[string]string `json:"checks"`
}
