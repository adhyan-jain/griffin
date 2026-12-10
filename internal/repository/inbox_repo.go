package repository

import (
	"context"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/griffin/core/internal/database"
	"github.com/griffin/core/internal/domain"
)

// InboxRepository persists and queries OAuth tokens, synchronized email threads, and assessments.
type InboxRepository struct {
	pool database.Querier
}

// NewInboxRepository constructs an InboxRepository.
func NewInboxRepository(pool database.Querier) *InboxRepository {
	return &InboxRepository{pool: pool}
}

// StoreEmailMessage persists a synchronized message into email_threads.
func (r *InboxRepository) StoreEmailMessage(ctx context.Context, userID uuid.UUID, msg *domain.EmailMessage) error {
	query := `
		INSERT INTO email_threads (user_id, thread_id, message_id, sender, recipient, subject, snippet, body_text, has_attachments, received_at, created_at)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, NOW())
		ON CONFLICT (user_id, message_id)
		DO UPDATE SET
			snippet = EXCLUDED.snippet,
			body_text = EXCLUDED.body_text,
			has_attachments = EXCLUDED.has_attachments`
	hasAttach := len(msg.Attachments) > 0
	_, err := r.pool.Exec(ctx, query,
		userID,
		msg.ThreadID,
		msg.ID,
		msg.Sender,
		msg.Recipient,
		msg.Subject,
		msg.Snippet,
		msg.BodyText,
		hasAttach,
		msg.ReceivedAt,
	)
	if err != nil {
		return fmt.Errorf("store email message: %w", err)
	}
	return nil
}

// CreateAssessment stores an extracted recruiter technical assessment.
func (r *InboxRepository) CreateAssessment(ctx context.Context, a *domain.AssessmentRecord) error {
	return createAssessment(ctx, r.pool, a)
}

func createAssessment(ctx context.Context, q database.Querier, a *domain.AssessmentRecord) error {
	query := `
		INSERT INTO assessments (user_id, company, platform, role, test_url, deadline, status, inbound_event_id, created_at, updated_at)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, NOW(), NOW())
		ON CONFLICT (inbound_event_id) WHERE inbound_event_id IS NOT NULL
		DO UPDATE SET inbound_event_id=EXCLUDED.inbound_event_id
		RETURNING id, created_at, updated_at`
	return q.QueryRow(ctx, query,
		a.UserID,
		a.Company,
		a.Platform,
		a.Role,
		a.TestURL,
		a.Deadline,
		string(a.Status),
		a.InboundEventID,
	).Scan(&a.ID, &a.CreatedAt, &a.UpdatedAt)
}

// CreateAssessmentFromEvent atomically upserts an email-derived inbound event
// and its assessment so a retry cannot leave duplicate or unlinked records.
func (r *InboxRepository) CreateAssessmentFromEvent(ctx context.Context, ev *domain.InboundEvent, a *domain.AssessmentRecord) error {
	tx, err := r.pool.Begin(ctx)
	if err != nil {
		return fmt.Errorf("begin gmail assessment transaction: %w", err)
	}
	defer tx.Rollback(ctx)
	if err := upsertInboundEvent(ctx, tx, ev); err != nil {
		return err
	}
	a.InboundEventID = &ev.ID
	if err := createAssessment(ctx, tx, a); err != nil {
		return fmt.Errorf("persist assessment: %w", err)
	}
	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("commit gmail assessment transaction: %w", err)
	}
	return nil
}

// ListActiveAssessments returns pending assessments due at or before the given deadline cutoff.
func (r *InboxRepository) ListActiveAssessments(ctx context.Context, userID uuid.UUID, dueBefore *time.Time) ([]*domain.AssessmentRecord, error) {
	query := `
		SELECT id, user_id, company, platform, role, test_url, deadline, status, inbound_event_id, created_at, updated_at
		FROM assessments
		WHERE user_id = $1 AND status = 'pending'
		ORDER BY deadline ASC NULLS LAST
		LIMIT 50`
	rows, err := r.pool.Query(ctx, query, userID)
	if err != nil {
		return nil, fmt.Errorf("list active assessments: %w", err)
	}
	defer rows.Close()

	var out []*domain.AssessmentRecord
	for rows.Next() {
		a := &domain.AssessmentRecord{}
		var status string
		if err := rows.Scan(
			&a.ID,
			&a.UserID,
			&a.Company,
			&a.Platform,
			&a.Role,
			&a.TestURL,
			&a.Deadline,
			&status,
			&a.InboundEventID,
			&a.CreatedAt,
			&a.UpdatedAt,
		); err != nil {
			return nil, fmt.Errorf("scan assessment: %w", err)
		}
		a.Status = domain.AssessmentStatus(status)
		if dueBefore != nil && a.Deadline != nil && a.Deadline.After(*dueBefore) {
			continue
		}
		out = append(out, a)
	}
	return out, rows.Err()
}
