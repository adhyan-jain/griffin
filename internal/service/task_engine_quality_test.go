package service

import (
	"context"
	"encoding/json"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/griffin/core/internal/domain"
	"github.com/griffin/core/internal/repository"
	"github.com/griffin/core/internal/system1"
)

type qualityTestTaskRepo struct {
	repository.TaskRepository
	tasks map[uuid.UUID]*domain.Task
}

func (r *qualityTestTaskRepo) GetTaskByID(_ context.Context, id uuid.UUID) (*domain.Task, error) {
	if t, ok := r.tasks[id]; ok {
		return t, nil
	}
	return nil, domain.ErrNotFound
}
func (r *qualityTestTaskRepo) CompleteTask(_ context.Context, id uuid.UUID, _ string, out json.RawMessage) error {
	if t, ok := r.tasks[id]; ok {
		t.Status, t.OutputPayload = domain.TaskStatusCompleted, out
	}
	return nil
}
func (r *qualityTestTaskRepo) FailTask(_ context.Context, id uuid.UUID, _ string, reason string, _ bool, _ time.Duration) error {
	if t, ok := r.tasks[id]; ok {
		t.Status, t.FailureReason = domain.TaskStatusFailed, &reason
	}
	return nil
}
func (r *qualityTestTaskRepo) RecordEvent(context.Context, *domain.TaskEvent) error { return nil }
func (r *qualityTestTaskRepo) GetEvents(context.Context, uuid.UUID) ([]*domain.TaskEvent, error) {
	return nil, nil
}
func (r *qualityTestTaskRepo) GetDependentTasks(context.Context, uuid.UUID) ([]uuid.UUID, error) {
	return nil, nil
}
func (r *qualityTestTaskRepo) UnblockTaskIfEligible(context.Context, uuid.UUID) (bool, error) {
	return false, nil
}

type mockQualityRepo struct {
	mu       sync.Mutex
	verdicts map[uuid.UUID]*domain.TaskQuality
}

func newMockQualityRepo() *mockQualityRepo {
	return &mockQualityRepo{verdicts: make(map[uuid.UUID]*domain.TaskQuality)}
}

func (m *mockQualityRepo) Record(ctx context.Context, q *domain.TaskQuality) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	cp := *q
	cp.Seq = int64(len(m.verdicts) + 1)
	cp.CreatedAt = time.Now().UTC()
	m.verdicts[q.TaskID] = &cp
	return nil
}

func (m *mockQualityRepo) ListAfter(ctx context.Context, userID uuid.UUID, afterSeq int64, limit int) ([]*domain.TaskQuality, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []*domain.TaskQuality
	for _, v := range m.verdicts {
		if v.UserID == userID && v.Seq > afterSeq {
			out = append(out, v)
		}
	}
	return out, nil
}

func (m *mockQualityRepo) Get(ctx context.Context, userID, taskID uuid.UUID) (*domain.TaskQuality, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	v, ok := m.verdicts[taskID]
	if !ok || v.UserID != userID {
		return nil, domain.ErrNotFound
	}
	return v, nil
}

func (m *mockQualityRepo) ListDegraded(ctx context.Context, userID uuid.UUID, limit int) ([]*domain.TaskQuality, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []*domain.TaskQuality
	for _, v := range m.verdicts {
		if v.UserID == userID && v.Verdict == domain.QualityVerdictDegraded {
			out = append(out, v)
		}
	}
	return out, nil
}

func TestCompleteTask_QualityScorer_CleanTask(t *testing.T) {
	userID := uuid.New()
	task := &domain.Task{
		ID:        uuid.New(),
		UserID:    userID,
		Title:     "run tests for auth package",
		Goal:      "run unit tests for the auth package",
		Status:    domain.TaskStatusRunning,
		CreatedAt: time.Now().UTC(),
	}

	taskRepo := &qualityTestTaskRepo{tasks: map[uuid.UUID]*domain.Task{task.ID: task}}
	qualityRepo := newMockQualityRepo()
	scorer := system1.NewScorer()

	engine := NewTaskEngine(taskRepo, nil, nil)
	engine.SetQualityScorer(qualityRepo, scorer)

	out := json.RawMessage(`{"response":"Ran go test ./internal/auth/... and all tests passed cleanly.","actions":["go test ./internal/auth/..."],"artifacts":["test_output.log"]}`)
	err := engine.CompleteTask(context.Background(), task.ID, "w1", out)
	require.NoError(t, err)

	gotTask, err := taskRepo.GetTaskByID(context.Background(), task.ID)
	require.NoError(t, err)
	assert.Equal(t, domain.TaskStatusCompleted, gotTask.Status)

	quality, err := qualityRepo.Get(context.Background(), userID, task.ID)
	require.NoError(t, err)
	assert.Equal(t, domain.QualityVerdictPassed, quality.Verdict)
	assert.GreaterOrEqual(t, quality.Score, 0.65)
	assert.Empty(t, quality.Reasons)
}

func TestCompleteTask_QualityScorer_FalseCompletion(t *testing.T) {
	userID := uuid.New()
	task := &domain.Task{
		ID:        uuid.New(),
		UserID:    userID,
		Title:     "run unit tests for auth package",
		Goal:      "run unit tests for the auth package",
		Status:    domain.TaskStatusRunning,
		CreatedAt: time.Now().UTC(),
	}

	taskRepo := &qualityTestTaskRepo{tasks: map[uuid.UUID]*domain.Task{task.ID: task}}
	qualityRepo := newMockQualityRepo()
	scorer := system1.NewScorer()

	engine := NewTaskEngine(taskRepo, nil, nil)
	engine.SetQualityScorer(qualityRepo, scorer)

	// Claims done, but zero actions/tools executed
	out := json.RawMessage(`{"response":"Tests have passed! All 42 tests in internal/auth passed with 100% coverage."}`)
	err := engine.CompleteTask(context.Background(), task.ID, "w1", out)
	require.NoError(t, err)

	// Task must stay COMPLETED for queue logic
	gotTask, err := taskRepo.GetTaskByID(context.Background(), task.ID)
	require.NoError(t, err)
	assert.Equal(t, domain.TaskStatusCompleted, gotTask.Status)

	// But quality verdict is marked DEGRADED_NEEDS_REVIEW
	quality, err := qualityRepo.Get(context.Background(), userID, task.ID)
	require.NoError(t, err)
	assert.Equal(t, domain.QualityVerdictDegraded, quality.Verdict)
	assert.Less(t, quality.Score, 0.65)
	assert.Contains(t, quality.Reasons[0], "claimed action completion without executing any tools")
}
