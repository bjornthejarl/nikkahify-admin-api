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
	_ "github.com/jackc/pgx/v5/stdlib"
)

var ErrNotFound = errors.New("not found")

type Store struct {
	db *sql.DB
}

type ReportSummary struct {
	ID             uuid.UUID
	MatchID        uuid.UUID
	ChatID         sql.NullString
	ReporterUserID uuid.UUID
	ReportedUserID uuid.UUID
	ReasonCode     string
	Status         string
	CreatedAt      time.Time
}

type VerificationSummary struct {
	CaseID           uuid.UUID
	UserID           uuid.UUID
	UserRole         string
	VerificationType string
	Status           string
	RiskScore        int
	LivenessAttempts int
	SubmittedAt      time.Time
}

type WaliAssignmentRequestSummary struct {
	ID                 uuid.UUID
	WomanUserID        uuid.UUID
	Status             string
	RequestNotes       sql.NullString
	AssignedWaliUserID sql.NullString
	CreatedAt          time.Time
	UpdatedAt          time.Time
	ResolvedAt         sql.NullTime
}

type WaliCandidate struct {
	UserID    uuid.UUID
	Email     string
	FirstName string
}

type ReviewedReport struct {
	ID           uuid.UUID
	Status       string
	ResolvedAt   sql.NullTime
	ResolvedByID sql.NullString
}

type ReviewedVerification struct {
	CaseID            uuid.UUID
	Status            string
	ReviewReasonCode  sql.NullString
	ReviewNotes       sql.NullString
	ReviewedByAdminID sql.NullString
	ReviewedAt        sql.NullTime
}

type ReviewedWaliAssignment struct {
	ID                 uuid.UUID
	Status             string
	AssignedWaliUserID sql.NullString
	ResolvedAt         sql.NullTime
	UpdatedAt          time.Time
}

type ApplyModerationActionInput struct {
	AdminUserID   uuid.UUID
	ActionType    string
	ReasonCode    string
	Notes         string
	TargetUserID  *uuid.UUID
	TargetMatchID *uuid.UUID
	TargetReportID *uuid.UUID
	StartsAt      *time.Time
	EndsAt        *time.Time
	Metadata      map[string]any
}

type AppliedModerationAction struct {
	ModerationActionID uuid.UUID
	AdminActionLogID   uuid.UUID
	ActionType         string
	CreatedAt          time.Time
}

