// Package inference owns reservation and settlement around paid provider calls.
package inference

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/google/uuid"
	"github.com/griffin/core/internal/domain"
	"github.com/griffin/core/internal/repository"
	"math/big"
	"time"
)

var ErrInvocationAlreadyReserved = errors.New("inference invocation already reserved; reconcile its earlier result")

type Request struct {
	Owner, InvocationID uuid.UUID
	Model               string
	Payload             json.RawMessage
	MaxOutputTokens     int64
}
type Result struct {
	Output                    json.RawMessage
	InputTokens, OutputTokens int64
	UsageKnown                bool
}

// Provider must bound the complete billable input and enforce MaxOutputTokens,
// including reasoning tokens. An adapter without those guarantees cannot register.
type Provider interface {
	InputTokenBound(context.Context, Request) (int64, error)
	Invoke(context.Context, Request) (Result, error)
}
type Price struct {
	Version                                           string
	InputMicroUSDPerMillion, OutputMicroUSDPerMillion int64
}
type Model struct {
	Provider                        Provider
	Price                           Price
	MaxInputTokens, MaxOutputTokens int64
}
type Budget interface {
	Reserve(context.Context, repository.InferenceReservation) (bool, error)
	Settle(context.Context, uuid.UUID, uuid.UUID, int64) error
	MarkUnknown(context.Context, uuid.UUID, uuid.UUID) error
}
type Gateway struct {
	Budget Budget
	Models map[string]Model
}

// charge rounds upward once after adding both token classes, using exact integers.
func charge(input, output int64, p Price) (int64, error) {
	if input < 0 || output < 0 || p.InputMicroUSDPerMillion < 0 || p.OutputMicroUSDPerMillion < 0 {
		return 0, domain.ErrValidation
	}
	total := new(big.Int).Mul(big.NewInt(input), big.NewInt(p.InputMicroUSDPerMillion))
	total.Add(total, new(big.Int).Mul(big.NewInt(output), big.NewInt(p.OutputMicroUSDPerMillion)))
	total.Add(total, big.NewInt(999_999))
	total.Div(total, big.NewInt(1_000_000))
	if !total.IsInt64() {
		return 0, domain.ErrValidation
	}
	return total.Int64(), nil
}

func (g *Gateway) Run(ctx context.Context, r Request) (Result, error) {
	model, ok := g.Models[r.Model]
	if !ok || model.Provider == nil || g.Budget == nil || model.Price.Version == "" || r.Owner == uuid.Nil || r.InvocationID == uuid.Nil || !json.Valid(r.Payload) || r.MaxOutputTokens <= 0 || r.MaxOutputTokens > model.MaxOutputTokens {
		return Result{}, domain.ErrValidation
	}
	bound, err := model.Provider.InputTokenBound(ctx, r)
	if err != nil {
		return Result{}, err
	}
	if bound < 0 || bound > model.MaxInputTokens {
		return Result{}, domain.ErrValidation
	}
	amount, err := charge(bound, r.MaxOutputTokens, model.Price)
	if err != nil {
		return Result{}, err
	}
	if amount <= 0 {
		return Result{}, domain.ErrValidation
	}
	encoded, _ := json.Marshal(struct {
		Model   string
		Payload json.RawMessage
		Output  int64
		Price   Price
	}{r.Model, r.Payload, r.MaxOutputTokens, model.Price})
	digest := sha256.Sum256(encoded)
	fresh, err := g.Budget.Reserve(ctx, repository.InferenceReservation{UserID: r.Owner, InvocationID: r.InvocationID, RequestHash: hex.EncodeToString(digest[:]), Model: r.Model, PriceVersion: model.Price.Version, ReservedMicroUSD: amount})
	if err != nil {
		return Result{}, err
	}
	if !fresh {
		return Result{}, ErrInvocationAlreadyReserved
	}
	result, invokeErr := model.Provider.Invoke(ctx, r)
	// Final accounting must survive request cancellation, but is itself time bounded.
	accounting, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	if !result.UsageKnown || result.InputTokens < 0 || result.OutputTokens < 0 {
		return result, errors.Join(invokeErr, g.Budget.MarkUnknown(accounting, r.Owner, r.InvocationID), fmt.Errorf("inference usage unknown; reservation retained"))
	}
	actual, err := charge(result.InputTokens, result.OutputTokens, model.Price)
	if err != nil {
		return result, errors.Join(invokeErr, err, g.Budget.MarkUnknown(accounting, r.Owner, r.InvocationID))
	}
	if result.InputTokens > bound || result.OutputTokens > r.MaxOutputTokens {
		invokeErr = errors.Join(invokeErr, errors.New("provider exceeded reserved token bounds"))
	}
	return result, errors.Join(invokeErr, g.Budget.Settle(accounting, r.Owner, r.InvocationID, actual))
}
