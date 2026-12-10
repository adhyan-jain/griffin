package repository

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/griffin/core/internal/database"
	"github.com/griffin/core/internal/domain"
)

// ApprovalRepository defines the persistence contract for approvals.
type ApprovalRepository interface {
	GetApprovalByID(ctx context.Context, id uuid.UUID) (*domain.Approval, error)
	ListApprovals(ctx context.Context, userID uuid.UUID, status *domain.ApprovalStatus) ([]*domain.Approval, error)
	RespondToApproval(ctx context.Context, id uuid.UUID, userID uuid.UUID, approved bool, reason string) (*domain.Approval, error)
	// EditPendingApproval replaces the text of a message awaiting approval. The approval is bound to a digest of
	// the exact message, so the task's action, the approval's type, summary and payload all change together.
	EditPendingApproval(ctx context.Context, id uuid.UUID, userID uuid.UUID, text string) (*domain.Approval, error)
	// UpdateApprovalPayload updates the action payload and summary of a pending approval (e.g. following AI revision).
	UpdateApprovalPayload(ctx context.Context, id uuid.UUID, userID uuid.UUID, newPayload json.RawMessage, newSummary string) (*domain.Approval, error)
	// CreateApproval records an approval request.
	CreateApproval(ctx context.Context, app *domain.Approval) error
}

// PostgresApprovalRepository implements ApprovalRepository.
type PostgresApprovalRepository struct {
	pool database.Querier
}

func NewPostgresApprovalRepository(pool database.Querier) *PostgresApprovalRepository {
	return &PostgresApprovalRepository{pool: pool}
}

func (r *PostgresApprovalRepository) GetApprovalByID(ctx context.Context, id uuid.UUID) (*domain.Approval, error) {
	query := `
		SELECT id, user_id, task_id, action_type, risk_level, summary, action_payload,
		       status, decided_by, decision_reason, decided_at, expires_at, created_at, updated_at
		FROM approvals
		WHERE id = $1
	`
	row := r.pool.QueryRow(ctx, query, id)
	var a domain.Approval
	err := row.Scan(
		&a.ID, &a.UserID, &a.TaskID, &a.ActionType, &a.RiskLevel, &a.Summary, &a.ActionPayload,
		&a.Status, &a.DecidedBy, &a.DecisionReason, &a.DecidedAt, &a.ExpiresAt, &a.CreatedAt, &a.UpdatedAt,
	)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, domain.ErrNotFound
		}
		return nil, fmt.Errorf("get approval by id: %w", err)
	}
	return &a, nil
}

func (r *PostgresApprovalRepository) ListApprovals(ctx context.Context, userID uuid.UUID, status *domain.ApprovalStatus) ([]*domain.Approval, error) {
	query := `
		SELECT id, user_id, task_id, action_type, risk_level, summary, action_payload,
		       status, decided_by, decision_reason, decided_at, expires_at, created_at, updated_at
		FROM approvals
		WHERE user_id = $1 AND ($2::approval_status IS NULL OR status = $2)
		ORDER BY created_at DESC
	`
	rows, err := r.pool.Query(ctx, query, userID, status)
	if err != nil {
		return nil, fmt.Errorf("list approvals: %w", err)
	}
	defer rows.Close()

	var approvals []*domain.Approval
	for rows.Next() {
		var a domain.Approval
		if err := rows.Scan(
			&a.ID, &a.UserID, &a.TaskID, &a.ActionType, &a.RiskLevel, &a.Summary, &a.ActionPayload,
			&a.Status, &a.DecidedBy, &a.DecisionReason, &a.DecidedAt, &a.ExpiresAt, &a.CreatedAt, &a.UpdatedAt,
		); err != nil {
			return nil, err
		}
		approvals = append(approvals, &a)
	}
	return approvals, nil
}

// CountApprovals returns an exact owner-scoped count without transferring action payloads.
func (r *PostgresApprovalRepository) CountApprovals(ctx context.Context, userID uuid.UUID, status *domain.ApprovalStatus) (int64, error) {
	var count int64
	if err := r.pool.QueryRow(ctx, `SELECT COUNT(*) FROM approvals WHERE user_id=$1 AND ($2::approval_status IS NULL OR status=$2)`, userID, status).Scan(&count); err != nil {
		return 0, fmt.Errorf("count approvals: %w", err)
	}
	return count, nil
}

