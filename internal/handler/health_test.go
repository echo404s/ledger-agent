package handler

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

type healthServiceStub struct {
	err   error
	calls int
}

func (s *healthServiceStub) Check(context.Context) error {
	s.calls++
	return s.err
}

func testHandler(h *HealthHandler, method, path string) *httptest.ResponseRecorder {
	gin.SetMode(gin.TestMode)
	engine := gin.New()
	engine.GET("/livez", h.Live)
	engine.GET("/healthz", h.Ready)
	recorder := httptest.NewRecorder()
	engine.ServeHTTP(recorder, httptest.NewRequest(method, path, nil))
	return recorder
}

func TestHealthHandlerReady(t *testing.T) {
	service := &healthServiceStub{}
	handler := NewHealthHandler("test-version", service)
	recorder := testHandler(handler, http.MethodGet, "/healthz")

	if recorder.Code != http.StatusOK {
		t.Fatalf("status = %d, want %d", recorder.Code, http.StatusOK)
	}
	var body healthResponse
	if err := json.Unmarshal(recorder.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	if body.Status != "ok" || body.Version != "test-version" || body.Checks["database"] != "ok" {
		t.Fatalf("unexpected response: %+v", body)
	}
	if service.calls != 1 {
		t.Fatalf("service calls = %d, want 1", service.calls)
	}
	if got := recorder.Header().Get("Cache-Control"); got != "no-store" {
		t.Fatalf("Cache-Control = %q, want no-store", got)
	}
}

func TestHealthHandlerDatabaseUnavailable(t *testing.T) {
	service := &healthServiceStub{err: errors.New("database offline")}
	handler := NewHealthHandler("test-version", service)
	recorder := testHandler(handler, http.MethodGet, "/healthz")

	if recorder.Code != http.StatusServiceUnavailable {
		t.Fatalf("status = %d, want %d", recorder.Code, http.StatusServiceUnavailable)
	}
	var body healthResponse
	if err := json.Unmarshal(recorder.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	if body.Status != "unavailable" || body.Checks["database"] != "unavailable" {
		t.Fatalf("unexpected response: %+v", body)
	}
	if strings.Contains(recorder.Body.String(), "database offline") {
		t.Fatalf("internal error detail leaked: %s", recorder.Body.String())
	}
}

func TestHealthHandlerLivenessDoesNotCallService(t *testing.T) {
	service := &healthServiceStub{err: errors.New("offline")}
	handler := NewHealthHandler("test-version", service)
	recorder := testHandler(handler, http.MethodGet, "/livez")

	if recorder.Code != http.StatusOK {
		t.Fatalf("status = %d, want %d", recorder.Code, http.StatusOK)
	}
	if service.calls != 0 {
		t.Fatalf("liveness called readiness service %d times", service.calls)
	}
}
