// Package web serves the embedded mobile-first manual bookkeeping page.
package web

import (
	"embed"
	"net/http"

	"github.com/gin-gonic/gin"
)

//go:embed index.html styles.css app.js manifest.webmanifest
var assets embed.FS

// Register binds the static page and its assets. No Node build step or CDN is
// required, so the deployment works entirely offline on the local network.
func Register(engine *gin.Engine) {
	engine.GET("/", func(c *gin.Context) { serveAsset(c, "index.html", "text/html; charset=utf-8") })
	engine.GET("/styles.css", func(c *gin.Context) { serveAsset(c, "styles.css", "text/css; charset=utf-8") })
	engine.GET("/app.js", func(c *gin.Context) { serveAsset(c, "app.js", "application/javascript; charset=utf-8") })
	engine.GET("/manifest.webmanifest", func(c *gin.Context) { serveAsset(c, "manifest.webmanifest", "application/manifest+json") })
}

func serveAsset(c *gin.Context, path, contentType string) {
	body, err := assets.ReadFile(path)
	if err != nil {
		c.Status(http.StatusNotFound)
		return
	}
	c.Header("Cache-Control", "no-cache")
	c.Data(http.StatusOK, contentType, body)
}
