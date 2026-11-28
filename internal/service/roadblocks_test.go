package service

import (
	"context"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/griffin/core/internal/domain"
)

type fakeRoadblockStore struct {
	openCalled    bool
	respondCalled bool
	lastAnswer    string
	lastVia       string
	roadblocks    []*domain.Roadblock
}

func (f *fakeRoadblockStore) Open(_ context.Context, rb *domain.Roadblock) error {
	f.openCalled = true
	f.roadblocks = append(f.roadblocks, rb)
	return nil
}

func (f *fakeRoadblockStore) Respond(_ context.Context, _, id uuid.UUID, answer, via string) (*domain.Roadblock, error) {
	f.respondCalled = true
	f.lastAnswer = answer
	f.lastVia = via
	for _, rb := range f.roadblocks {
		if rb.ID == id {
			rb.Status = domain.RoadblockStatusAnswered
			rb.Response = &answer
			rb.RespondedVia = &via
			return rb, nil
		}
	}
	return nil, domain.ErrRoadblockNotFound
}

func (f *fakeRoadblockStore) ListOpen(_ context.Context, userID uuid.UUID) ([]*domain.Roadblock, error) {
	var out []*domain.Roadblock
	for _, rb := range f.roadblocks {
		if rb.UserID == userID && rb.Status == domain.RoadblockStatusOpen {
			out = append(out, rb)
		}
	}
	return out, nil
}

func (f *fakeRoadblockStore) Get(_ context.Context, id uuid.UUID) (*domain.Roadblock, error) {
	for _, rb := range f.roadblocks {
		if rb.ID == id {
			return rb, nil
		}
	}
	return nil, domain.ErrRoadblockNotFound
}

func (f *fakeRoadblockStore) GetForUser(_ context.Context, id, userID uuid.UUID) (*domain.Roadblock, error) {
	for _, rb := range f.roadblocks {
		if rb.ID == id && rb.UserID == userID {
			return rb, nil
		}
	}
	return nil, domain.ErrRoadblockNotFound
}

func (f *fakeRoadblockStore) GetOpenForTask(_ context.Context, taskID uuid.UUID) (*domain.Roadblock, error) {
	for _, rb := range f.roadblocks {
		if rb.TaskID == taskID && rb.Status == domain.RoadblockStatusOpen {
			return rb, nil
		}
	}
	return nil, domain.ErrRoadblockNotFound
}

func (f *fakeRoadblockStore) ExpireDue(_ context.Context, _ time.Time) (int, error) {
	return 1, nil
}

func TestRoadblocksService(t *testing.T) {
	fake := &fakeRoadblockStore{}
	svc := NewRoadblocks(fake)
	ctx := context.Background()
	user := uuid.New()
	task := uuid.New()
	rbID := uuid.New()

	rb := &domain.Roadblock{
		ID:       rbID,
		UserID:   user,
		TaskID:   task,
		Question: "Test question?",
		Options:  []string{"A", "B"},
		Status:   domain.RoadblockStatusOpen,
	}

	err := svc.Open(ctx, rb)
	require.NoError(t, err)
	assert.True(t, fake.openCalled)

	list, err := svc.ListOpen(ctx, user)
	require.NoError(t, err)
	assert.Len(t, list, 1)

	got, err := svc.Get(ctx, rbID)
	require.NoError(t, err)
	assert.Equal(t, rbID, got.ID)

	gotUser, err := svc.GetForUser(ctx, rbID, user)
	require.NoError(t, err)
	assert.Equal(t, rbID, gotUser.ID)

	gotTask, err := svc.GetOpenForTask(ctx, task)
	require.NoError(t, err)
	assert.Equal(t, rbID, gotTask.ID)

	ans, err := svc.Respond(ctx, user, rbID, "A", "web")
	require.NoError(t, err)
	assert.True(t, fake.respondCalled)
	assert.Equal(t, "A", *ans.Response)

	n, err := svc.ExpireDue(ctx)
	require.NoError(t, err)
	assert.Equal(t, 1, n)
}
