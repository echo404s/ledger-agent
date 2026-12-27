package router

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gin-gonic/gin"

	"github.com/echo404/ledger-agent/internal/handler"
)

type readyStub struct{}

func (readyStub) Check(context.Context) error { return nil }

func TestHealthRoutesAreBound(t *testing.T) {
	gin.SetMode(gin.TestMode)
	engine := New(Dependencies{
		Health: handler.NewHealthHandler("test-version", readyStub{}),
	})

	for _, path := range []string{"/livez", "/healthz"} {
		recorder := httptest.NewRecorder()
		engine.ServeHTTP(recorder, httptest.NewRequest(http.MethodGet, path, nil))
		if recorder.Code != http.StatusOK {
			t.Errorf("GET %s status = %d, want %d", path, recorder.Code, http.StatusOK)
		}
	}
}