// ListApprovalsBefore returns one stable, owner-scoped review page.
func (r *PostgresApprovalRepository) ListApprovalsBefore(ctx context.Context, userID uuid.UUID, status *domain.ApprovalStatus, limit int, before *time.Time, beforeID *uuid.UUID) ([]*domain.Approval, error) {
	if limit <= 0 || limit > 100 {
		limit = 50
	}
	rows, err := r.pool.Query(ctx, `
		SELECT id,user_id,task_id,action_type,risk_level,summary,action_payload,
		       status,decided_by,decision_reason,decided_at,expires_at,created_at,updated_at
		FROM approvals
		WHERE user_id=$1 AND ($2::approval_status IS NULL OR status=$2)
		  AND ($4::timestamptz IS NULL OR (created_at,id) < ($4::timestamptz,$5::uuid))
		ORDER BY created_at DESC,id DESC LIMIT $3`, userID, status, limit, before, beforeID)
	if err != nil {
		return nil, fmt.Errorf("list approval page: %w", err)
	}
	defer rows.Close()
	var approvals []*domain.Approval
	for rows.Next() {
		var a domain.Approval
		if err := rows.Scan(
			&a.ID, &a.UserID, &a.TaskID, &a.ActionType, &a.RiskLevel, &a.Summary, &a.ActionPayload,
			&a.Status, &a.DecidedBy, &a.DecisionReason, &a.DecidedAt, &a.ExpiresAt, &a.CreatedAt, &a.UpdatedAt,
		); err != nil {
			return nil, err
		}
		approvals = append(approvals, &a)
	}
	return approvals, rows.Err()
}

func (r *PostgresApprovalRepository) RespondToApproval(ctx context.Context, id uuid.UUID, userID uuid.UUID, approved bool, reason string) (*domain.Approval, error) {
	tx, err := r.pool.Begin(ctx)
	if err != nil {
		return nil, fmt.Errorf("begin tx: %w", err)
	}
	defer func() {
		_ = tx.Rollback(ctx)
	}()

	now := time.Now().UTC()
	var newStatus domain.ApprovalStatus = domain.ApprovalStatusApproved
	var taskStatus domain.TaskStatus = domain.TaskStatusQueued

	if !approved {
		newStatus = domain.ApprovalStatusRejected
		taskStatus = domain.TaskStatusCancelled
	}

	query := `
		UPDATE approvals
		SET 
			status = $1,
			decided_by = $2,
			decision_reason = $3,
			decided_at = $4,
			updated_at = $4
		WHERE id = $5 AND user_id = $2 AND status = 'PENDING'
		RETURNING id, user_id, task_id, action_type, risk_level, summary, action_payload,
		          status, decided_by, decision_reason, decided_at, expires_at, created_at, updated_at
	`
	row := tx.QueryRow(ctx, query, newStatus, userID, reason, now, id)
	var a domain.Approval
	if err := row.Scan(
		&a.ID, &a.UserID, &a.TaskID, &a.ActionType, &a.RiskLevel, &a.Summary, &a.ActionPayload,
		&a.Status, &a.DecidedBy, &a.DecisionReason, &a.DecidedAt, &a.ExpiresAt, &a.CreatedAt, &a.UpdatedAt,
	); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, domain.ErrApprovalNotPending
		}
		return nil, fmt.Errorf("update approval: %w", err)
	}

	// An outreach draft's task only carries the approval: approving it must never queue it for a worker.
	if approved && (a.ActionType == domain.AlumniOutreachApprovalAction || domain.IsAgentAction(a.ActionType)) {
		taskStatus = domain.TaskStatusCompleted
	}

	// Update associated task status
	if approved {
		depCheck := `
			SELECT COUNT(*) 
			FROM task_dependencies d
			JOIN tasks p ON p.id = d.depends_on_task_id
			WHERE d.task_id = $1 AND p.status != 'COMPLETED'
		`
		var pendingDeps int
		if err := tx.QueryRow(ctx, depCheck, a.TaskID).Scan(&pendingDeps); err == nil && pendingDeps > 0 {
			taskStatus = domain.TaskStatusWaitingForDependency
		}
	}

	taskUpdate := `
		UPDATE tasks
		SET status = $1, updated_at = $2,
		    completed_at = CASE WHEN $4::boolean THEN $2 ELSE completed_at END
		WHERE id = $3 AND status = 'AWAITING_APPROVAL'
	`
	if _, err := tx.Exec(ctx, taskUpdate, taskStatus, now, a.TaskID, taskStatus == domain.TaskStatusCompleted); err != nil {
		return nil, fmt.Errorf("update task status from approval: %w", err)
	}

	if err := tx.Commit(ctx); err != nil {
		return nil, fmt.Errorf("commit approval response tx: %w", err)
	}

	return &a, nil
}

