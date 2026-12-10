package repository

import (
	"context"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/griffin/core/internal/database"
)

// ConnectorSyncRepository records the most recent run for each owner/source.
// It stores only sync health metadata, never message contents or credentials.
type ConnectorSyncRepository struct {
	pool   database.Querier
	userTx *database.UserTxManager
}

func NewConnectorSyncRepository(pool database.Querier, userTx *database.UserTxManager) *ConnectorSyncRepository {
	return &ConnectorSyncRepository{pool: pool, userTx: userTx}
}

func (r *ConnectorSyncRepository) BeginSync(ctx context.Context, userID uuid.UUID, source string, attemptID uuid.UUID, at time.Time) error {
	return r.withUserTransaction(ctx, userID, func(scoped context.Context) error {
		_, err := r.pool.Exec(scoped, `INSERT INTO connector_sync_state
			(user_id,source,attempt_id,last_attempt_at,last_status,last_success_at,last_item_count,last_error_code,updated_at)
			VALUES($1,$2,$3,$4,'running',NULL,0,NULL,now())
			ON CONFLICT(user_id,source) DO UPDATE SET attempt_id=EXCLUDED.attempt_id,last_attempt_at=EXCLUDED.last_attempt_at,
				last_status='running',last_error_code=NULL,updated_at=now()`, userID, source, attemptID, at.UTC())
		if err != nil {
			return fmt.Errorf("begin connector sync: %w", err)
		}
		return nil
	})
}

func (r *ConnectorSyncRepository) RecordSyncSuccess(ctx context.Context, userID uuid.UUID, source string, attemptID uuid.UUID, at time.Time, itemCount int, cursor string) error {
	if itemCount < 0 {
		itemCount = 0
	}
	_, err := r.pool.Exec(ctx, `UPDATE connector_sync_state SET last_status='succeeded',last_success_at=$3,
		last_item_count=$4,cursor=CASE WHEN $6::text <> '' THEN $6 ELSE cursor END,
		last_error_code=NULL,updated_at=now()
		WHERE user_id=$1 AND source=$2 AND attempt_id=$5 AND last_status='running'`, userID, source, at.UTC(), itemCount, attemptID, cursor)
	if err != nil {
		return fmt.Errorf("record connector sync success: %w", err)
	}
	return nil
}

func (r *ConnectorSyncRepository) SyncCursor(ctx context.Context, userID uuid.UUID, source string) (string, error) {
	var cursor string
	err := r.pool.QueryRow(ctx, `SELECT COALESCE((SELECT cursor FROM connector_sync_state WHERE user_id=$1 AND source=$2), '')`, userID, source).Scan(&cursor)
	if err != nil {
		return "", fmt.Errorf("read connector sync cursor: %w", err)
	}
	return cursor, nil
}

func (r *ConnectorSyncRepository) RecordSyncFailure(ctx context.Context, userID uuid.UUID, source string, attemptID uuid.UUID, at time.Time, code string) error {
	if code == "" {
		code = "sync_failed"
	}
	return r.withUserTransaction(ctx, userID, func(scoped context.Context) error {
		_, err := r.pool.Exec(scoped, `UPDATE connector_sync_state SET last_status='failed',last_error_code=$5,updated_at=$4
			WHERE user_id=$1 AND source=$2 AND attempt_id=$3 AND last_status='running'`, userID, source, attemptID, at.UTC(), code)
		if err != nil {
			return fmt.Errorf("record connector sync failure: %w", err)
		}
		return nil
	})
}

// withUserTransaction lets begin/failure records survive rollback of the inbox
// request transaction, while still enforcing RLS with that owner's identity.
func (r *ConnectorSyncRepository) withUserTransaction(ctx context.Context, userID uuid.UUID, run func(context.Context) error) error {
	if r.userTx == nil {
		return run(ctx)
	}
	tx, err := r.userTx.Begin(ctx, userID)
	if err != nil {
		return fmt.Errorf("begin connector state transaction: %w", err)
	}
	scoped := database.WithUserTx(ctx, tx)
	if err := run(scoped); err != nil {
		_ = tx.Rollback(ctx)
		return err
	}
	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("commit connector state transaction: %w", err)
	}
	return nil
}
