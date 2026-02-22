package server

import (
	"context"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"

	"github.com/your-org/nikkahify-admin-api/internal/auth"
	"github.com/your-org/nikkahify-admin-api/internal/config"
	"github.com/your-org/nikkahify-admin-api/internal/store"
)

type reviewReportPayload struct {
	Status          string `json:"status"`
	ResolutionNotes string `json:"resolution_notes"`
	FreezeChat      bool   `json:"freeze_chat"`
}

type reviewVerificationPayload struct {
	Status     string `json:"status"`
	ReasonCode string `json:"reason_code"`
	ReviewNotes string `json:"review_notes"`
}

type reviewWaliAssignmentPayload struct {
	Status             string `json:"status"`
	AssignedWaliUserID string `json:"assigned_wali_user_id"`
	Notes              string `json:"notes"`
}

type moderationActionPayload struct {
	ActionType    string         `json:"action_type"`
	ReasonCode    string         `json:"reason_code"`
	Notes         string         `json:"notes"`
	TargetUserID  string         `json:"target_user_id"`
	TargetMatchID string         `json:"target_match_id"`
	TargetReportID string        `json:"target_report_id"`
	StartsAt      string         `json:"starts_at"`
	EndsAt        string         `json:"ends_at"`
	Metadata      map[string]any `json:"metadata"`
}

type reviewDataExportPayload struct {
	Status      string `json:"status"`
	ReviewNotes string `json:"review_notes"`
}

