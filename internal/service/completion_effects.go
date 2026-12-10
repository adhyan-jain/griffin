package service

import (
	"context"
	"fmt"
	"log/slog"
	"time"

	"github.com/griffin/core/internal/repository"
)

// CompletionEffectHandler applies an integration side effect. Implementations
// must use Effect.ID as their idempotency key because a crash can happen after
// the external write and before Complete is recorded.
type CompletionEffectHandler interface {
	ApplyCompletionEffect(context.Context, repository.CompletionEffect) error
}

type CompletionEffects struct {
	Repo    *repository.CompletionEffectRepository
	Handler CompletionEffectHandler
	Logger  *slog.Logger
}

const completionEffectLease = 2 * time.Minute

// ProcessDue leases and applies a small batch. Failed effects return to pending
// with backoff; expired running leases are reclaimed by the repository.
func (p *CompletionEffects) ProcessDue(ctx context.Context) {
	if p == nil || p.Repo == nil || p.Handler == nil {
		return
	}
	log := p.Logger
	if log == nil {
		log = slog.Default()
	}
	// Claim each item immediately before processing it. Claiming a whole batch
	// and processing sequentially could let the tail of a slow batch expire
	// before its renewal loop even starts.
	for i := 0; i < 20; i++ {
		effects, err := p.Repo.ClaimDue(ctx, 1, completionEffectLease)
		if err != nil {
			log.Error("claim completion effects", "error", err)
			return
		}
		if len(effects) == 0 {
			return
		}
		effect := effects[0]
		err = p.applyWithRenewedLease(ctx, effect)
		if err != nil {
			delay := time.Second * time.Duration(1<<min(effect.Attempts, 8))
			if retryErr := p.Repo.Retry(ctx, effect.ID, effect.Generation, err, delay, 12); retryErr != nil {
				log.Error("reschedule completion effect", "effect_id", effect.ID, "error", retryErr)
			}
			continue
		}
		if err := p.Repo.Complete(ctx, effect.ID, effect.Generation); err != nil {
			log.Error("record completion effect", "effect_id", effect.ID, "error", err)
		}
	}
}

// applyWithRenewedLease keeps slow, context-aware integrations from running
// past their lease and overlapping a reclaimed processor.
func (p *CompletionEffects) applyWithRenewedLease(ctx context.Context, effect repository.CompletionEffect) error {
	workCtx, cancelWork := context.WithCancel(ctx)
	stopRenew := make(chan struct{})
	renewDone := make(chan error, 1)
	go func() {
		ticker := time.NewTicker(30 * time.Second)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				renewDone <- ctx.Err()
				return
			case <-stopRenew:
				renewDone <- nil
				return
			case <-ticker.C:
				if err := p.Repo.Renew(ctx, effect.ID, effect.Generation, completionEffectLease); err != nil {
					cancelWork()
					renewDone <- err
					return
				}
			}
		}
	}()

	handlerErr := p.Handler.ApplyCompletionEffect(workCtx, effect)
	cancelWork()
	close(stopRenew)
	renewErr := <-renewDone
	if renewErr != nil {
		if handlerErr != nil {
			return fmt.Errorf("completion effect lease renewal failed: %v (handler: %w)", renewErr, handlerErr)
		}
		return fmt.Errorf("completion effect lease renewal failed: %w", renewErr)
	}
	return handlerErr
}
