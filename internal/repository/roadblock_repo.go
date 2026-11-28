package repository

import (
	"context"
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

// RoadblockRepository manages persistence and state transitions for roadblocks.
type RoadblockRepository interface {
	Open(ctx context.Context, rb *domain.Roadblock) error
	Respond(ctx context.Context, userID, id uuid.UUID, answer, via string) (*domain.Roadblock, error)
	ListOpen(ctx context.Context, userID uuid.UUID) ([]*domain.Roadblock, error)
	Get(ctx context.Context, id uuid.UUID) (*domain.Roadblock, error)
	GetForUser(ctx context.Context, id, userID uuid.UUID) (*domain.Roadblock, error)
	GetOpenForTask(ctx context.Context, taskID uuid.UUID) (*domain.Roadblock, error)
	ExpireDue(ctx context.Context, now time.Time) (int, error)
}

// PostgresRoadblockRepository implements RoadblockRepository against PostgreSQL.
type PostgresRoadblockRepository struct {
	pool database.Querier
}

// NewPostgresRoadblockRepository creates a new PostgresRoadblockRepository.
func NewPostgresRoadblockRepository(pool database.Querier) *PostgresRoadblockRepository {
	return &PostgresRoadblockRepository{pool: pool}
}

// Open validates, inserts a roadblock, moves the task to BLOCKED_AWAITING_INPUT, releases lease, and writes a notification outbox row in a single transaction.
func (r *PostgresRoadblockRepository) Open(ctx context.Context, rb *domain.Roadblock) error {
	if rb == nil {
		return errors.New("roadblock cannot be nil")
	}
	if rb.UserID == uuid.Nil {
		return fmt.Errorf("%w: user_id is required", domain.ErrValidation)
	}
	if rb.TaskID == uuid.Nil {
		return fmt.Errorf("%w: task_id is required", domain.ErrValidation)
	}
	rb.Question = strings.TrimSpace(rb.Question)
	if len(rb.Question) < 3 || len(rb.Question) > 2000 {
		return fmt.Errorf("%w: question must be between 3 and 2000 characters", domain.ErrRoadblockValidation)
	}
	if len(rb.Options) == 0 && !rb.AllowsCustomInput {
		return fmt.Errorf("%w: roadblock must have at least one option or allow custom input", domain.ErrRoadblockValidation)
	}

	tx, err := r.pool.Begin(ctx)
	if err != nil {
		return fmt.Errorf("begin open roadblock tx: %w", err)
	}
	defer func() {
		_ = tx.Rollback(ctx)
	}()

	// 1. Verify task belongs to user and is not in terminal state
	var taskTitle string
	var currentStatus domain.TaskStatus
	err = tx.QueryRow(ctx, `
		SELECT title, status FROM tasks WHERE id = $1 AND user_id = $2 FOR UPDATE`,
		rb.TaskID, rb.UserID,
	).Scan(&taskTitle, &currentStatus)
	if errors.Is(err, pgx.ErrNoRows) {
		return domain.ErrNotFound
	}
	if err != nil {
		return fmt.Errorf("query task: %w", err)
	}
	if currentStatus == domain.TaskStatusCompleted || currentStatus == domain.TaskStatusFailed || currentStatus == domain.TaskStatusCancelled {
		return domain.ErrTaskAlreadyTerminal
	}

	if rb.ID == uuid.Nil {
		rb.ID = uuid.New()
	}
	rb.Status = domain.RoadblockStatusOpen
	if rb.ExpiresAt.IsZero() {
		rb.ExpiresAt = time.Now().UTC().Add(24 * time.Hour)
	}

	optionsJSON, err := json.Marshal(rb.Options)
	if err != nil {
		return fmt.Errorf("marshal options: %w", err)
	}
	if rb.Options == nil {
		optionsJSON = []byte("[]")
	}

	// 2. Insert roadblock
	err = tx.QueryRow(ctx, `
		INSERT INTO roadblocks (
			id, user_id, task_id, question, options, allows_custom_input,
			default_option, status, expires_at, created_at
		) VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, NOW())
		RETURNING created_at`,
		rb.ID, rb.UserID, rb.TaskID, rb.Question, optionsJSON, rb.AllowsCustomInput,
		rb.DefaultOption, rb.Status, rb.ExpiresAt,
	).Scan(&rb.CreatedAt)
	if err != nil {
		return fmt.Errorf("insert roadblock: %w", err)
	}

	// 3. Move task to BLOCKED_AWAITING_INPUT and release lease
	_, err = tx.Exec(ctx, `
		UPDATE tasks
		SET status = 'BLOCKED_AWAITING_INPUT',
		    leased_by = NULL,
		    lease_expires_at = NULL,
		    updated_at = NOW()
		WHERE id = $1 AND user_id = $2`,
		rb.TaskID, rb.UserID,
	)
	if err != nil {
		return fmt.Errorf("update task status to blocked: %w", err)
	}

	// 4. Record notification outbox row (kind roadblock)
	notifTitle := "Question for: " + taskTitle
	if len(notifTitle) > 255 {
		notifTitle = notifTitle[:255]
	}
	actionURL := fmt.Sprintf("/tasks/%s", rb.TaskID)
	dedupeKey := fmt.Sprintf("roadblock:%s", rb.ID)

	_, err = tx.Exec(ctx, `
		INSERT INTO notifications (
			user_id, title, body, channel, priority, action_url, kind, entity_id, dedupe_key
		) VALUES ($1, $2, $3, 'IN_APP', 'HIGH', $4, 'roadblock', $5, $6)
		ON CONFLICT (user_id, dedupe_key) WHERE dedupe_key IS NOT NULL DO NOTHING`,
		rb.UserID, notifTitle, rb.Question, actionURL, rb.ID, dedupeKey,
	)
	if err != nil {
		return fmt.Errorf("record roadblock notification: %w", err)
	}

	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("commit open roadblock tx: %w", err)
	}

	return nil
}

