package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"
)

type DataExportRequestSummary struct {
	ID          uuid.UUID
	UserID      uuid.UUID
	PublicID    sql.NullString
	Status      string
	CreatedAt   time.Time
	RequestedAt sql.NullTime
	ReviewedAt  sql.NullTime
	ReviewedBy  sql.NullString
	ReviewNotes sql.NullString
}

func (s *Store) ListDataExportRequests(ctx context.Context, status string, limit int) ([]DataExportRequestSummary, error) {
	if limit <= 0 || limit > 200 {
		limit = 50
	}

	base := `
	SELECT
		id,
		user_id,
		public_id,
		COALESCE(details->>'status', 'PENDING') AS status,
		created_at,
		(details->>'requested_at')::timestamptz AS requested_at,
		(details->>'reviewed_at')::timestamptz AS reviewed_at,
		NULLIF(details->>'reviewed_by', '') AS reviewed_by,
		NULLIF(details->>'review_notes', '') AS review_notes
	FROM compliance_records
	WHERE record_type = 'DATA_EXPORT_REQUEST'`

	args := []any{}
	if status != "" {
		base += " AND COALESCE(details->>'status', 'PENDING') = $1"
		args = append(args, strings.ToUpper(strings.TrimSpace(status)))
	}
	base += " ORDER BY created_at DESC LIMIT $" + fmt.Sprintf("%d", len(args)+1)
	args = append(args, limit)

	rows, err := s.db.QueryContext(ctx, base, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	items := []DataExportRequestSummary{}
	for rows.Next() {
		var item DataExportRequestSummary
		if err := rows.Scan(
			&item.ID,
			&item.UserID,
			&item.PublicID,
			&item.Status,
			&item.CreatedAt,
			&item.RequestedAt,
			&item.ReviewedAt,
			&item.ReviewedBy,
			&item.ReviewNotes,
		); err != nil {
			return nil, err
		}
		items = append(items, item)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return items, nil
}

func (s *Store) ReviewDataExportRequest(
	ctx context.Context,
	recordID uuid.UUID,
	status string,
	notes string,
	adminUserID uuid.UUID,
) (*DataExportRequestSummary, error) {
	statusNorm := strings.ToUpper(strings.TrimSpace(status))
	if statusNorm != "APPROVED" && statusNorm != "REJECTED" {
		return nil, fmt.Errorf("status must be APPROVED or REJECTED")
	}

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback() }()

	const updateQ = `
	UPDATE compliance_records
	SET
		details = COALESCE(details, '{}'::jsonb) || jsonb_build_object(
			'status', $2,
			'reviewed_at', NOW(),
			'reviewed_by', $3::text,
			'review_notes', NULLIF($4, '')
		),
		retained_until = COALESCE(retained_until, NOW() + INTERVAL '365 days')
	WHERE id = $1
	  AND record_type = 'DATA_EXPORT_REQUEST'
	  AND COALESCE(details->>'status', 'PENDING') = 'PENDING'
	RETURNING
		id,
		user_id,
		public_id,
		COALESCE(details->>'status', 'PENDING') AS status,
		created_at,
		(details->>'requested_at')::timestamptz AS requested_at,
		(details->>'reviewed_at')::timestamptz AS reviewed_at,
		NULLIF(details->>'reviewed_by', '') AS reviewed_by,
		NULLIF(details->>'review_notes', '') AS review_notes`

	var item DataExportRequestSummary
	if err := tx.QueryRowContext(ctx, updateQ, recordID, statusNorm, adminUserID, strings.TrimSpace(notes)).Scan(
		&item.ID,
		&item.UserID,
		&item.PublicID,
		&item.Status,
		&item.CreatedAt,
		&item.RequestedAt,
		&item.ReviewedAt,
		&item.ReviewedBy,
		&item.ReviewNotes,
	); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, ErrNotFound
		}
		return nil, err
	}

	metadata := map[string]any{
		"record_id": item.ID.String(),
		"status":    statusNorm,
	}
	if strings.TrimSpace(notes) != "" {
		metadata["review_notes"] = strings.TrimSpace(notes)
	}
	payload, err := json.Marshal(metadata)
	if err != nil {
		return nil, err
	}

	if _, err := tx.ExecContext(
		ctx,
		`INSERT INTO admin_action_logs (
			admin_user_id,
			action_name,
			reason_code,
			target_user_id,
			metadata
		) VALUES (
			$1,
			'DATA_EXPORT_REVIEW',
			'DATA_EXPORT_REVIEW',
			$2,
			$3::jsonb
		)`,
		adminUserID,
		item.UserID,
		string(payload),
	); err != nil {
		return nil, err
	}

	if err := tx.Commit(); err != nil {
		return nil, err
	}
	return &item, nil
}
