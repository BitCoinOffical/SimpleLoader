package middleware

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gin-gonic/gin"
	"go.uber.org/zap"
	"go.uber.org/zap/zapcore"
	"go.uber.org/zap/zaptest/observer"
)

func TestRequestLoggerRecordsRequestWithoutQuery(t *testing.T) {
	core, recorded := observer.New(zapcore.DebugLevel)
	logger := zap.New(core)
	engine := gin.New()
	engine.Use(RequestLogger(logger))
	engine.GET("/items/:id", func(c *gin.Context) {
		c.Status(http.StatusOK)
	})

	request := httptest.NewRequest(http.MethodGet, "/items/42?token=must-not-be-logged", nil)
	response := httptest.NewRecorder()
	engine.ServeHTTP(response, request)

	if response.Code != http.StatusOK {
		t.Fatalf("status = %d, want %d", response.Code, http.StatusOK)
	}
	entries := recorded.All()
	if len(entries) != 1 {
		t.Fatalf("log entry count = %d, want 1", len(entries))
	}
	fields := entries[0].ContextMap()
	if fields["method"] != http.MethodGet || fields["route"] != "/items/:id" || fmt.Sprint(fields["status"]) != fmt.Sprint(http.StatusOK) {
		t.Fatalf("unexpected request log fields: %#v", fields)
	}
	if entries[0].Message != "HTTP request" {
		t.Fatalf("message = %q", entries[0].Message)
	}
}

func TestRequestLoggerUsesWarnAndErrorLevels(t *testing.T) {
	tests := []struct {
		name      string
		status    int
		wantLevel zapcore.Level
	}{
		{name: "client error", status: http.StatusTooManyRequests, wantLevel: zapcore.WarnLevel},
		{name: "server error", status: http.StatusBadGateway, wantLevel: zapcore.ErrorLevel},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			core, recorded := observer.New(zapcore.DebugLevel)
			engine := gin.New()
			engine.Use(RequestLogger(zap.New(core)))
			engine.GET("/test", func(c *gin.Context) {
				c.Status(tt.status)
			})
			engine.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/test", nil))

			entries := recorded.All()
			if len(entries) != 1 || entries[0].Level != tt.wantLevel {
				t.Fatalf("entries = %#v, want one entry at %s", entries, tt.wantLevel)
			}
		})
	}
}

func TestRequestLoggerSkipsHealthChecks(t *testing.T) {
	core, recorded := observer.New(zapcore.DebugLevel)
	engine := gin.New()
	engine.Use(RequestLogger(zap.New(core)))
	engine.GET("/healthz", func(c *gin.Context) {
		c.Status(http.StatusOK)
	})
	engine.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/healthz", nil))

	if recorded.Len() != 0 {
		t.Fatalf("health check produced %d log entries", recorded.Len())
	}
}
