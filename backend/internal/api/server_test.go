package api

import (
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/BitCoinOffical/SimpleLoader/internal/api/handlers"
	"github.com/BitCoinOffical/SimpleLoader/internal/api/middleware"
	"go.uber.org/zap"
)

func TestHealthEndpoint(t *testing.T) {
	logger := zap.NewNop()
	h, err := handlers.NewHandlers(logger, "http://egress-proxy:3128")
	if err != nil {
		t.Fatal(err)
	}

	server, err := NewServer(h, ServerConfig{
		Address:         ":8080",
		ShutdownTimeout: time.Second,
		Limiter:         middleware.DefaultClientLimiterConfig(),
	}, logger)
	if err != nil {
		t.Fatal(err)
	}

	response := httptest.NewRecorder()
	request := httptest.NewRequest(http.MethodGet, "/healthz", nil)
	server.engine.ServeHTTP(response, request)

	if response.Code != http.StatusOK {
		t.Fatalf("health status = %d, want %d; body=%s", response.Code, http.StatusOK, response.Body.String())
	}
	if response.Body.String() != `{"status":"ok"}` {
		t.Fatalf("health response = %q", response.Body.String())
	}
}

func TestNewServerRejectsMissingLogger(t *testing.T) {
	h, err := handlers.NewHandlers(zap.NewNop(), "http://egress-proxy:3128")
	if err != nil {
		t.Fatal(err)
	}
	_, err = NewServer(h, ServerConfig{
		Address: ":8080",
		Limiter: middleware.DefaultClientLimiterConfig(),
	}, nil)
	if err == nil {
		t.Fatal("NewServer accepted a nil logger")
	}
}

func TestFragmentPreviewRouteIsRegistered(t *testing.T) {
	logger := zap.NewNop()
	h, err := handlers.NewHandlers(logger, "http://egress-proxy:3128")
	if err != nil {
		t.Fatal(err)
	}
	server, err := NewServer(h, ServerConfig{
		Address:         ":8080",
		ShutdownTimeout: time.Second,
		Limiter:         middleware.DefaultClientLimiterConfig(),
	}, logger)
	if err != nil {
		t.Fatal(err)
	}
	request := httptest.NewRequest(http.MethodOptions, "/api/v1/video/preview", nil)
	response := httptest.NewRecorder()
	server.engine.ServeHTTP(response, request)
	if response.Code == http.StatusNotFound {
		t.Fatal("fragment preview route is not registered")
	}
}
