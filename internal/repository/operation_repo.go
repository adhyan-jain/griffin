package repository

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/griffin/core/internal/database"
	"github.com/griffin/core/internal/domain"
)

// Operation is one claimed run of a scheduled operation.
type Operation struct {
	ID       uuid.UUID
	Attempts int
}

// OperationResult is the most recent persisted occurrence for a user's operation type.
type OperationResult struct {
	RunKey    string          `json:"run_key"`
	Status    string          `json:"status"`
	Result    json.RawMessage `json:"result,omitempty"`
	LastError string          `json:"last_error,omitempty"`
	UpdatedAt time.Time       `json:"updated_at"`
}

// OperationRepository is the durable ledger behind proactive operations: idempotent claims with
// leases and retry/backoff, plus persistent cursors. It replaces in-memory "already sent" maps.
type OperationRepository struct {
	pool database.Querier
}

// NewOperationRepository constructs an OperationRepository.
func NewOperationRepository(pool database.Querier) *OperationRepository {
	return &OperationRepository{pool: pool}
}

// LatestResult returns the most recently updated occurrence for this user and operation type.
func (r *OperationRepository) LatestResult(ctx context.Context, userID uuid.UUID, opType string) (*OperationResult, error) {
	rows, err := r.RecentResults(ctx, userID, opType, 1)
	if err != nil {
		return nil, err
	}
	if len(rows) == 0 {
		return nil, nil
	}
	return &rows[0], nil
}

// RecentResults returns the newest persisted occurrences, bounded to at most 30 rows.
func (r *OperationRepository) RecentResults(ctx context.Context, userID uuid.UUID, opType string, limit int) ([]OperationResult, error) {
	if limit < 1 {
		limit = 1
	}
	if limit > 30 {
		limit = 30
	}
	rows, err := r.pool.Query(ctx, `SELECT run_key, status, result, last_error, updated_at
		FROM scheduled_operations WHERE user_id=$1 AND op_type=$2
		ORDER BY created_at DESC LIMIT $3`, userID, opType, limit)
	if err != nil {
		return nil, fmt.Errorf("read recent operation results: %w", err)
	}
	defer rows.Close()
	results := make([]OperationResult, 0, limit)
	for rows.Next() {
		var result OperationResult
		if err := rows.Scan(&result.RunKey, &result.Status, &result.Result, &result.LastError, &result.UpdatedAt); err != nil {
			return nil, fmt.Errorf("scan recent operation result: %w", err)
		}
		results = append(results, result)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate recent operation results: %w", err)
	}
	return results, nil
}

// Claim takes the run (userID, opType, runKey) if nobody has finished it and nobody else holds an
// unexpired lease. It returns (nil, nil) when the run is already succeeded, dead, leased, waiting
// out a backoff, or out of attempts. A new run is created on first claim.
func (r *OperationRepository) Claim(ctx context.Context, userID uuid.UUID, opType, runKey string, lease time.Duration, maxAttempts int) (*Operation, error) {
	if maxAttempts <= 0 {
		maxAttempts = 5
	}
	const q = `
		INSERT INTO scheduled_operations (user_id, op_type, run_key, status, attempts, lease_expires_at)
		VALUES ($1, $2, $3, 'running', 1, NOW() + make_interval(secs => $4))
		ON CONFLICT (user_id, op_type, run_key) DO UPDATE SET
			status = 'running',
			attempts = scheduled_operations.attempts + 1,
			lease_expires_at = NOW() + make_interval(secs => $4),
			started_at = NOW(),
			updated_at = NOW()
		WHERE scheduled_operations.attempts < $5
		  AND ((scheduled_operations.status = 'failed' AND scheduled_operations.next_attempt_at <= NOW())
		    OR (scheduled_operations.status = 'running' AND scheduled_operations.lease_expires_at < NOW()))
		RETURNING id, attempts`
	op := &Operation{}
	err := r.pool.QueryRow(ctx, q, userID, opType, runKey, lease.Seconds(), maxAttempts).Scan(&op.ID, &op.Attempts)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("claim operation: %w", err)
	}
	return op, nil
}