func (r *PostgresApprovalRepository) EditPendingApproval(ctx context.Context, id uuid.UUID, userID uuid.UUID, text string) (*domain.Approval, error) {
	tx, err := r.pool.Begin(ctx)
	if err != nil {
		return nil, fmt.Errorf("begin tx: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	var a domain.Approval
	err = tx.QueryRow(ctx, `
		SELECT id, user_id, task_id, action_type, risk_level, summary, action_payload,
		       status, decided_by, decision_reason, decided_at, expires_at, created_at, updated_at
		FROM approvals WHERE id = $1 AND user_id = $2 AND status = 'PENDING' FOR UPDATE`, id, userID).Scan(
		&a.ID, &a.UserID, &a.TaskID, &a.ActionType, &a.RiskLevel, &a.Summary, &a.ActionPayload,
		&a.Status, &a.DecidedBy, &a.DecisionReason, &a.DecidedAt, &a.ExpiresAt, &a.CreatedAt, &a.UpdatedAt)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, domain.ErrApprovalNotPending
		}
		return nil, fmt.Errorf("lock approval: %w", err)
	}

	var input json.RawMessage
	if err := tx.QueryRow(ctx, `SELECT input_payload FROM tasks WHERE id = $1`, a.TaskID).Scan(&input); err != nil {
		return nil, fmt.Errorf("read task payload: %w", err)
	}
	var newInput json.RawMessage
	var actionType, summary string
	var newPayload []byte

	emailAct, _ := domain.ParseEmailAction(input)
	if emailAct == nil {
		emailAct, _ = domain.ParseEmailAction(a.ActionPayload)
	}
	if emailAct != nil {
		emailAct.Body = text
		if err := emailAct.Validate(); err != nil {
			return nil, err
		}
		var outer map[string]json.RawMessage
		if err := json.Unmarshal(input, &outer); err != nil {
			outer = map[string]json.RawMessage{}
		}
		marshaled, err := json.Marshal(emailAct)
		if err != nil {
			return nil, err
		}
		outer[domain.EmailActionKey] = marshaled
		newInput, _ = json.Marshal(outer)

		var payload map[string]any
		if err := json.Unmarshal(a.ActionPayload, &payload); err != nil || payload == nil {
			payload = map[string]any{}
		}
		payload["text"] = text
		payload["body"] = text
		payload["digest"] = emailAct.Digest()
		payload["edited"] = true
		newPayload, err = json.Marshal(payload)
		if err != nil {
			return nil, err
		}
		actionType = emailAct.ApprovalActionType()
		summary = emailAct.Summary()
	} else {
		var act *domain.MessagingAction
		var err error
		newInput, act, err = domain.WithEditedText(input, text)
		if err != nil {
			return nil, err
		}
		var payload map[string]any
		if err := json.Unmarshal(a.ActionPayload, &payload); err != nil || payload == nil {
			payload = map[string]any{}
		}
		payload["text"] = act.Text
		payload["digest"] = act.Digest()
		payload["edited"] = true
		newPayload, err = json.Marshal(payload)
		if err != nil {
			return nil, err
		}
		actionType = act.ApprovalActionType()
		summary = act.Summary()
	}
	a.ActionType, a.Summary, a.ActionPayload = actionType, summary, newPayload

	now := time.Now().UTC()
	if _, err := tx.Exec(ctx, `UPDATE tasks SET input_payload = $1, updated_at = $2 WHERE id = $3`, newInput, now, a.TaskID); err != nil {
		return nil, fmt.Errorf("update task payload: %w", err)
	}
	if _, err := tx.Exec(ctx, `UPDATE approvals SET action_type = $1, summary = $2, action_payload = $3, updated_at = $4 WHERE id = $5`,
		a.ActionType, a.Summary, a.ActionPayload, now, id); err != nil {
		return nil, fmt.Errorf("update approval: %w", err)
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, fmt.Errorf("commit: %w", err)
	}
	a.UpdatedAt = now
	return &a, nil
}

