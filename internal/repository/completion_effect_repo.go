package repository

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/griffin/core/internal/database"
)

// CompletionEffect is a committed post-task integration hand-off.
type CompletionEffect struct {
	ID         uuid.UUID
	TaskID     uuid.UUID
	UserID     uuid.UUID
	Type       string
	Payload    json.RawMessage
	Attempts   int
	Generation int64
}

type CompletionEffectRepository struct{ pool database.Querier }

func NewCompletionEffectRepository(pool database.Querier) *CompletionEffectRepository {
	return &CompletionEffectRepository{pool: pool}
}

// ClaimDue leases a bounded batch. Expired leases are reclaimable after process loss.
func (r *CompletionEffectRepository) ClaimDue(ctx context.Context, limit int, lease time.Duration) ([]CompletionEffect, error) {
	if limit < 1 || limit > 100 {
		limit = 25
	}
	if lease <= 0 {
		lease = time.Minute
	}
	rows, err := r.pool.Query(ctx, `WITH picked AS (
		SELECT id FROM task_completion_effects
		WHERE (status='pending' AND available_at <= now()) OR (status='running' AND lease_expires_at <= now())
		ORDER BY available_at,created_at LIMIT $1 FOR UPDATE SKIP LOCKED
	) UPDATE task_completion_effects e SET status='running', attempts=e.attempts+1, lease_generation=e.lease_generation+1,
		lease_expires_at=now()+make_interval(secs => $2::double precision)
	FROM picked WHERE e.id=picked.id
	RETURNING e.id,e.task_id,e.user_id,e.effect_type,e.payload,e.attempts,e.lease_generation`, limit, lease.Seconds())
	if err != nil {
		return nil, fmt.Errorf("claim completion effects: %w", err)
	}
	defer rows.Close()
	var out []CompletionEffect
	for rows.Next() {
		var e CompletionEffect
		if err := rows.Scan(&e.ID, &e.TaskID, &e.UserID, &e.Type, &e.Payload, &e.Attempts, &e.Generation); err != nil {
			return nil, err
		}
		out = append(out, e)
	}
	return out, rows.Err()
}

func (r *CompletionEffectRepository) Complete(ctx context.Context, id uuid.UUID, generation int64) error {
	tag, err := r.pool.Exec(ctx, `UPDATE task_completion_effects SET status='done',completed_at=now(),lease_expires_at=NULL,last_error=NULL WHERE id=$1 AND status='running' AND lease_generation=$2 AND lease_expires_at > now()`, id, generation)
	if err != nil {
		return fmt.Errorf("complete completion effect: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return fmt.Errorf("completion effect lease lost")
	}
	return nil
}

// Renew extends an active lease without allowing a stale processor to revive
// an expired generation. A worker must stop applying the effect if this fails.
func (r *CompletionEffectRepository) Renew(ctx context.Context, id uuid.UUID, generation int64, lease time.Duration) error {
	if lease <= 0 {
		lease = time.Minute
	}
	tag, err := r.pool.Exec(ctx, `UPDATE task_completion_effects
		SET lease_expires_at=now()+make_interval(secs => $3::double precision)
		WHERE id=$1 AND status='running' AND lease_generation=$2 AND lease_expires_at > now()`,
		id, generation, lease.Seconds())
	if err != nil {
		return fmt.Errorf("renew completion effect lease: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return fmt.Errorf("completion effect lease lost")
	}
	return nil
}

func (r *CompletionEffectRepository) Retry(ctx context.Context, id uuid.UUID, generation int64, cause error, delay time.Duration, maxAttempts int) error {
	if delay < 0 {
		delay = 0
	}
	status := "pending"
	if maxAttempts > 0 {
		var attempts int
		if err := r.pool.QueryRow(ctx, `SELECT attempts FROM task_completion_effects WHERE id=$1 AND status='running' AND lease_generation=$2 AND lease_expires_at > now()`, id, generation).Scan(&attempts); err != nil {
			return err
		}
		if attempts >= maxAttempts {
			status = "dead"
		}
	}
	tag, err := r.pool.Exec(ctx, `UPDATE task_completion_effects SET status=$3,available_at=now()+make_interval(secs => $4::double precision),lease_expires_at=NULL,last_error=$5 WHERE id=$1 AND status='running' AND lease_generation=$2 AND lease_expires_at > now()`, id, generation, status, delay.Seconds(), cause.Error())
	if err != nil {
		return fmt.Errorf("retry completion effect: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return fmt.Errorf("completion effect lease lost")
	}
	return nil
}
