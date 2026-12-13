package middleware

import (
	"net/http"

	"github.com/gin-gonic/gin"
)

func SecurityHeaders() gin.HandlerFunc {
	return func(c *gin.Context) {
		c.Header("X-Content-Type-Options", "nosniff")
		c.Header("X-Frame-Options", "DENY")
		c.Header("Referrer-Policy", "no-referrer")
		c.Header("Cache-Control", "no-store")
		c.Next()
	}
}

func RequestLimits() gin.HandlerFunc {
	return func(c *gin.Context) {
		maxURIBytes := 4096
		if c.Request.URL.Path == "/api/v1/video/download-all" {
			maxURIBytes = 16 << 10
		}
		if len(c.Request.RequestURI) > maxURIBytes {
			c.AbortWithStatusJSON(http.StatusRequestURITooLong, gin.H{"error": "request URI too long"})
			return
		}
		if c.Request.ContentLength > 0 || c.Request.ContentLength < 0 || len(c.Request.TransferEncoding) > 0 || (c.Request.Body != nil && c.Request.Body != http.NoBody) {
			c.AbortWithStatusJSON(http.StatusRequestEntityTooLarge, gin.H{"error": "request body is not supported"})
			return
		}
		c.Next()
	}
}
