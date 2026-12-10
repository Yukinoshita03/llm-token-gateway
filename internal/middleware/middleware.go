package middleware

import (
	"crypto/rand"
	"encoding/hex"
	"log/slog"
	"net/http"
	"runtime/debug"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
)

const (
	RequestIDHeader = "X-Request-ID"
	RequestIDKey    = "request_id"
)

func RequestID() gin.HandlerFunc {
	return func(c *gin.Context) {
		reqId := strings.TrimSpace(c.GetHeader(RequestIDHeader))
		if reqId == "" {
			var b [16]byte
			_, _ = rand.Read(b[:])
			reqId = hex.EncodeToString(b[:])
		}
		c.Set(RequestIDKey, reqId)
		c.Header(RequestIDHeader, reqId)
		c.Next()
	}
}
func AccessLog() gin.HandlerFunc {
	return func(c *gin.Context) {
		start := time.Now()
		path := c.Request.URL.Path
		rawQuery := c.Request.URL.RawQuery

		c.Next()

		slog.Info("http_request",
			"request_id", GetRequestID(c),
			"method", c.Request.Method,
			"path", path,
			"query", rawQuery,
			"status", c.Writer.Status(),
			"latency_ms", time.Since(start).Milliseconds(),
			"client_ip", c.ClientIP(),
		)
	}
}
func Recovery() gin.HandlerFunc {
	return func(c *gin.Context) {
		defer func() {
			if r := recover(); r != nil {
				reqID := GetRequestID(c)
				slog.Error("panic_recovered",
					"request_id", reqID,
					"method", c.Request.Method,
					"path", c.Request.URL.Path,
					"panic", r,
					"stack", string(debug.Stack()),
				)
				if !c.Writer.Written() {
					c.AbortWithStatusJSON(http.StatusInternalServerError, gin.H{
						"error":      "internal server error",
						"request_id": reqID,
					})
				} else {
					c.Abort()
				}
			}
		}()

		c.Next()
	}
}
func GetRequestID(c *gin.Context) string {
	return c.GetString(RequestIDKey)
}