// Complete marks a claimed run succeeded and records the success time.
func (r *OperationRepository) Complete(ctx context.Context, userID uuid.UUID, opType string, op *Operation) error {
	return r.CompleteWithResult(ctx, userID, opType, op, nil)
}

// CompleteWithResult commits the occurrence evidence and its cursor under the same claim.
func (r *OperationRepository) CompleteWithResult(ctx context.Context, userID uuid.UUID, opType string, op *Operation, result json.RawMessage) error {
	cmd, err := r.pool.Exec(ctx, `
        WITH finished AS (
            UPDATE scheduled_operations
            SET status='succeeded', result=$5, finished_at=now(), updated_at=now(), lease_expires_at=NULL, last_error=''
            WHERE id=$1 AND user_id=$2 AND op_type=$3 AND attempts=$4
              AND status='running' AND lease_expires_at > clock_timestamp()
            RETURNING user_id, op_type, finished_at
        )
        INSERT INTO operation_cursors (user_id, op_type, last_success_at, last_error)
        SELECT user_id, op_type, finished_at, '' FROM finished
        ON CONFLICT (user_id, op_type) DO UPDATE SET
            last_success_at=greatest(operation_cursors.last_success_at, excluded.last_success_at),
            last_error='', updated_at=now()`, op.ID, userID, opType, op.Attempts, result)
	if err != nil {
		return fmt.Errorf("complete operation: %w", err)
	}
	if cmd.RowsAffected() == 0 {
		return domain.ErrLeaseExpired
	}
	return nil
}

// Fail records a failed attempt. It is retried after retryAfter until maxAttempts, then marked dead.
func (r *OperationRepository) Fail(ctx context.Context, userID uuid.UUID, opType string, op *Operation, maxAttempts int, cause error, retryAfter time.Duration) error {
	if maxAttempts <= 0 {
		maxAttempts = 5
	}
	msg := ""
	if cause != nil {
		msg = cause.Error()
		if len(msg) > 500 {
			msg = msg[:500]
		}
	}
	cmd, err := r.pool.Exec(ctx, `
        WITH finished AS (
            UPDATE scheduled_operations SET
                status = CASE WHEN attempts >= $5 THEN 'dead' ELSE 'failed' END,
                next_attempt_at = now() + make_interval(secs => $6),
                last_error=$7, finished_at=now(), updated_at=now(), lease_expires_at=NULL
            WHERE id=$1 AND user_id=$2 AND op_type=$3 AND attempts=$4
              AND status='running' AND lease_expires_at > clock_timestamp()
            RETURNING user_id, op_type, last_error
        )
        INSERT INTO operation_cursors (user_id, op_type, last_error)
        SELECT user_id, op_type, last_error FROM finished
        ON CONFLICT (user_id, op_type) DO UPDATE SET last_error=excluded.last_error, updated_at=now()`,
		op.ID, userID, opType, op.Attempts, maxAttempts, retryAfter.Seconds(), msg)
	if err != nil {
		return fmt.Errorf("fail operation: %w", err)
	}
	if cmd.RowsAffected() == 0 {
		return domain.ErrLeaseExpired
	}
	return nil
}

// Cursor returns the persisted cursor JSON for (user, operation); empty object when none.
func (r *OperationRepository) Cursor(ctx context.Context, userID uuid.UUID, opType string) (json.RawMessage, error) {
	var c json.RawMessage
	err := r.pool.QueryRow(ctx, `SELECT cursor FROM operation_cursors WHERE user_id=$1 AND op_type=$2`, userID, opType).Scan(&c)
	if errors.Is(err, pgx.ErrNoRows) {
		return json.RawMessage(`{}`), nil
	}
	return c, err
}

// SetCursor stores the cursor JSON for (user, operation).
func (r *OperationRepository) SetCursor(ctx context.Context, userID uuid.UUID, opType string, cursor json.RawMessage) error {
	_, err := r.pool.Exec(ctx, `
		INSERT INTO operation_cursors (user_id, op_type, cursor) VALUES ($1, $2, $3)
		ON CONFLICT (user_id, op_type) DO UPDATE SET cursor=$3, updated_at=NOW()`, userID, opType, cursor)
	return err
}