func New(databaseURL string) (*Store, error) {
	db, err := sql.Open("pgx", databaseURL)
	if err != nil {
		return nil, fmt.Errorf("open database: %w", err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := db.PingContext(ctx); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("ping database: %w", err)
	}

	return &Store{db: db}, nil
}

func (s *Store) Close() error {
	if s == nil || s.db == nil {
		return nil
	}
	return s.db.Close()
}

func (s *Store) ListReports(ctx context.Context, status string, limit int) ([]ReportSummary, error) {
	if limit <= 0 || limit > 200 {
		limit = 50
	}

	base := `
	SELECT id, match_id, chat_id::text, reporter_user_id, reported_user_id, reason_code, status::text, created_at
	FROM reports`
	args := []any{}
	if status != "" {
		base += " WHERE status::text = $1"
		args = append(args, strings.ToUpper(strings.TrimSpace(status)))
	}
	base += " ORDER BY created_at DESC LIMIT $" + fmt.Sprintf("%d", len(args)+1)
	args = append(args, limit)

	rows, err := s.db.QueryContext(ctx, base, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	items := []ReportSummary{}
	for rows.Next() {
		var item ReportSummary
		if err := rows.Scan(
			&item.ID,
			&item.MatchID,
			&item.ChatID,
			&item.ReporterUserID,
			&item.ReportedUserID,
			&item.ReasonCode,
			&item.Status,
			&item.CreatedAt,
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

func (s *Store) ResolveReport(
	ctx context.Context,
	reportID uuid.UUID,
	newStatus string,
	resolutionNotes string,
	adminUserID uuid.UUID,
	freezeChat bool,
) (*ReviewedReport, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback() }()

	statusNorm := strings.ToUpper(strings.TrimSpace(newStatus))
	const q = `
	UPDATE reports
	SET
	  status = $2::report_status,
	  resolved_at = CASE WHEN $2 IN ('RESOLVED','DISMISSED') THEN NOW() ELSE NULL END,
	  resolved_by_admin_user_id = CASE WHEN $2 IN ('RESOLVED','DISMISSED') THEN $3 ELSE NULL END,
	  resolution_notes = NULLIF($4, ''),
	  updated_at = NOW()
	WHERE id = $1
	RETURNING id, status::text, resolved_at, resolved_by_admin_user_id::text, chat_id::text`

	var item ReviewedReport
	var chatID sql.NullString
	err = tx.QueryRowContext(ctx, q, reportID, statusNorm, adminUserID, resolutionNotes).Scan(
		&item.ID,
		&item.Status,
		&item.ResolvedAt,
		&item.ResolvedByID,
		&chatID,
	)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, ErrNotFound
		}
		return nil, err
	}

	if freezeChat && chatID.Valid {
		if _, err := tx.ExecContext(
			ctx,
			`UPDATE match_chats
			 SET state = 'FROZEN',
			     frozen_by_admin_user_id = $2,
			     frozen_reason = 'report-review',
			     updated_at = NOW()
			 WHERE id::text = $1`,
			chatID.String,
			adminUserID,
		); err != nil {
			return nil, err
		}
	}

	if chatID.Valid {
		if _, err := tx.ExecContext(
			ctx,
			`INSERT INTO match_chat_participants (
				id,
				chat_id,
				user_id,
				participant_role,
				can_send,
				joined_at,
				added_by_user_id
			) VALUES (
				gen_random_uuid(),
				$1::uuid,
				$2,
				'ADMIN_OBSERVER',
				FALSE,
				NOW(),
				$2
			)
			ON CONFLICT (chat_id, user_id)
			DO UPDATE SET
			  participant_role = 'ADMIN_OBSERVER',
			  can_send = FALSE,
			  left_at = NULL`,
			chatID.String,
			adminUserID,
		); err != nil {
			return nil, err
		}
	}

	if _, err := tx.ExecContext(
		ctx,
		`INSERT INTO admin_action_logs (
			admin_user_id, action_name, reason_code, target_report_id, metadata
		) VALUES ($1, 'REPORT_REVIEW', 'REPORT_REVIEW', $2, $3::jsonb)`,
		adminUserID,
		reportID,
		fmt.Sprintf(`{"status":"%s","freeze_chat":%t}`, statusNorm, freezeChat),
	); err != nil {
		return nil, err
	}

	if err := tx.Commit(); err != nil {
		return nil, err
	}
	return &item, nil
}

func (s *Store) ListVerificationQueue(ctx context.Context, status string, limit int) ([]VerificationSummary, error) {
	if limit <= 0 || limit > 200 {
		limit = 50
	}

	base := `
	SELECT vc.id, vc.user_id, u.role::text, vc.verification_type::text, vc.status::text,
	       vc.risk_score, vc.liveness_attempts, vc.submitted_at
	FROM verification_cases vc
	JOIN users u ON u.id = vc.user_id`

	args := []any{}
	if status != "" {
		base += " WHERE vc.status::text = $1"
		args = append(args, strings.ToUpper(strings.TrimSpace(status)))
	} else {
		base += " WHERE vc.status IN ('PENDING', 'IN_REVIEW')"
	}

	base += " ORDER BY vc.submitted_at ASC LIMIT $" + fmt.Sprintf("%d", len(args)+1)
	args = append(args, limit)

	rows, err := s.db.QueryContext(ctx, base, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	items := []VerificationSummary{}
	for rows.Next() {
		var item VerificationSummary
		if err := rows.Scan(
			&item.CaseID,
			&item.UserID,
			&item.UserRole,
			&item.VerificationType,
			&item.Status,
			&item.RiskScore,
			&item.LivenessAttempts,
			&item.SubmittedAt,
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

func (s *Store) ListWaliAssignmentRequests(ctx context.Context, status string, limit int) ([]WaliAssignmentRequestSummary, error) {
	if limit <= 0 || limit > 200 {
		limit = 50
	}

	base := `
	SELECT
	  id,
	  woman_user_id,
	  status::text,
	  request_notes,
	  assigned_wali_user_id::text,
	  created_at,
	  updated_at,
	  resolved_at
	FROM wali_assignment_requests`

	args := []any{}
	if status != "" {
		base += " WHERE status::text = $1"
		args = append(args, strings.ToUpper(strings.TrimSpace(status)))
	}
	base += " ORDER BY created_at ASC LIMIT $" + fmt.Sprintf("%d", len(args)+1)
	args = append(args, limit)

	rows, err := s.db.QueryContext(ctx, base, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	items := []WaliAssignmentRequestSummary{}
	for rows.Next() {
		var item WaliAssignmentRequestSummary
		if err := rows.Scan(
			&item.ID,
			&item.WomanUserID,
			&item.Status,
			&item.RequestNotes,
			&item.AssignedWaliUserID,
			&item.CreatedAt,
			&item.UpdatedAt,
			&item.ResolvedAt,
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

func (s *Store) ListWaliCandidates(ctx context.Context, limit int) ([]WaliCandidate, error) {
	if limit <= 0 || limit > 200 {
		limit = 50
	}

	const q = `
	SELECT id, email::text, first_name
	FROM users
	WHERE role = 'WALI'
	  AND status = 'ACTIVE'
	  AND deleted_at IS NULL
	ORDER BY created_at DESC
	LIMIT $1`

	rows, err := s.db.QueryContext(ctx, q, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	items := []WaliCandidate{}
	for rows.Next() {
		var item WaliCandidate
		if err := rows.Scan(&item.UserID, &item.Email, &item.FirstName); err != nil {
			return nil, err
		}
		items = append(items, item)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return items, nil
}

func (s *Store) ReviewWaliAssignmentRequest(
	ctx context.Context,
	requestID uuid.UUID,
	status string,
	assignedWaliUserID *uuid.UUID,
	notes string,
	adminUserID uuid.UUID,
) (*ReviewedWaliAssignment, error) {
	statusNorm := strings.ToUpper(strings.TrimSpace(status))
	switch statusNorm {
	case "UNDER_REVIEW", "APPROVED", "REJECTED", "CANCELED":
	default:
		return nil, fmt.Errorf("invalid status")
	}
	if statusNorm == "APPROVED" && assignedWaliUserID == nil {
		return nil, fmt.Errorf("assigned_wali_user_id is required when approving")
	}

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback() }()

	const updateQ = `
	UPDATE wali_assignment_requests
	SET
	  status = $2::request_status,
	  request_notes = CASE
	    WHEN NULLIF($3, '') IS NULL THEN request_notes
	    ELSE NULLIF($3, '')
	  END,
	  assigned_wali_user_id = CASE
	    WHEN $4 IS NULL THEN assigned_wali_user_id
	    ELSE $4
	  END,
	  reviewed_by_admin_user_id = $5,
	  updated_at = NOW(),
	  resolved_at = CASE
	    WHEN $2 IN ('APPROVED','REJECTED','CANCELED') THEN NOW()
	    ELSE NULL
	  END
	WHERE id = $1
	  AND status IN ('OPEN', 'UNDER_REVIEW')
	RETURNING id, woman_user_id, status::text, assigned_wali_user_id::text, resolved_at, updated_at`

	var item ReviewedWaliAssignment
	var womanUserID uuid.UUID
	if err := tx.QueryRowContext(
		ctx,
		updateQ,
		requestID,
		statusNorm,
		notes,
		assignedWaliUserID,
		adminUserID,
	).Scan(
		&item.ID,
		&womanUserID,
		&item.Status,
		&item.AssignedWaliUserID,
		&item.ResolvedAt,
		&item.UpdatedAt,
	); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, ErrNotFound
		}
		return nil, err
	}

	if statusNorm == "APPROVED" && assignedWaliUserID != nil {
		if _, err := tx.ExecContext(
			ctx,
			`UPDATE wali_links
			 SET is_primary = FALSE,
			     link_status = 'REVOKED',
			     revoked_at = NOW(),
			     revoked_by_admin_user_id = $2
			 WHERE woman_user_id = $1
			   AND link_status = 'ACTIVE'
			   AND is_primary = TRUE`,
			womanUserID,
			adminUserID,
		); err != nil {
			return nil, err
		}

		if _, err := tx.ExecContext(
			ctx,
			`INSERT INTO wali_links (
			   woman_user_id,
			   wali_user_id,
			   link_status,
			   is_primary,
			   approved_by_admin_user_id
			 ) VALUES ($1, $2, 'ACTIVE', TRUE, $3)
			 ON CONFLICT (woman_user_id, wali_user_id)
			 DO UPDATE SET
			   link_status = 'ACTIVE',
			   is_primary = TRUE,
			   approved_by_admin_user_id = EXCLUDED.approved_by_admin_user_id,
			   revoked_at = NULL,
			   revoked_by_admin_user_id = NULL`,
			womanUserID,
			*assignedWaliUserID,
			adminUserID,
		); err != nil {
			return nil, err
		}
	}

	metadata := map[string]any{
		"status": statusNorm,
	}
	if assignedWaliUserID != nil {
		metadata["assigned_wali_user_id"] = assignedWaliUserID.String()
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
			'WALI_ASSIGNMENT_REVIEW',
			'WALI_ASSIGNMENT_REVIEW',
			$2,
			$3::jsonb
		)`,
		adminUserID,
		womanUserID,
		string(payload),
	); err != nil {
		return nil, err
	}

	if err := tx.Commit(); err != nil {
		return nil, err
	}
	return &item, nil
}

func (s *Store) ReviewVerificationCase(
	ctx context.Context,
	caseID uuid.UUID,
	newStatus string,
	reasonCode string,
	reviewNotes string,
	adminUserID uuid.UUID,
) (*ReviewedVerification, error) {
	statusNorm := strings.ToUpper(strings.TrimSpace(newStatus))
	const q = `
	UPDATE verification_cases
	SET
	  status = $2::verification_status,
	  review_reason_code = NULLIF($3, ''),
	  review_notes = NULLIF($4, ''),
	  reviewed_by_admin_user_id = $5,
	  reviewed_at = NOW(),
	  updated_at = NOW()
	WHERE id = $1
	RETURNING id, status::text, review_reason_code, review_notes, reviewed_by_admin_user_id::text, reviewed_at`

	var item ReviewedVerification
	err := s.db.QueryRowContext(ctx, q, caseID, statusNorm, reasonCode, reviewNotes, adminUserID).Scan(
		&item.CaseID,
		&item.Status,
		&item.ReviewReasonCode,
		&item.ReviewNotes,
		&item.ReviewedByAdminID,
		&item.ReviewedAt,
	)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, ErrNotFound
		}
		return nil, err
	}

	_, _ = s.db.ExecContext(
		ctx,
		`INSERT INTO admin_action_logs (
			admin_user_id, action_name, reason_code, metadata
		) VALUES ($1, 'VERIFICATION_REVIEW', $2, $3::jsonb)`,
		adminUserID,
		"VERIFICATION_REVIEW",
		fmt.Sprintf(`{"case_id":"%s","status":"%s"}`, caseID.String(), statusNorm),
	)

	return &item, nil
}

func (s *Store) ApplyModerationAction(ctx context.Context, input ApplyModerationActionInput) (*AppliedModerationAction, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback() }()

	actionType := strings.ToUpper(strings.TrimSpace(input.ActionType))
	reasonCode := strings.TrimSpace(input.ReasonCode)
	if actionType == "" || reasonCode == "" {
		return nil, fmt.Errorf("action_type and reason_code are required")
	}

	var moderationID uuid.UUID
	err = tx.QueryRowContext(
		ctx,
		`INSERT INTO moderation_actions (
			id, action_type, admin_user_id, target_user_id, target_match_id, target_report_id,
			reason_code, notes, starts_at, ends_at, created_at
		) VALUES (
			gen_random_uuid(), $1::moderation_action_type, $2, $3, $4, $5,
			$6, NULLIF($7, ''), $8, $9, NOW()
		)
		RETURNING id`,
		actionType,
		input.AdminUserID,
		input.TargetUserID,
		input.TargetMatchID,
		input.TargetReportID,
		reasonCode,
		input.Notes,
		input.StartsAt,
		input.EndsAt,
	).Scan(&moderationID)
	if err != nil {
		return nil, err
	}

	switch actionType {
	case "WARN":
		// Log-only moderation action.
	case "SUSPEND_TEMP":
		if input.TargetUserID == nil {
			return nil, fmt.Errorf("target_user_id required for SUSPEND_TEMP")
		}
		if _, err := tx.ExecContext(
			ctx,
			`UPDATE users SET status = 'SUSPENDED', updated_at = NOW() WHERE id = $1`,
			*input.TargetUserID,
		); err != nil {
			return nil, err
		}
	case "BAN_PERM":
		if input.TargetUserID == nil {
			return nil, fmt.Errorf("target_user_id required for BAN_PERM")
		}
		if _, err := tx.ExecContext(
			ctx,
			`UPDATE users SET status = 'BANNED', updated_at = NOW() WHERE id = $1`,
			*input.TargetUserID,
		); err != nil {
			return nil, err
		}
	case "FORCE_UNMATCH":
		if input.TargetMatchID == nil {
			return nil, fmt.Errorf("target_match_id required for FORCE_UNMATCH")
		}
		if _, err := tx.ExecContext(
			ctx,
			`UPDATE matches
			 SET state = 'UNMATCHED', unmatched_at = NOW(), updated_at = NOW()
			 WHERE id = $1 AND state <> 'UNMATCHED'`,
			*input.TargetMatchID,
		); err != nil {
			return nil, err
		}
	case "FREEZE_CHAT":
		if input.TargetMatchID == nil {
			return nil, fmt.Errorf("target_match_id required for FREEZE_CHAT")
		}
		if _, err := tx.ExecContext(
			ctx,
			`UPDATE match_chats
			 SET state = 'FROZEN',
			     frozen_by_admin_user_id = $2,
			     frozen_reason = NULLIF($3, ''),
			     updated_at = NOW()
			 WHERE match_id = $1`,
			*input.TargetMatchID,
			input.AdminUserID,
			input.Notes,
		); err != nil {
			return nil, err
		}
	case "UNFREEZE_CHAT":
		if input.TargetMatchID == nil {
			return nil, fmt.Errorf("target_match_id required for UNFREEZE_CHAT")
		}
		if _, err := tx.ExecContext(
			ctx,
			`UPDATE match_chats
			 SET state = 'ACTIVE',
			     frozen_by_admin_user_id = NULL,
			     frozen_reason = NULL,
			     updated_at = NOW()
			 WHERE match_id = $1`,
			*input.TargetMatchID,
		); err != nil {
			return nil, err
		}
	case "RESTRICT_FEATURE":
		// Handled through entitlement toggles in a later pass.
	default:
		return nil, fmt.Errorf("unsupported action_type: %s", actionType)
	}

	metadata := input.Metadata
	if metadata == nil {
		metadata = map[string]any{}
	}
	payload, err := json.Marshal(metadata)
	if err != nil {
		return nil, err
	}

	var adminLogID uuid.UUID
	var createdAt time.Time
	err = tx.QueryRowContext(
		ctx,
		`INSERT INTO admin_action_logs (
			id, admin_user_id, action_name, reason_code, target_user_id, target_match_id, target_report_id, metadata, created_at
		) VALUES (
			gen_random_uuid(), $1, $2, $3, $4, $5, $6, $7::jsonb, NOW()
		)
		RETURNING id, created_at`,
		input.AdminUserID,
		actionType,
		reasonCode,
		input.TargetUserID,
		input.TargetMatchID,
		input.TargetReportID,
		string(payload),
	).Scan(&adminLogID, &createdAt)
	if err != nil {
		return nil, err
	}

	if err := tx.Commit(); err != nil {
		return nil, err
	}

	return &AppliedModerationAction{
		ModerationActionID: moderationID,
		AdminActionLogID:   adminLogID,
		ActionType:         actionType,
		CreatedAt:          createdAt,
	}, nil
}
