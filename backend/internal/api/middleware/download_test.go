package middleware

import (
	"net/http/httptest"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
)

func TestReceiptReportsStartAndSuppressesErrorAttachment(t *testing.T) {
	gin.SetMode(gin.TestMode)
	const path = "/api/v1/video/download"
	const id = "0123456789abcdef01234567"
	for _, tc := range []struct {
		query            string
		status, expected int
		cookie           string
	}{
		{"?receipt=" + id, 200, 200, "200"},
		{"?receipt=" + id, 502, 204, "502"},
		{"?receipt=" + id, 429, 204, "429"},
		{"", 502, 502, ""},
		{"?receipt=invalid", 429, 429, ""},
	} {
		r := gin.New()
		r.GET(path, DownloadReceipt(), func(c *gin.Context) {
			if tc.status != 200 {
				c.AbortWithStatusJSON(tc.status, gin.H{"error": "unavailable"})
				return
			}
			c.Header("Content-Disposition", "attachment")
			_, _ = c.Writer.Write([]byte("media"))
		})
		w := httptest.NewRecorder()
		r.ServeHTTP(w, httptest.NewRequest("GET", path+tc.query, nil))
		if w.Code != tc.expected || (w.Body.Len() == 0) != (tc.expected == 204) {
			t.Fatalf("status=%d body=%s", w.Code, w.Body.String())
		}
		cookies := w.Result().Cookies()
		if tc.cookie == "" {
			if len(cookies) != 0 {
				t.Fatal("unexpected cookie")
			}
			continue
		}
		if len(cookies) != 1 || cookies[0].Name != "sl_"+id || cookies[0].Value != tc.cookie {
			t.Fatal(cookies)
		}
	}
}

func TestBrowserDownloadWaitsForSlot(t *testing.T) {
	gin.SetMode(gin.TestMode)
	cfg := DefaultClientLimiterConfig()
	cfg.MaxConcurrentGlobal = 1
	l, _ := NewClientLimiterWithConfig(cfg)
	if !l.TryAcquire("192.0.2.2", time.Now()) {
		t.Fatal("initial slot")
	}
	time.AfterFunc(50*time.Millisecond, func() { l.Release("192.0.2.2") })
	r := gin.New()
	const path = "/api/v1/video/download"
	r.GET(path, DownloadReceipt(), l.Middleware(), func(c *gin.Context) { c.String(200, "ok") })
	w := httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest("GET", path+"?receipt=0123456789abcdef01234567", nil))
	if w.Code != 200 || w.Body.String() != "ok" || len(l.waiting) != 0 {
		t.Fatalf("status=%d body=%s", w.Code, w.Body.String())
	}
}
