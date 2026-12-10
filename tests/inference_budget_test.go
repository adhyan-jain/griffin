package tests

import (
	"context"
	"encoding/json"
	"errors"
	"github.com/google/uuid"
	"github.com/griffin/core/internal/domain"
	"github.com/griffin/core/internal/inference"
	"github.com/griffin/core/internal/repository"
	"github.com/stretchr/testify/require"
	"strings"
	"sync"
	"testing"
)

func TestInferenceBudgetConcurrentReservationsAndSettlement(t *testing.T) {
	env := SetupTestEnv(t)
	defer env.Teardown()
	ctx := context.Background()
	owner := CreateTestUser(t, env.DB, "budget@example.com")
	budget := repository.NewInferenceBudget(env.DB.Pool)
	var wg sync.WaitGroup
	requests := make(chan repository.InferenceReservation, 20)
	failures := make(chan error, 20)
	for i := 0; i < 20; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			r := repository.InferenceReservation{UserID: owner, InvocationID: uuid.New(), RequestHash: strings.Repeat("a", 64), Model: "synthetic", PriceVersion: "fixture-v1", ReservedMicroUSD: 1_000_000}
			fresh, err := budget.Reserve(ctx, r)
			if err != nil {
				failures <- err
				return
			}
			if !fresh {
				failures <- errors.New("new invocation was not fresh")
				return
			}
			requests <- r
		}()
	}
	wg.Wait()
	close(requests)
	close(failures)
	var accepted []repository.InferenceReservation
	for r := range requests {
		accepted = append(accepted, r)
	}
	require.Len(t, accepted, 15)
	for err := range failures {
		require.ErrorIs(t, err, repository.ErrInferenceBudget)
	}
	r := accepted[0]
	fresh, err := budget.Reserve(ctx, r)
	require.NoError(t, err)
	require.False(t, fresh)
	changed := r
	changed.ReservedMicroUSD = 2_000_000
	_, err = budget.Reserve(ctx, changed)
	require.ErrorIs(t, err, domain.ErrConflict)
	require.NoError(t, budget.MarkUnknown(ctx, owner, r.InvocationID))
	extra := r
	extra.InvocationID = uuid.New()
	_, err = budget.Reserve(ctx, extra)
	require.ErrorIs(t, err, repository.ErrInferenceBudget)
	require.NoError(t, budget.Settle(ctx, owner, r.InvocationID, 250_000))
	require.NoError(t, budget.Settle(ctx, owner, r.InvocationID, 250_000))
	require.ErrorIs(t, budget.Settle(ctx, owner, r.InvocationID, 100_000), domain.ErrConflict)
	extra.ReservedMicroUSD = 750_000
	fresh, err = budget.Reserve(ctx, extra)
	require.NoError(t, err)
	require.True(t, fresh)
	require.ErrorIs(t, budget.MarkUnknown(ctx, uuid.New(), r.InvocationID), domain.ErrNotFound)
}

func TestInferenceBudgetRecordsOverageAndBlocksFurtherDispatch(t *testing.T) {
	env := SetupTestEnv(t)
	defer env.Teardown()
	ctx := context.Background()
	owner := CreateTestUser(t, env.DB, "budget_overage@example.com")
	budget := repository.NewInferenceBudget(env.DB.Pool)
	r := repository.InferenceReservation{UserID: owner, InvocationID: uuid.New(), RequestHash: strings.Repeat("b", 64), Model: "synthetic", PriceVersion: "fixture-v1", ReservedMicroUSD: 1_000_000}
	_, err := budget.Reserve(ctx, r)
	require.NoError(t, err)
	require.NoError(t, budget.Settle(ctx, owner, r.InvocationID, 16_000_000))
	r.InvocationID = uuid.New()
	_, err = budget.Reserve(ctx, r)
	require.ErrorIs(t, err, repository.ErrInferenceBudget)
}

type budgetTestProvider struct {
	calls   int
	unknown bool
}