func NewRouter(cfg *config.Config, dataStore *store.Store) (*gin.Engine, error) {
	r := gin.New()
	r.Use(gin.Recovery())
	r.Use(requestAuditMiddleware(dataStore, cfg.ServiceName))

	r.GET("/health", func(c *gin.Context) {
		c.JSON(http.StatusOK, gin.H{"status": "ok", "service": cfg.ServiceName, "env": cfg.Environment})
	})

	requireAuth := func(c *gin.Context) { c.Next() }
	requireRoles := func(_ ...string) gin.HandlerFunc {
		return func(c *gin.Context) { c.Next() }
	}

	if cfg.AuthEnabled {
		authMW, err := auth.NewMiddleware(context.Background(), cfg.JWTIssuer, cfg.JWTAudience)
		if err != nil {
			return nil, fmt.Errorf("failed to initialize auth middleware: %w", err)
		}
		requireAuth = authMW.RequireAuth()
		requireRoles = auth.RequireRoles
	}

	admin := r.Group("/v1/admin")
	admin.GET("/health", func(c *gin.Context) {
		c.JSON(http.StatusOK, gin.H{"status": "ok"})
	})

	protected := admin.Group("")
	protected.Use(requireAuth)
	protected.Use(requireRoles("ADMIN", "SUPER_ADMIN", "ADMIN_MODERATOR", "ADMIN_VERIFIER", "ADMIN_VIEWER"))

	protected.GET("/me", func(c *gin.Context) {
		claims, ok := auth.ClaimsFromContext(c)
		if !ok || claims == nil {
			c.JSON(http.StatusOK, gin.H{"authenticated": false})
			return
		}
		c.JSON(http.StatusOK, gin.H{
			"authenticated": true,
			"sub":           claims.Subject,
			"email":         claims.Email,
			"roles":         claims.Roles,
		})
	})

	protected.GET("/reports", func(c *gin.Context) {
		status := strings.TrimSpace(c.Query("status"))
		limit := parseLimit(c.Query("limit"), 50)

		items, err := dataStore.ListReports(c.Request.Context(), status, limit)
		if err != nil {
			c.JSON(http.StatusInternalServerError, gin.H{"error": "failed to fetch reports"})
			return
		}
		c.JSON(http.StatusOK, gin.H{"items": items})
	})
	protected.POST("/reports/:report_id/review", func(c *gin.Context) {
		reportID, err := uuid.Parse(strings.TrimSpace(c.Param("report_id")))
		if err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"error": "invalid report_id"})
			return
		}

		var payload reviewReportPayload
		if err := c.ShouldBindJSON(&payload); err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"error": "invalid payload"})
			return
		}

		adminUserID, err := subjectUserID(c)
		if err != nil {
			c.JSON(http.StatusUnauthorized, gin.H{"error": err.Error()})
			return
		}

		status := strings.ToUpper(strings.TrimSpace(payload.Status))
		switch status {
		case "UNDER_REVIEW", "RESOLVED", "DISMISSED":
		default:
			c.JSON(http.StatusBadRequest, gin.H{"error": "status must be UNDER_REVIEW, RESOLVED, or DISMISSED"})
			return
		}

		item, err := dataStore.ResolveReport(
			c.Request.Context(),
			reportID,
			status,
			strings.TrimSpace(payload.ResolutionNotes),
			adminUserID,
			payload.FreezeChat,
		)
		if err != nil {
			if err == store.ErrNotFound {
				c.JSON(http.StatusNotFound, gin.H{"error": "report not found"})
				return
			}
			c.JSON(http.StatusInternalServerError, gin.H{"error": "failed to review report"})
			return
		}
		c.JSON(http.StatusOK, gin.H{"item": item})
	})

	protected.GET("/verifications", func(c *gin.Context) {
		status := strings.TrimSpace(c.Query("status"))
		limit := parseLimit(c.Query("limit"), 50)

		items, err := dataStore.ListVerificationQueue(c.Request.Context(), status, limit)
		if err != nil {
			c.JSON(http.StatusInternalServerError, gin.H{"error": "failed to fetch verification queue"})
			return
		}
		c.JSON(http.StatusOK, gin.H{"items": items})
	})
	protected.POST("/verifications/:case_id/review", func(c *gin.Context) {
		caseID, err := uuid.Parse(strings.TrimSpace(c.Param("case_id")))
		if err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"error": "invalid case_id"})
			return
		}

		var payload reviewVerificationPayload
		if err := c.ShouldBindJSON(&payload); err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"error": "invalid payload"})
			return
		}

		adminUserID, err := subjectUserID(c)
		if err != nil {
			c.JSON(http.StatusUnauthorized, gin.H{"error": err.Error()})
			return
		}

		status := strings.ToUpper(strings.TrimSpace(payload.Status))
		switch status {
		case "IN_REVIEW", "APPROVED", "REJECTED", "EXPIRED":
		default:
			c.JSON(http.StatusBadRequest, gin.H{"error": "status must be IN_REVIEW, APPROVED, REJECTED, or EXPIRED"})
			return
		}

		item, err := dataStore.ReviewVerificationCase(
			c.Request.Context(),
			caseID,
			status,
			strings.TrimSpace(payload.ReasonCode),
			strings.TrimSpace(payload.ReviewNotes),
			adminUserID,
		)
		if err != nil {
			if err == store.ErrNotFound {
				c.JSON(http.StatusNotFound, gin.H{"error": "verification case not found"})
				return
			}
			c.JSON(http.StatusInternalServerError, gin.H{"error": "failed to review verification case"})
			return
		}
		c.JSON(http.StatusOK, gin.H{"item": item})
	})

	protected.GET("/wali-requests", func(c *gin.Context) {
		status := strings.TrimSpace(c.Query("status"))
		limit := parseLimit(c.Query("limit"), 50)
		items, err := dataStore.ListWaliAssignmentRequests(c.Request.Context(), status, limit)
		if err != nil {
			c.JSON(http.StatusInternalServerError, gin.H{"error": "failed to fetch wali assignment requests"})
			return
		}
		c.JSON(http.StatusOK, gin.H{"items": items})
	})

	protected.GET("/wali-candidates", func(c *gin.Context) {
		limit := parseLimit(c.Query("limit"), 50)
		items, err := dataStore.ListWaliCandidates(c.Request.Context(), limit)
		if err != nil {
			c.JSON(http.StatusInternalServerError, gin.H{"error": "failed to fetch wali candidates"})
			return
		}
		c.JSON(http.StatusOK, gin.H{"items": items})
	})

	protected.POST("/wali-requests/:request_id/review", func(c *gin.Context) {
		requestID, err := uuid.Parse(strings.TrimSpace(c.Param("request_id")))
		if err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"error": "invalid request_id"})
			return
		}

		var payload reviewWaliAssignmentPayload
		if err := c.ShouldBindJSON(&payload); err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"error": "invalid payload"})
			return
		}

		adminUserID, err := subjectUserID(c)
		if err != nil {
			c.JSON(http.StatusUnauthorized, gin.H{"error": err.Error()})
			return
		}

		assignedWaliUserID, err := parseOptionalUUID(payload.AssignedWaliUserID)
		if err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"error": "invalid assigned_wali_user_id"})
			return
		}

		item, err := dataStore.ReviewWaliAssignmentRequest(
			c.Request.Context(),
			requestID,
			strings.ToUpper(strings.TrimSpace(payload.Status)),
			assignedWaliUserID,
			strings.TrimSpace(payload.Notes),
			adminUserID,
		)
		if err != nil {
			if err == store.ErrNotFound {
				c.JSON(http.StatusNotFound, gin.H{"error": "request not found or not reviewable"})
				return
			}
			c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
			return
		}

		c.JSON(http.StatusOK, gin.H{"item": item})
	})

	protected.POST("/actions", func(c *gin.Context) {
		var payload moderationActionPayload
		if err := c.ShouldBindJSON(&payload); err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"error": "invalid payload"})
			return
		}

		actionType := strings.ToUpper(strings.TrimSpace(payload.ActionType))
		reasonCode := strings.TrimSpace(payload.ReasonCode)
		if actionType == "" || reasonCode == "" {
			c.JSON(http.StatusBadRequest, gin.H{"error": "action_type and reason_code are required"})
			return
		}
		switch actionType {
		case "WARN", "SUSPEND_TEMP", "BAN_PERM", "FORCE_UNMATCH", "FREEZE_CHAT", "UNFREEZE_CHAT", "RESTRICT_FEATURE":
		default:
			c.JSON(http.StatusBadRequest, gin.H{"error": "unsupported action_type"})
			return
		}

		adminUserID, err := subjectUserID(c)
		if err != nil {
			c.JSON(http.StatusUnauthorized, gin.H{"error": err.Error()})
			return
		}

		targetUserID, err := parseOptionalUUID(payload.TargetUserID)
		if err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"error": "invalid target_user_id"})
			return
		}
		targetMatchID, err := parseOptionalUUID(payload.TargetMatchID)
		if err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"error": "invalid target_match_id"})
			return
		}
		targetReportID, err := parseOptionalUUID(payload.TargetReportID)
		if err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"error": "invalid target_report_id"})
			return
		}

		startsAt, err := parseOptionalTime(payload.StartsAt)
		if err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"error": "invalid starts_at; expected RFC3339"})
			return
		}
		endsAt, err := parseOptionalTime(payload.EndsAt)
		if err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"error": "invalid ends_at; expected RFC3339"})
			return
		}

		item, err := dataStore.ApplyModerationAction(c.Request.Context(), store.ApplyModerationActionInput{
			AdminUserID:    adminUserID,
			ActionType:     actionType,
			ReasonCode:     reasonCode,
			Notes:          strings.TrimSpace(payload.Notes),
			TargetUserID:   targetUserID,
			TargetMatchID:  targetMatchID,
			TargetReportID: targetReportID,
			StartsAt:       startsAt,
			EndsAt:         endsAt,
			Metadata:       payload.Metadata,
		})
		if err != nil {
			if strings.Contains(strings.ToLower(err.Error()), "required") {
				c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
				return
			}
			c.JSON(http.StatusInternalServerError, gin.H{"error": "failed to apply moderation action"})
			return
		}

		c.JSON(http.StatusCreated, gin.H{"item": item})
	})

	protected.GET("/data-export-requests", func(c *gin.Context) {
		status := strings.TrimSpace(c.Query("status"))
		limit := parseLimit(c.Query("limit"), 50)

		items, err := dataStore.ListDataExportRequests(c.Request.Context(), status, limit)
		if err != nil {
			c.JSON(http.StatusInternalServerError, gin.H{"error": "failed to fetch data export requests"})
			return
		}
		c.JSON(http.StatusOK, gin.H{"items": items})
	})

	protected.POST("/data-export-requests/:record_id/review", func(c *gin.Context) {
		recordID, err := uuid.Parse(strings.TrimSpace(c.Param("record_id")))
		if err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"error": "invalid record_id"})
			return
		}

		var payload reviewDataExportPayload
		if err := c.ShouldBindJSON(&payload); err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"error": "invalid payload"})
			return
		}

		adminUserID, err := subjectUserID(c)
		if err != nil {
			c.JSON(http.StatusUnauthorized, gin.H{"error": err.Error()})
			return
		}

		item, err := dataStore.ReviewDataExportRequest(
			c.Request.Context(),
			recordID,
			payload.Status,
			payload.ReviewNotes,
			adminUserID,
		)
		if err != nil {
			if err == store.ErrNotFound {
				c.JSON(http.StatusNotFound, gin.H{"error": "data export request not found or already reviewed"})
				return
			}
			if strings.Contains(strings.ToLower(err.Error()), "status must be") {
				c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
				return
			}
			c.JSON(http.StatusInternalServerError, gin.H{"error": "failed to review data export request"})
			return
		}
		c.JSON(http.StatusOK, gin.H{"item": item})
	})

	return r, nil
}

