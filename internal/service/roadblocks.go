package service

import (
	"context"
	"time"

	"github.com/google/uuid"

	"github.com/griffin/core/internal/domain"
	"github.com/griffin/core/internal/repository"
)

// RoadblockStore defines the persistence contract for roadblocks.
type RoadblockStore interface {
	Open(ctx context.Context, rb *domain.Roadblock) error
	Respond(ctx context.Context, userID, id uuid.UUID, answer, via string) (*domain.Roadblock, error)
	ListOpen(ctx context.Context, userID uuid.UUID) ([]*domain.Roadblock, error)
	Get(ctx context.Context, id uuid.UUID) (*domain.Roadblock, error)
	GetForUser(ctx context.Context, id, userID uuid.UUID) (*domain.Roadblock, error)
	GetOpenForTask(ctx context.Context, taskID uuid.UUID) (*domain.Roadblock, error)
	ExpireDue(ctx context.Context, now time.Time) (int, error)
}

// Roadblocks coordinates roadblock creation, answering, and expiry.
type Roadblocks struct {
	store RoadblockStore
	now   func() time.Time
}

// NewRoadblocks creates a new Roadblocks service.
func NewRoadblocks(store RoadblockStore) *Roadblocks {
	return &Roadblocks{
		store: store,
		now:   time.Now,
	}
}

// Open creates a new roadblock and pauses the associated task.
func (s *Roadblocks) Open(ctx context.Context, rb *domain.Roadblock) error {
	return s.store.Open(ctx, rb)
}

// Respond answers an open roadblock with the given answer and via channel.
func (s *Roadblocks) Respond(ctx context.Context, userID, id uuid.UUID, answer, via string) (*domain.Roadblock, error) {
	return s.store.Respond(ctx, userID, id, answer, via)
}

// ListOpen returns all open roadblocks for the user.
func (s *Roadblocks) ListOpen(ctx context.Context, userID uuid.UUID) ([]*domain.Roadblock, error) {
	return s.store.ListOpen(ctx, userID)
}

// Get returns a roadblock by ID.
func (s *Roadblocks) Get(ctx context.Context, id uuid.UUID) (*domain.Roadblock, error) {
	return s.store.Get(ctx, id)
}

// GetForUser returns a roadblock by ID scoped to the user.
func (s *Roadblocks) GetForUser(ctx context.Context, id, userID uuid.UUID) (*domain.Roadblock, error) {
	return s.store.GetForUser(ctx, id, userID)
}

// GetOpenForTask returns the open roadblock for a task if one exists.
func (s *Roadblocks) GetOpenForTask(ctx context.Context, taskID uuid.UUID) (*domain.Roadblock, error) {
	return s.store.GetOpenForTask(ctx, taskID)
}

// ExpireDue sweeps and resolves due roadblocks.
func (s *Roadblocks) ExpireDue(ctx context.Context) (int, error) {
	return s.store.ExpireDue(ctx, s.now().UTC())
}

var _ repository.RoadblockRepository = (RoadblockStore)(nil)
