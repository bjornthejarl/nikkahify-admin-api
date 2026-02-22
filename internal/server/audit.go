package server

import (
	"net/http"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"

	"github.com/your-org/nikkahify-admin-api/internal/auth"
	"github.com/your-org/nikkahify-admin-api/internal/store"
)

func requestAuditMiddleware(dataStore *store.Store, serviceName string) gin.HandlerFunc {
	return func(c *gin.Context) {
		requestID := strings.TrimSpace(c.GetHeader("X-Request-Id"))
		if requestID == "" {
			requestID = uuid.NewString()
		}
		c.Header("X-Request-Id", requestID)

		startedAt := time.Now()
		c.Next()

		latency := time.Since(startedAt)
		status := c.Writer.Status()
		if status == 0 {
			status = http.StatusOK
		}

		var actorUserID *uuid.UUID
		actorType := "SYSTEM"
		if claims, ok := auth.ClaimsFromContext(c); ok && claims != nil {
			if parsed, err := uuid.Parse(strings.TrimSpace(claims.Subject)); err == nil {
				actorUserID = &parsed
				actorType = "ADMIN"
			}
		}

		_ = dataStore.InsertAuditEvent(c.Request.Context(), store.AuditEventInput{
			ActorType:   actorType,
			ActorUserID: actorUserID,
			EventName:   "HTTP_REQUEST",
			EntityType:  "http_request",
			RequestID:   requestID,
			IPAddress:   c.ClientIP(),
			UserAgent:   c.Request.UserAgent(),
			Metadata: map[string]any{
				"service":      serviceName,
				"method":       c.Request.Method,
				"path":         c.FullPath(),
				"raw_path":     c.Request.URL.Path,
				"status_code":  status,
				"latency_ms":   latency.Milliseconds(),
				"error_count":  len(c.Errors),
			},
		})
	}
}
