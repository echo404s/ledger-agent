package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
)

type readinessStub struct {
	err error
}

func (s readinessStub) Check(context.Context) error { return s.err }

func TestHealthzHealthy(t *testing.T) {
	gin.SetMode(gin.TestMode)
	router := NewRouter(Options{Version: "test-version", Readiness: readinessStub{}})
	req := httptest.NewRequest(http.MethodGet, "/healthz", nil)
	rec := httptest.NewRecorder()

	router.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want %d", rec.Code, http.StatusOK)
	}
	var body healthResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	if body.Status != "ok" || body.Version != "test-version" || body.Checks["database"] != "ok" {
		t.Fatalf("unexpected response: %+v", body)
	}
	if got := rec.Header().Get("Cache-Control"); got != "no-store" {
		t.Fatalf("Cache-Control = %q, want no-store", got)
	}
}

func TestHealthzDatabaseUnavailable(t *testing.T) {
	gin.SetMode(gin.TestMode)
	router := NewRouter(Options{
		Version:   "test-version",
		Readiness: readinessStub{err: errors.New("database offline")},
	})
	req := httptest.NewRequest(http.MethodGet, "/healthz", nil)
	rec := httptest.NewRecorder()

	router.ServeHTTP(rec, req)

	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("status = %d, want %d", rec.Code, http.StatusServiceUnavailable)
	}
	var body healthResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	if body.Status != "unavailable" || body.Checks["database"] != "unavailable" {
		t.Fatalf("unexpected response: %+v", body)
	}
	if strings.Contains(rec.Body.String(), "database offline") {
		t.Fatalf("internal error detail leaked: %s", rec.Body.String())
	}
}

func TestLivezDoesNotDependOnDatabase(t *testing.T) {
	gin.SetMode(gin.TestMode)
	router := NewRouter(Options{Readiness: readinessStub{err: errors.New("offline")}})
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/livez", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want %d", rec.Code, http.StatusOK)
	}
}