func (r *PostgresApprovalRepository) UpdateApprovalPayload(ctx context.Context, id uuid.UUID, userID uuid.UUID, newPayload json.RawMessage, newSummary string) (*domain.Approval, error) {
	tx, err := r.pool.Begin(ctx)
	if err != nil {
		return nil, fmt.Errorf("begin tx: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	var a domain.Approval
	err = tx.QueryRow(ctx, `
		SELECT id, user_id, task_id, action_type, risk_level, summary, action_payload,
		       status, decided_by, decision_reason, decided_at, expires_at, created_at, updated_at
		FROM approvals WHERE id = $1 AND user_id = $2 AND status = 'PENDING' FOR UPDATE`, id, userID).Scan(
		&a.ID, &a.UserID, &a.TaskID, &a.ActionType, &a.RiskLevel, &a.Summary, &a.ActionPayload,
		&a.Status, &a.DecidedBy, &a.DecisionReason, &a.DecidedAt, &a.ExpiresAt, &a.CreatedAt, &a.UpdatedAt)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, domain.ErrApprovalNotPending
		}
		return nil, fmt.Errorf("lock approval: %w", err)
	}

	now := time.Now().UTC()
	summary := a.Summary
	if newSummary != "" {
		summary = newSummary
	}

	var payloadObj map[string]any
	_ = json.Unmarshal(newPayload, &payloadObj)

	revisedText := ""
	for _, k := range []string{"body", "text", "draft", "cover_note"} {
		if v, ok := payloadObj[k].(string); ok && v != "" {
			revisedText = v
			break
		}
	}

	var taskInput json.RawMessage
	if err := tx.QueryRow(ctx, `SELECT input_payload FROM tasks WHERE id = $1`, a.TaskID).Scan(&taskInput); err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return nil, fmt.Errorf("read task payload: %w", err)
	}

	actionType := a.ActionType
	if strings.HasPrefix(a.ActionType, domain.HostActionApprovalPrefix) {
		handledHostAction := false
		if revisedText != "" {
			emailAct, _ := domain.ParseEmailAction(taskInput)
			if emailAct == nil {
				emailAct, _ = domain.ParseEmailAction(a.ActionPayload)
			}
			if emailAct != nil {
				emailAct.Body = revisedText
				if err := emailAct.Validate(); err != nil {
					return nil, err
				}
				if marshaled, err := json.Marshal(emailAct); err == nil {
					if payloadObj == nil {
						payloadObj = map[string]any{}
					}
					payloadObj["body"] = revisedText
					payloadObj["text"] = revisedText
					payloadObj["digest"] = emailAct.Digest()
					payloadObj["edited"] = true
					if updated, err := json.Marshal(payloadObj); err == nil {
						newPayload = updated
					}
					var taskObj map[string]any
					if err := json.Unmarshal(taskInput, &taskObj); err != nil || taskObj == nil {
						taskObj = map[string]any{}
					}
					taskObj[domain.EmailActionKey] = json.RawMessage(marshaled)
					if updatedTaskInput, err := json.Marshal(taskObj); err == nil {
						taskInput = updatedTaskInput
					}
					actionType = emailAct.ApprovalActionType()
					handledHostAction = true
				}
			} else if newInput, act, err := domain.WithEditedText(taskInput, revisedText); err == nil {
				taskInput = newInput
				if payloadObj == nil {
					payloadObj = map[string]any{}
				}
				payloadObj["text"] = act.Text
				payloadObj["digest"] = act.Digest()
				payloadObj["edited"] = true
				if updated, err := json.Marshal(payloadObj); err == nil {
					newPayload = updated
				}
				actionType = act.ApprovalActionType()
				handledHostAction = true
			}
		}
		if !handledHostAction {
			h := sha256.Sum256(newPayload)
			actionType = fmt.Sprintf("%s%x", domain.HostActionApprovalPrefix, h[:16])
		}
	}

	// Synchronize revised payload fields into task's input_payload
	if len(taskInput) > 0 && payloadObj != nil {
		var taskObj map[string]any
		if err := json.Unmarshal(taskInput, &taskObj); err == nil && taskObj != nil {
			for k, v := range payloadObj {
				taskObj[k] = v
			}
			if updatedTaskInput, err := json.Marshal(taskObj); err == nil {
				if _, err := tx.Exec(ctx, `UPDATE tasks SET input_payload = $1, updated_at = $2 WHERE id = $3`, json.RawMessage(updatedTaskInput), now, a.TaskID); err != nil {
					return nil, fmt.Errorf("update task payload: %w", err)
				}
			}
		}
	}

	if _, err := tx.Exec(ctx, `UPDATE approvals SET action_type = $1, summary = $2, action_payload = $3, updated_at = $4 WHERE id = $5`,
		actionType, summary, newPayload, now, id); err != nil {
		return nil, fmt.Errorf("update approval payload: %w", err)
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, fmt.Errorf("commit: %w", err)
	}
	a.ActionType = actionType
	a.Summary = summary
	a.ActionPayload = newPayload
	a.UpdatedAt = now
	return &a, nil
}

// CreateApproval inserts a new approval row.
func (r *PostgresApprovalRepository) CreateApproval(ctx context.Context, app *domain.Approval) error {
	now := time.Now().UTC()
	if app.ID == uuid.Nil {
		app.ID = uuid.New()
	}
	if app.CreatedAt.IsZero() {
		app.CreatedAt = now
	}
	app.UpdatedAt = now
	if app.Status == "" {
		app.Status = domain.ApprovalStatusPending
	}
	query := `
		INSERT INTO approvals (
			id, user_id, task_id, action_type, risk_level, summary,
			action_payload, status, expires_at, created_at, updated_at
		) VALUES (
			$1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11
		)
	`
	_, err := r.pool.Exec(ctx, query,
		app.ID, app.UserID, app.TaskID, app.ActionType, app.RiskLevel, app.Summary,
		app.ActionPayload, app.Status, app.ExpiresAt, app.CreatedAt, app.UpdatedAt,
	)
	if err != nil {
		return fmt.Errorf("create approval: %w", err)
	}
	return nil
}