// Respond answers an open roadblock, appends the answer to task payload, and requeues the task in a single transaction.
func (r *PostgresRoadblockRepository) Respond(ctx context.Context, userID, id uuid.UUID, answer, via string) (*domain.Roadblock, error) {
	answer = strings.TrimSpace(answer)
	if answer == "" {
		return nil, fmt.Errorf("%w: answer cannot be empty", domain.ErrInvalidAnswer)
	}
	if via == "" {
		via = "web"
	}
	switch via {
	case "web", "android", "voice", "chat", "expiry":
	default:
		return nil, fmt.Errorf("%w: invalid responded_via %q", domain.ErrValidation, via)
	}

	tx, err := r.pool.Begin(ctx)
	if err != nil {
		return nil, fmt.Errorf("begin respond roadblock tx: %w", err)
	}
	defer func() {
		_ = tx.Rollback(ctx)
	}()

	// 1. Fetch roadblock FOR UPDATE
	var rb domain.Roadblock
	var optionsBytes []byte
	err = tx.QueryRow(ctx, `
		SELECT id, user_id, task_id, question, options, allows_custom_input,
		       default_option, status, response, responded_via, responded_at,
		       expires_at, created_at
		FROM roadblocks
		WHERE id = $1 AND user_id = $2
		FOR UPDATE`,
		id, userID,
	).Scan(
		&rb.ID, &rb.UserID, &rb.TaskID, &rb.Question, &optionsBytes, &rb.AllowsCustomInput,
		&rb.DefaultOption, &rb.Status, &rb.Response, &rb.RespondedVia, &rb.RespondedAt,
		&rb.ExpiresAt, &rb.CreatedAt,
	)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, domain.ErrRoadblockNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("fetch roadblock: %w", err)
	}
	_ = json.Unmarshal(optionsBytes, &rb.Options)

	if rb.Status != domain.RoadblockStatusOpen {
		return nil, domain.ErrRoadblockNotOpen
	}

	// 2. Validate answer against options if custom input is disallowed
	if !rb.AllowsCustomInput {
		found := false
		for _, opt := range rb.Options {
			if opt == answer {
				found = true
				break
			}
		}
		if !found {
			return nil, fmt.Errorf("%w: answer %q is not one of the allowed options", domain.ErrInvalidAnswer, answer)
		}
	}

	now := time.Now().UTC()
	// 3. Update roadblock to answered
	err = tx.QueryRow(ctx, `
		UPDATE roadblocks
		SET status = 'answered',
		    response = $1,
		    responded_via = $2,
		    responded_at = $3
		WHERE id = $4 AND user_id = $5
		RETURNING status, response, responded_via, responded_at`,
		answer, via, now, id, userID,
	).Scan(&rb.Status, &rb.Response, &rb.RespondedVia, &rb.RespondedAt)
	if err != nil {
		return nil, fmt.Errorf("update roadblock: %w", err)
	}

	// 4. Fetch task input_payload, append answer, and requeue task
	var payloadBytes []byte
	err = tx.QueryRow(ctx, `
		SELECT input_payload FROM tasks WHERE id = $1 AND user_id = $2 FOR UPDATE`,
		rb.TaskID, userID,
	).Scan(&payloadBytes)
	if err != nil {
		return nil, fmt.Errorf("fetch task payload: %w", err)
	}

	ans := domain.RoadblockAnswer{
		RoadblockID:  rb.ID,
		Question:     rb.Question,
		Answer:       answer,
		RespondedVia: via,
		RespondedAt:  now,
	}
	updatedPayload, err := domain.AppendRoadblockAnswer(payloadBytes, ans)
	if err != nil {
		return nil, fmt.Errorf("append roadblock answer: %w", err)
	}

	_, err = tx.Exec(ctx, `
		UPDATE tasks
		SET status = 'QUEUED',
		    input_payload = $1,
		    updated_at = NOW()
		WHERE id = $2 AND user_id = $3`,
		updatedPayload, rb.TaskID, userID,
	)
	if err != nil {
		return nil, fmt.Errorf("requeue task: %w", err)
	}

	if err := tx.Commit(ctx); err != nil {
		return nil, fmt.Errorf("commit respond roadblock tx: %w", err)
	}

	return &rb, nil
}

