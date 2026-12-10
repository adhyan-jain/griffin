package repository

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/google/uuid"
	"github.com/griffin/core/internal/database"
	"github.com/griffin/core/internal/domain"
	"github.com/jackc/pgx/v5"
	"time"
)

const MonthlyInferenceCapMicroUSD int64 = 15_000_000

var ErrInferenceBudget = errors.New("monthly inference budget exhausted")

type InferenceReservation struct {
	UserID, InvocationID             uuid.UUID
	RequestHash, Model, PriceVersion string
	ReservedMicroUSD                 int64
}

type InferenceBudget struct {
	pool    database.Querier
	userTxs *database.UserTxManager
}

func NewInferenceBudget(pool database.Querier, userTxs ...*database.UserTxManager) *InferenceBudget {
	b := &InferenceBudget{pool: pool}
	if len(userTxs) > 0 {
		b.userTxs = userTxs[0]
	}
	return b
}

func (b *InferenceBudget) begin(ctx context.Context, owner uuid.UUID) (pgx.Tx, context.Context, error) {
	if b.userTxs != nil {
		tx, err := b.userTxs.Begin(ctx, owner)
		if err != nil {
			return nil, ctx, err
		}
		return tx, database.WithUserTx(ctx, tx), nil
	}
	tx, err := b.pool.Begin(ctx)
	return tx, ctx, err
}

// Reserve returns fresh=false for an identical existing invocation. Callers must
// never dispatch it again: its earlier external outcome may be unknown.
func (b *InferenceBudget) Reserve(ctx context.Context, r InferenceReservation) (fresh bool, err error) {
	hash, decodeErr := hex.DecodeString(r.RequestHash)
	if r.UserID == uuid.Nil || r.InvocationID == uuid.Nil || decodeErr != nil || len(hash) != 32 || r.Model == "" || r.PriceVersion == "" || r.ReservedMicroUSD <= 0 {
		return false, domain.ErrValidation
	}
	tx, txctx, err := b.begin(ctx, r.UserID)
	if err != nil {
		return false, err
	}
	defer tx.Rollback(ctx)
	var month time.Time
	if err = tx.QueryRow(txctx, `SELECT date_trunc('month',now() AT TIME ZONE 'UTC')::date`).Scan(&month); err != nil {
		return false, err
	}
	if _, err = tx.Exec(txctx, `INSERT INTO inference_budget_months(user_id,month) VALUES($1,$2) ON CONFLICT DO NOTHING`, r.UserID, month); err != nil {
		return false, err
	}
	if _, err = tx.Exec(txctx, `SELECT 1 FROM inference_budget_months WHERE user_id=$1 AND month=$2 FOR UPDATE`, r.UserID, month); err != nil {
		return false, err
	}
	var old InferenceReservation
	err = tx.QueryRow(txctx, `SELECT request_hash,model,price_version,reserved_microusd FROM inference_reservations WHERE user_id=$1 AND invocation_id=$2`, r.UserID, r.InvocationID).Scan(&old.RequestHash, &old.Model, &old.PriceVersion, &old.ReservedMicroUSD)
	if err == nil {
		if old.RequestHash != r.RequestHash || old.Model != r.Model || old.PriceVersion != r.PriceVersion || old.ReservedMicroUSD != r.ReservedMicroUSD {
			return false, domain.ErrConflict
		}
		return false, tx.Commit(txctx)
	}
	if !errors.Is(err, pgx.ErrNoRows) {
		return false, err
	}
	var used int64
	if err = tx.QueryRow(txctx, `SELECT coalesce(sum(CASE WHEN status='settled' THEN actual_microusd ELSE reserved_microusd END),0)::bigint FROM inference_reservations WHERE user_id=$1 AND month=$2`, r.UserID, month).Scan(&used); err != nil {
		return false, err
	}
	if r.ReservedMicroUSD > MonthlyInferenceCapMicroUSD-used {
		return false, ErrInferenceBudget
	}
	_, err = tx.Exec(txctx, `INSERT INTO inference_reservations(user_id,invocation_id,month,request_hash,model,price_version,reserved_microusd) VALUES($1,$2,$3,$4,$5,$6,$7)`, r.UserID, r.InvocationID, month, r.RequestHash, r.Model, r.PriceVersion, r.ReservedMicroUSD)
	if err != nil {
		return false, err
	}
	return true, tx.Commit(txctx)
}