func (p *budgetTestProvider) InputTokenBound(context.Context, inference.Request) (int64, error) {
	return 100, nil
}
func (p *budgetTestProvider) Invoke(context.Context, inference.Request) (inference.Result, error) {
	p.calls++
	return inference.Result{Output: json.RawMessage(`{"response":"fixture"}`), InputTokens: 50, OutputTokens: 20, UsageKnown: !p.unknown}, nil
}
func TestInferenceGatewayReservesBeforeDispatchAndReconciles(t *testing.T) {
	env := SetupTestEnv(t)
	defer env.Teardown()
	ctx := context.Background()
	owner := CreateTestUser(t, env.DB, "gateway@example.com")
	provider := &budgetTestProvider{}
	gateway := inference.Gateway{Budget: repository.NewInferenceBudget(env.DB.Pool), Models: map[string]inference.Model{"fixture": {Provider: provider, Price: inference.Price{Version: "test", InputMicroUSDPerMillion: 1_000_000, OutputMicroUSDPerMillion: 2_000_000}, MaxInputTokens: 1000, MaxOutputTokens: 1000}}}
	request := inference.Request{Owner: owner, InvocationID: uuid.New(), Model: "fixture", Payload: json.RawMessage(`{"prompt":"synthetic"}`), MaxOutputTokens: 100}
	_, err := gateway.Run(ctx, request)
	require.NoError(t, err)
	require.Equal(t, 1, provider.calls)
	// Migration 37: a settled success is replayed from storage, never dispatched (or billed) twice.
	replayed, err := gateway.Run(ctx, request)
	require.NoError(t, err)
	require.JSONEq(t, `{"response":"fixture"}`, string(replayed.Output))
	require.Equal(t, 1, provider.calls)
	var status string
	var actual int64
	require.NoError(t, env.DB.Pool.QueryRow(ctx, `SELECT status,actual_microusd FROM inference_reservations WHERE user_id=$1 AND invocation_id=$2`, owner, request.InvocationID).Scan(&status, &actual))
	require.Equal(t, "settled", status)
	require.EqualValues(t, 90, actual)
	provider.unknown = true
	request.InvocationID = uuid.New()
	_, err = gateway.Run(ctx, request)
	require.Error(t, err)
	require.NoError(t, env.DB.Pool.QueryRow(ctx, `SELECT status FROM inference_reservations WHERE user_id=$1 AND invocation_id=$2`, owner, request.InvocationID).Scan(&status))
	require.Equal(t, "unknown", status)
	// Fill the budget to its limit; dispatch must be stopped before provider invocation.
	var used int64
	require.NoError(t, env.DB.Pool.QueryRow(ctx, `SELECT sum(CASE WHEN status='settled' THEN actual_microusd ELSE reserved_microusd END)::bigint FROM inference_reservations WHERE user_id=$1`, owner).Scan(&used))
	_, err = gateway.Budget.Reserve(ctx, repository.InferenceReservation{UserID: owner, InvocationID: uuid.New(), RequestHash: strings.Repeat("c", 64), Model: "fixture", PriceVersion: "test", ReservedMicroUSD: repository.MonthlyInferenceCapMicroUSD - used})
	require.NoError(t, err)
	calls := provider.calls
	request.InvocationID = uuid.New()
	_, err = gateway.Run(ctx, request)
	require.ErrorIs(t, err, repository.ErrInferenceBudget)
	require.Equal(t, calls, provider.calls)
}

func TestInferenceBudgetEnforcesTenantRole(t *testing.T) {
	env := SetupTestEnv(t)
	defer env.Teardown()
	ctx := context.Background()
	owner := CreateTestUser(t, env.DB, "budget_rls@example.com")
	other := CreateTestUser(t, env.DB, "budget_rls_other@example.com")
	budget := repository.NewInferenceBudget(env.DB.Pool)
	for _, user := range []uuid.UUID{owner, other} {
		_, err := budget.Reserve(ctx, repository.InferenceReservation{UserID: user, InvocationID: uuid.New(), RequestHash: strings.Repeat("d", 64), Model: "fixture", PriceVersion: "test", ReservedMicroUSD: 100})
		require.NoError(t, err)
	}
	_, err := env.DB.Pool.Exec(ctx, `CREATE ROLE inference_budget_test NOLOGIN;
 GRANT USAGE ON SCHEMA public,auth TO inference_budget_test;
 GRANT SELECT,INSERT,UPDATE ON inference_budget_months,inference_reservations TO inference_budget_test`)
	require.NoError(t, err)
	defer env.DB.Pool.Exec(ctx, `DROP OWNED BY inference_budget_test; DROP ROLE inference_budget_test`)
	tx, err := env.DB.Pool.Begin(ctx)
	require.NoError(t, err)
	defer tx.Rollback(ctx)
	_, err = tx.Exec(ctx, `SET LOCAL ROLE inference_budget_test`)
	require.NoError(t, err)
	_, err = tx.Exec(ctx, `SELECT set_config('request.jwt.claim.sub',$1,true)`, owner.String())
	require.NoError(t, err)
	var count int
	require.NoError(t, tx.QueryRow(ctx, `SELECT count(*) FROM inference_reservations`).Scan(&count))
	require.Equal(t, 1, count)
	require.NoError(t, tx.QueryRow(ctx, `SELECT count(*) FROM inference_budget_months`).Scan(&count))
	require.Equal(t, 1, count)
	tag, err := tx.Exec(ctx, `UPDATE inference_reservations SET status='unknown' WHERE user_id=$1`, other)
	require.NoError(t, err)
	require.Zero(t, tag.RowsAffected())
	_, err = tx.Exec(ctx, `INSERT INTO inference_budget_months(user_id,month) VALUES($1,'2030-01-01')`, other)
	require.Error(t, err)
}