// ListOpen returns all open roadblocks for a user, newest first.
func (r *PostgresRoadblockRepository) ListOpen(ctx context.Context, userID uuid.UUID) ([]*domain.Roadblock, error) {
	rows, err := r.pool.Query(ctx, `
		SELECT id, user_id, task_id, question, options, allows_custom_input,
		       default_option, status, response, responded_via, responded_at,
		       expires_at, created_at
		FROM roadblocks
		WHERE user_id = $1 AND status = 'open'
		ORDER BY created_at DESC`,
		userID,
	)
	if err != nil {
		return nil, fmt.Errorf("list open roadblocks: %w", err)
	}
	defer rows.Close()

	var list []*domain.Roadblock
	for rows.Next() {
		var rb domain.Roadblock
		var optionsBytes []byte
		if err := rows.Scan(
			&rb.ID, &rb.UserID, &rb.TaskID, &rb.Question, &optionsBytes, &rb.AllowsCustomInput,
			&rb.DefaultOption, &rb.Status, &rb.Response, &rb.RespondedVia, &rb.RespondedAt,
			&rb.ExpiresAt, &rb.CreatedAt,
		); err != nil {
			return nil, fmt.Errorf("scan roadblock: %w", err)
		}
		_ = json.Unmarshal(optionsBytes, &rb.Options)
		list = append(list, &rb)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate roadblocks: %w", err)
	}
	return list, nil
}

// Get returns a roadblock by ID.
func (r *PostgresRoadblockRepository) Get(ctx context.Context, id uuid.UUID) (*domain.Roadblock, error) {
	var rb domain.Roadblock
	var optionsBytes []byte
	err := r.pool.QueryRow(ctx, `
		SELECT id, user_id, task_id, question, options, allows_custom_input,
		       default_option, status, response, responded_via, responded_at,
		       expires_at, created_at
		FROM roadblocks
		WHERE id = $1`,
		id,
	).Scan(
		&rb.ID, &rb.UserID, &rb.TaskID, &rb.Question, &optionsBytes, &rb.AllowsCustomInput,
		&rb.DefaultOption, &rb.Status, &rb.Response, &rb.RespondedVia, &rb.RespondedAt,
		&rb.ExpiresAt, &rb.CreatedAt,
	)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, domain.ErrRoadblockNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("get roadblock: %w", err)
	}
	_ = json.Unmarshal(optionsBytes, &rb.Options)
	return &rb, nil
}

// GetForUser returns a roadblock by ID scoped to a user.
func (r *PostgresRoadblockRepository) GetForUser(ctx context.Context, id, userID uuid.UUID) (*domain.Roadblock, error) {
	var rb domain.Roadblock
	var optionsBytes []byte
	err := r.pool.QueryRow(ctx, `
		SELECT id, user_id, task_id, question, options, allows_custom_input,
		       default_option, status, response, responded_via, responded_at,
		       expires_at, created_at
		FROM roadblocks
		WHERE id = $1 AND user_id = $2`,
		id, userID,
	).Scan(
		&rb.ID, &rb.UserID, &rb.TaskID, &rb.Question, &optionsBytes, &rb.AllowsCustomInput,
		&rb.DefaultOption, &rb.Status, &rb.Response, &rb.RespondedVia, &rb.RespondedAt,
		&rb.ExpiresAt, &rb.CreatedAt,
	)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, domain.ErrRoadblockNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("get roadblock for user: %w", err)
	}
	_ = json.Unmarshal(optionsBytes, &rb.Options)
	return &rb, nil
}

