package middleware

import (
	"net/http"
	"regexp"
	"strconv"

	"github.com/gin-gonic/gin"
)

var receiptID = regexp.MustCompile("^[a-f0-9]{24}$")

// Native browser downloads have no JS completion callback. Send a short-lived
// per-click receipt with the response headers. No URL or user data is stored.
func DownloadReceipt() gin.HandlerFunc {
	return func(c *gin.Context) {
		switch c.FullPath() {
		case "/api/v1/video/download", "/api/v1/video/download-all":
			if id := c.Query("receipt"); receiptID.MatchString(id) {
				c.Writer = &receiptWriter{ResponseWriter: c.Writer, name: "sl_" + id}
			}
		}
		c.Next()
	}
}

type receiptWriter struct {
	gin.ResponseWriter
	name          string
	failed        bool
	failureStatus int
}

func (w *receiptWriter) report(status int) {
	value := strconv.Itoa(status)
	if status == 429 {
		if n, err := strconv.Atoi(w.Header().Get("Retry-After")); err == nil && n > 0 {
			value += "." + strconv.Itoa(n)
		}
	}
	http.SetCookie(w.ResponseWriter, &http.Cookie{Name: w.name, Value: value, Path: "/", MaxAge: 180, SameSite: http.SameSiteStrictMode})
}

func (w *receiptWriter) WriteHeader(status int) {
	if w.Written() {
		return
	}
	if status >= 400 {
		// A download link would save the JSON error as a file. The ordinary API
		// (without a receipt) keeps the original status and JSON body.
		w.report(status)
		w.failed = true
		w.failureStatus = status
		w.Header().Del("Content-Disposition")
		w.Header().Del("Content-Length")
		w.ResponseWriter.WriteHeader(http.StatusNoContent)
		w.ResponseWriter.WriteHeaderNow()
		return
	}
	w.ResponseWriter.WriteHeader(status)
}
func (w *receiptWriter) Write(p []byte) (int, error) {
	if w.failed {
		return len(p), nil
	}
	if !w.Written() {
		w.report(w.Status())
	}
	return w.ResponseWriter.Write(p)
}
func (w *receiptWriter) WriteString(s string) (int, error) {
	return w.Write([]byte(s))
}
