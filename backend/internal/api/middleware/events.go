package middleware

import (
	"net/http"
	"strconv"
	"strings"

	"github.com/BitCoinOffical/SimpleLoader/internal/metrics"
	"github.com/gin-gonic/gin"
)

func ErrorEvents() gin.HandlerFunc {
	return func(c *gin.Context) {
		defer func() {
			v := recover()
			status := c.Writer.Status()
			if w, ok := c.Writer.(*receiptWriter); ok && w.failureStatus != 0 {
				status = w.failureStatus
			}
			reason := c.GetString("event_reason")
			if c.Request.Context().Err() != nil {
				status = 499
				reason = "cancelled"
			} else if v == http.ErrAbortHandler {
				status = 502
				reason = "interrupted"
			} else if v != nil {
				status = 500
				reason = "internal"
			}
			if status >= 400 && strings.HasPrefix(c.FullPath(), "/api/v1/video/") {
				if reason == "" {
					switch status {
					case 403:
						reason = "denied"
					case 422:
						reason = "audio"
					case 429:
						reason = "limit"
					case 504:
						reason = "timeout"
					default:
						if status >= 500 {
							reason = "upstream"
						} else {
							reason = "request"
						}
					}
				}
				attempt, _ := strconv.Atoi(c.Query("try"))
				metrics.Send(c.Query("url"), strings.TrimPrefix(c.FullPath(), "/api/v1/video/"), reason, status, attempt)
			}
			if v != nil {
				panic(v)
			}
		}()
		c.Next()
	}
}