// Settle records actual billing even if an upstream estimate was too small.
// Subsequent reservations see the overage and stop; accounting must not hide it.
func (b *InferenceBudget) Settle(ctx context.Context, owner, id uuid.UUID, actual int64) error {
	if actual < 0 {
		return domain.ErrValidation
	}
	return b.finish(ctx, owner, id, &actual, nil)
}

func (b *InferenceBudget) SettleWithResult(ctx context.Context, owner, id uuid.UUID, actual int64, result []byte) error {
	if actual < 0 || !json.Valid(result) {
		return domain.ErrValidation
	}
	var shape map[string]json.RawMessage
	if json.Unmarshal(result, &shape) != nil || shape == nil {
		return domain.ErrValidation
	}
	return b.finish(ctx, owner, id, &actual, result)
}

func (b *InferenceBudget) LoadResult(ctx context.Context, owner, id uuid.UUID) ([]byte, bool, error) {
	tx, txctx, err := b.begin(ctx, owner)
	if err != nil {
		return nil, false, err
	}
	defer tx.Rollback(ctx)
	var result []byte
	err = tx.QueryRow(txctx, `SELECT result FROM inference_reservations WHERE user_id=$1 AND invocation_id=$2 AND status='settled' AND result IS NOT NULL`, owner, id).Scan(&result)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, false, tx.Commit(txctx)
	}
	if err != nil {
		return nil, false, err
	}
	if !json.Valid(result) {
		return nil, false, fmt.Errorf("stored inference result is invalid")
	}
	return result, true, tx.Commit(txctx)
}

// MarkUnknown retains the full reservation until usage can be reconciled.
func (b *InferenceBudget) MarkUnknown(ctx context.Context, owner, id uuid.UUID) error {
	return b.finish(ctx, owner, id, nil, nil)
}
func (b *InferenceBudget) finish(ctx context.Context, owner, id uuid.UUID, actual *int64, result []byte) error {
	tx, txctx, err := b.begin(ctx, owner)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	var month time.Time
	if err = tx.QueryRow(txctx, `SELECT month FROM inference_reservations WHERE user_id=$1 AND invocation_id=$2`, owner, id).Scan(&month); errors.Is(err, pgx.ErrNoRows) {
		return domain.ErrNotFound
	} else if err != nil {
		return err
	}
	if _, err = tx.Exec(txctx, `SELECT 1 FROM inference_budget_months WHERE user_id=$1 AND month=$2 FOR UPDATE`, owner, month); err != nil {
		return err
	}
	var status string
	var previous *int64
	if err = tx.QueryRow(txctx, `SELECT status,actual_microusd FROM inference_reservations WHERE user_id=$1 AND invocation_id=$2 FOR UPDATE`, owner, id).Scan(&status, &previous); err != nil {
		return err
	}
	if status == "settled" {
		if actual != nil && previous != nil && *actual == *previous {
			return tx.Commit(txctx)
		}
		return fmt.Errorf("settlement already recorded: %w", domain.ErrConflict)
	}
	if actual == nil {
		_, err = tx.Exec(txctx, `UPDATE inference_reservations SET status='unknown' WHERE user_id=$1 AND invocation_id=$2`, owner, id)
	} else {
		var resultValue any
		if len(result) > 0 {
			resultValue = string(result)
		}
		_, err = tx.Exec(txctx, `UPDATE inference_reservations SET status='settled',actual_microusd=$3,settled_at=now(),result=coalesce($4::jsonb,result) WHERE user_id=$1 AND invocation_id=$2`, owner, id, *actual, resultValue)
	}
	if err != nil {
		return err
	}
	return tx.Commit(txctx)
}
