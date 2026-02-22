package store

import (
	"context"
	"encoding/json"
	"strings"

	"github.com/google/uuid"
)

type AuditEventInput struct {
	ActorType   string
	ActorUserID *uuid.UUID
	EventName   string
	EntityType  string
	EntityID    *uuid.UUID
	RequestID   string
	IPAddress   string
	UserAgent   string
	Metadata    map[string]any
}

func (s *Store) InsertAuditEvent(ctx context.Context, input AuditEventInput) error {
	actorType := strings.ToUpper(strings.TrimSpace(input.ActorType))
	if actorType == "" {
		actorType = "SYSTEM"
	}
	eventName := strings.TrimSpace(input.EventName)
	if eventName == "" {
		eventName = "HTTP_REQUEST"
	}
	entityType := strings.TrimSpace(input.EntityType)
	if entityType == "" {
		entityType = "http_request"
	}
	requestID := strings.TrimSpace(input.RequestID)
	ipAddress := strings.TrimSpace(input.IPAddress)
	userAgent := strings.TrimSpace(input.UserAgent)

	metadata := input.Metadata
	if metadata == nil {
		metadata = map[string]any{}
	}
	payload, err := json.Marshal(metadata)
	if err != nil {
		return err
	}

	_, err = s.db.ExecContext(
		ctx,
		`INSERT INTO audit_events (
			actor_type,
			actor_user_id,
			event_name,
			entity_type,
			entity_id,
			request_id,
			ip_address,
			user_agent,
			metadata
		) VALUES (
			$1::audit_actor_type,
			$2,
			$3,
			$4,
			$5,
			NULLIF($6, ''),
			NULLIF($7, '')::inet,
			NULLIF($8, ''),
			$9::jsonb
		)`,
		actorType,
		input.ActorUserID,
		eventName,
		entityType,
		input.EntityID,
		requestID,
		ipAddress,
		userAgent,
		string(payload),
	)
	return err
}
