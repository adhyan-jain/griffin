package repository

import (
	"context"
	"encoding/hex"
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

type InferenceBudget struct{ pool database.Querier }

func NewInferenceBudget(pool database.Querier) *InferenceBudget { return &InferenceBudget{pool: pool} }

// Reserve returns fresh=false for an identical existing invocation. Callers must
// never dispatch it again: its earlier external outcome may be unknown.
func (b *InferenceBudget) Reserve(ctx context.Context, r InferenceReservation) (fresh bool, err error) {
	hash, decodeErr := hex.DecodeString(r.RequestHash)
	if r.UserID == uuid.Nil || r.InvocationID == uuid.Nil || decodeErr != nil || len(hash) != 32 || r.Model == "" || r.PriceVersion == "" || r.ReservedMicroUSD <= 0 {
		return false, domain.ErrValidation
	}
	tx, err := b.pool.Begin(ctx)
	if err != nil {
		return false, err
	}
	defer tx.Rollback(ctx)
	var month time.Time
	if err = tx.QueryRow(ctx, `SELECT date_trunc('month',now() AT TIME ZONE 'UTC')::date`).Scan(&month); err != nil {
		return false, err
	}
	if _, err = tx.Exec(ctx, `INSERT INTO inference_budget_months(user_id,month) VALUES($1,$2) ON CONFLICT DO NOTHING`, r.UserID, month); err != nil {
		return false, err
	}
	if _, err = tx.Exec(ctx, `SELECT 1 FROM inference_budget_months WHERE user_id=$1 AND month=$2 FOR UPDATE`, r.UserID, month); err != nil {
		return false, err
	}
	var old InferenceReservation
	err = tx.QueryRow(ctx, `SELECT request_hash,model,price_version,reserved_microusd FROM inference_reservations WHERE user_id=$1 AND invocation_id=$2`, r.UserID, r.InvocationID).Scan(&old.RequestHash, &old.Model, &old.PriceVersion, &old.ReservedMicroUSD)
	if err == nil {
		if old.RequestHash != r.RequestHash || old.Model != r.Model || old.PriceVersion != r.PriceVersion || old.ReservedMicroUSD != r.ReservedMicroUSD {
			return false, domain.ErrConflict
		}
		return false, tx.Commit(ctx)
	}
	if !errors.Is(err, pgx.ErrNoRows) {
		return false, err
	}
	var used int64
	if err = tx.QueryRow(ctx, `SELECT coalesce(sum(CASE WHEN status='settled' THEN actual_microusd ELSE reserved_microusd END),0)::bigint FROM inference_reservations WHERE user_id=$1 AND month=$2`, r.UserID, month).Scan(&used); err != nil {
		return false, err
	}
	if r.ReservedMicroUSD > MonthlyInferenceCapMicroUSD-used {
		return false, ErrInferenceBudget
	}
	_, err = tx.Exec(ctx, `INSERT INTO inference_reservations(user_id,invocation_id,month,request_hash,model,price_version,reserved_microusd) VALUES($1,$2,$3,$4,$5,$6,$7)`, r.UserID, r.InvocationID, month, r.RequestHash, r.Model, r.PriceVersion, r.ReservedMicroUSD)
	if err != nil {
		return false, err
	}
	return true, tx.Commit(ctx)
}

// Settle records actual billing even if an upstream estimate was too small.
// Subsequent reservations see the overage and stop; accounting must not hide it.
func (b *InferenceBudget) Settle(ctx context.Context, owner, id uuid.UUID, actual int64) error {
	if actual < 0 {
		return domain.ErrValidation
	}
	return b.finish(ctx, owner, id, &actual)
}

// MarkUnknown retains the full reservation until usage can be reconciled.
func (b *InferenceBudget) MarkUnknown(ctx context.Context, owner, id uuid.UUID) error {
	return b.finish(ctx, owner, id, nil)
}
func (b *InferenceBudget) finish(ctx context.Context, owner, id uuid.UUID, actual *int64) error {
	tx, err := b.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	var month time.Time
	if err = tx.QueryRow(ctx, `SELECT month FROM inference_reservations WHERE user_id=$1 AND invocation_id=$2`, owner, id).Scan(&month); errors.Is(err, pgx.ErrNoRows) {
		return domain.ErrNotFound
	} else if err != nil {
		return err
	}
	if _, err = tx.Exec(ctx, `SELECT 1 FROM inference_budget_months WHERE user_id=$1 AND month=$2 FOR UPDATE`, owner, month); err != nil {
		return err
	}
	var status string
	var previous *int64
	if err = tx.QueryRow(ctx, `SELECT status,actual_microusd FROM inference_reservations WHERE user_id=$1 AND invocation_id=$2 FOR UPDATE`, owner, id).Scan(&status, &previous); err != nil {
		return err
	}
	if status == "settled" {
		if actual != nil && previous != nil && *actual == *previous {
			return tx.Commit(ctx)
		}
		return fmt.Errorf("settlement already recorded: %w", domain.ErrConflict)
	}
	if actual == nil {
		_, err = tx.Exec(ctx, `UPDATE inference_reservations SET status='unknown' WHERE user_id=$1 AND invocation_id=$2`, owner, id)
	} else {
		_, err = tx.Exec(ctx, `UPDATE inference_reservations SET status='settled',actual_microusd=$3,settled_at=now() WHERE user_id=$1 AND invocation_id=$2`, owner, id, *actual)
	}
	if err != nil {
		return err
	}
	return tx.Commit(ctx)
}