// GetOpenForTask returns the currently open roadblock for a task, or ErrRoadblockNotFound if none.
func (r *PostgresRoadblockRepository) GetOpenForTask(ctx context.Context, taskID uuid.UUID) (*domain.Roadblock, error) {
	var rb domain.Roadblock
	var optionsBytes []byte
	err := r.pool.QueryRow(ctx, `
		SELECT id, user_id, task_id, question, options, allows_custom_input,
		       default_option, status, response, responded_via, responded_at,
		       expires_at, created_at
		FROM roadblocks
		WHERE task_id = $1 AND status = 'open'`,
		taskID,
	).Scan(
		&rb.ID, &rb.UserID, &rb.TaskID, &rb.Question, &optionsBytes, &rb.AllowsCustomInput,
		&rb.DefaultOption, &rb.Status, &rb.Response, &rb.RespondedVia, &rb.RespondedAt,
		&rb.ExpiresAt, &rb.CreatedAt,
	)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, domain.ErrRoadblockNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("get open roadblock for task: %w", err)
	}
	_ = json.Unmarshal(optionsBytes, &rb.Options)
	return &rb, nil
}

// ExpireDue handles open roadblocks past their expires_at: auto-answering with default_option if set, else failing the task.
func (r *PostgresRoadblockRepository) ExpireDue(ctx context.Context, now time.Time) (int, error) {
	tx, err := r.pool.Begin(ctx)
	if err != nil {
		return 0, fmt.Errorf("begin expire due tx: %w", err)
	}
	defer func() {
		_ = tx.Rollback(ctx)
	}()

	rows, err := tx.Query(ctx, `
		SELECT id, user_id, task_id, question, options, allows_custom_input,
		       default_option, status, expires_at, created_at
		FROM roadblocks
		WHERE status = 'open' AND expires_at <= $1
		FOR UPDATE SKIP LOCKED`,
		now,
	)
	if err != nil {
		return 0, fmt.Errorf("query due roadblocks: %w", err)
	}

	type dueItem struct {
		rb domain.Roadblock
	}
	var dues []dueItem
	for rows.Next() {
		var item dueItem
		var optionsBytes []byte
		if err := rows.Scan(
			&item.rb.ID, &item.rb.UserID, &item.rb.TaskID, &item.rb.Question, &optionsBytes,
			&item.rb.AllowsCustomInput, &item.rb.DefaultOption, &item.rb.Status,
			&item.rb.ExpiresAt, &item.rb.CreatedAt,
		); err != nil {
			rows.Close()
			return 0, fmt.Errorf("scan due roadblock: %w", err)
		}
		_ = json.Unmarshal(optionsBytes, &item.rb.Options)
		dues = append(dues, item)
	}
	rows.Close()

	count := 0
	for _, item := range dues {
		rb := item.rb
		if rb.DefaultOption != nil && *rb.DefaultOption != "" {
			defAnswer := *rb.DefaultOption
			// Update roadblock to answered via expiry
			_, err = tx.Exec(ctx, `
				UPDATE roadblocks
				SET status = 'answered',
				    response = $1,
				    responded_via = 'expiry',
				    responded_at = $2
				WHERE id = $3`,
				defAnswer, now, rb.ID,
			)
			if err != nil {
				return count, fmt.Errorf("update expired roadblock to default answer: %w", err)
			}

			// Append answer to task payload and requeue
			var payloadBytes []byte
			_ = tx.QueryRow(ctx, `SELECT input_payload FROM tasks WHERE id = $1 FOR UPDATE`, rb.TaskID).Scan(&payloadBytes)
			ans := domain.RoadblockAnswer{
				RoadblockID:  rb.ID,
				Question:     rb.Question,
				Answer:       defAnswer,
				RespondedVia: "expiry",
				RespondedAt:  now,
			}
			newPayload, _ := domain.AppendRoadblockAnswer(payloadBytes, ans)
			_, err = tx.Exec(ctx, `
				UPDATE tasks
				SET status = 'QUEUED',
				    input_payload = $1,
				    updated_at = $2
				WHERE id = $3`,
				newPayload, now, rb.TaskID,
			)
			if err != nil {
				return count, fmt.Errorf("requeue task on expiry default: %w", err)
			}
		} else {
			// No default option: expire roadblock and fail task
			_, err = tx.Exec(ctx, `
				UPDATE roadblocks
				SET status = 'expired'
				WHERE id = $1`,
				rb.ID,
			)
			if err != nil {
				return count, fmt.Errorf("mark roadblock expired: %w", err)
			}

			_, err = tx.Exec(ctx, `
				UPDATE tasks
				SET status = 'FAILED',
				    failure_reason = 'Roadblock expired without response',
				    completed_at = $1,
				    updated_at = $1,
				    leased_by = NULL,
				    lease_expires_at = NULL
				WHERE id = $2`,
				now, rb.TaskID,
			)
			if err != nil {
				return count, fmt.Errorf("fail task on roadblock expiry: %w", err)
			}
		}
		count++
	}

	if err := tx.Commit(ctx); err != nil {
		return 0, fmt.Errorf("commit expire due tx: %w", err)
	}

	return count, nil
}
