package middleware

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
)

func TestSecurityHeaders(t *testing.T) {
	gin.SetMode(gin.TestMode)
	engine := gin.New()
	engine.Use(SecurityHeaders())
	engine.GET("/", func(c *gin.Context) {
		c.Status(http.StatusNoContent)
	})

	request := httptest.NewRequest(http.MethodGet, "/", nil)
	response := httptest.NewRecorder()
	engine.ServeHTTP(response, request)

	checks := map[string]string{
		"X-Content-Type-Options": "nosniff",
		"X-Frame-Options":        "DENY",
		"Referrer-Policy":        "no-referrer",
		"Cache-Control":          "no-store",
	}
	for key, expected := range checks {
		if got := response.Header().Get(key); got != expected {
			t.Fatalf("header %s = %q, want %q", key, got, expected)
		}
	}
}

func TestRequestLimits(t *testing.T) {
	gin.SetMode(gin.TestMode)
	engine := gin.New()
	engine.Use(RequestLimits())
	engine.Any("/*path", func(c *gin.Context) {
		c.Status(http.StatusNoContent)
	})

	tests := []struct {
		name       string
		method     string
		uri        string
		contentLen int64
		transfer   []string
		body       string
		wantStatus int
	}{
		{name: "empty GET", method: http.MethodGet, uri: "/", wantStatus: http.StatusNoContent},
		{name: "large URI", method: http.MethodGet, uri: "/" + strings.Repeat("a", 4096), wantStatus: http.StatusRequestURITooLong},
		{name: "fixed body rejected", method: http.MethodPost, uri: "/", contentLen: 1, body: "x", wantStatus: http.StatusRequestEntityTooLarge},
		{name: "chunked body rejected", method: http.MethodPost, uri: "/", transfer: []string{"chunked"}, body: "x", wantStatus: http.StatusRequestEntityTooLarge},
		{name: "unknown length body rejected", method: http.MethodPost, uri: "/", contentLen: -1, body: "x", wantStatus: http.StatusRequestEntityTooLarge},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			request := httptest.NewRequest(tt.method, tt.uri, strings.NewReader(tt.body))
			if tt.body == "" {
				request.Body = http.NoBody
			}
			request.ContentLength = tt.contentLen
			request.TransferEncoding = tt.transfer
			response := httptest.NewRecorder()
			engine.ServeHTTP(response, request)
			if response.Code != tt.wantStatus {
				t.Fatalf("status = %d, want %d", response.Code, tt.wantStatus)
			}
		})
	}
}

func TestRequestLimitsAllowsLongerBatchDownloadURI(t *testing.T) {
	gin.SetMode(gin.TestMode)
	engine := gin.New()
	engine.Use(RequestLimits())
	engine.Any("/*path", func(c *gin.Context) {
		c.Status(http.StatusNoContent)
	})

	request := httptest.NewRequest(http.MethodGet, "/api/v1/video/download-all?items="+strings.Repeat("a", 5000), nil)
	response := httptest.NewRecorder()
	engine.ServeHTTP(response, request)
	if response.Code != http.StatusNoContent {
		t.Fatalf("status = %d, want %d", response.Code, http.StatusNoContent)
	}
}

func TestRequestLimitsRejectsOversizedBatchDownloadURI(t *testing.T) {
	gin.SetMode(gin.TestMode)
	engine := gin.New()
	engine.Use(RequestLimits())
	engine.Any("/*path", func(c *gin.Context) {
		c.Status(http.StatusNoContent)
	})

	request := httptest.NewRequest(http.MethodGet, "/api/v1/video/download-all?items="+strings.Repeat("a", 17<<10), nil)
	response := httptest.NewRecorder()
	engine.ServeHTTP(response, request)
	if response.Code != http.StatusRequestURITooLong {
		t.Fatalf("status = %d, want %d", response.Code, http.StatusRequestURITooLong)
	}
}