func subjectUserID(c *gin.Context) (uuid.UUID, error) {
	claims, ok := auth.ClaimsFromContext(c)
	if !ok || claims == nil {
		return uuid.Nil, fmt.Errorf("missing auth claims")
	}
	userID, err := uuid.Parse(strings.TrimSpace(claims.Subject))
	if err != nil {
		return uuid.Nil, fmt.Errorf("token subject must be a UUID")
	}
	return userID, nil
}

func parseOptionalUUID(value string) (*uuid.UUID, error) {
	trimmed := strings.TrimSpace(value)
	if trimmed == "" {
		return nil, nil
	}
	parsed, err := uuid.Parse(trimmed)
	if err != nil {
		return nil, err
	}
	return &parsed, nil
}

func parseLimit(raw string, fallback int) int {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return fallback
	}
	parsed, err := strconv.Atoi(trimmed)
	if err != nil {
		return fallback
	}
	if parsed <= 0 {
		return fallback
	}
	if parsed > 200 {
		return 200
	}
	return parsed
}

func parseOptionalTime(value string) (*time.Time, error) {
	trimmed := strings.TrimSpace(value)
	if trimmed == "" {
		return nil, nil
	}
	parsed, err := time.Parse(time.RFC3339, trimmed)
	if err != nil {
		return nil, err
	}
	return &parsed, nil
}
