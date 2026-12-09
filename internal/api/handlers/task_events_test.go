package handlers

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/griffin/core/internal/api/middleware"
	"github.com/griffin/core/internal/domain"
	"github.com/griffin/core/internal/repository"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type fakeTaskEventsRepo struct {
	repository.TaskRepository
	tasks  map[uuid.UUID]*domain.Task
	events map[uuid.UUID][]*domain.TaskEvent
	seq    int64
}

func newFakeTaskEventsRepo() *fakeTaskEventsRepo {
	return &fakeTaskEventsRepo{
		tasks:  make(map[uuid.UUID]*domain.Task),
		events: make(map[uuid.UUID][]*domain.TaskEvent),
	}
}

func (f *fakeTaskEventsRepo) GetTaskByID(ctx context.Context, id uuid.UUID) (*domain.Task, error) {
	t, ok := f.tasks[id]
	if !ok {
		return nil, domain.ErrNotFound
	}
	return t, nil
}

func (f *fakeTaskEventsRepo) InsertTaskEventsBatch(ctx context.Context, taskID uuid.UUID, items []domain.IngestEventItem) error {
	for _, item := range items {
		f.seq++
		ev := &domain.TaskEvent{
			ID:        f.seq,
			Seq:       f.seq,
			TaskID:    taskID,
			Kind:      item.Kind,
			Payload:   domain.RedactJSON(item.Payload),
			CreatedAt: time.Now().UTC(),
		}
		f.events[taskID] = append(f.events[taskID], ev)
	}
	return nil
}

func (f *fakeTaskEventsRepo) GetEventsAfterSeq(ctx context.Context, taskID uuid.UUID, afterSeq int64, limit int) ([]*domain.TaskEvent, error) {
	all := f.events[taskID]
	var out []*domain.TaskEvent
	for _, ev := range all {
		if ev.Seq > afterSeq {
			out = append(out, ev)
			if limit > 0 && len(out) >= limit {
				break
			}
		}
	}
	return out, nil
}

func (f *fakeTaskEventsRepo) GetLatestEventsForTasks(ctx context.Context, taskIDs []uuid.UUID) (map[uuid.UUID]*domain.TaskEvent, error) {
	out := make(map[uuid.UUID]*domain.TaskEvent)
	for _, id := range taskIDs {
		all := f.events[id]
		if len(all) > 0 {
			out[id] = all[len(all)-1]
		}
	}
	return out, nil
}

func TestTaskEventsHandler_GetTaskEvents_ImmediateAndLongPoll(t *testing.T) {
	repo := newFakeTaskEventsRepo()
	handler := NewTaskEventsHandler(repo)

	userID := uuid.New()
	taskID := uuid.New()
	workerID := "worker-1"
	repo.tasks[taskID] = &domain.Task{
		ID:       taskID,
		UserID:   userID,
		Status:   domain.TaskStatusRunning,
		LeasedBy: &workerID,
	}

	// 1. Initial empty fetch
	req := httptest.NewRequest(http.MethodGet, "/api/v1/tasks/"+taskID.String()+"/events?after=0&wait=0", nil)
	req.SetPathValue("id", taskID.String())
	req = req.WithContext(context.WithValue(req.Context(), middleware.UserIDKey, userID))
	rr := httptest.NewRecorder()

	handler.GetTaskEvents(rr, req)
	assert.Equal(t, http.StatusOK, rr.Code)

	var res struct {
		Data struct {
			Events []*domain.TaskEvent `json:"events"`
			Next   int64               `json:"next"`
		} `json:"data"`
	}
	err := json.NewDecoder(rr.Body).Decode(&res)
	require.NoError(t, err)
	assert.Empty(t, res.Data.Events)
	assert.Equal(t, int64(0), res.Data.Next)

	// 2. Insert an event and verify immediate fetch returns it
	err = repo.InsertTaskEventsBatch(context.Background(), taskID, []domain.IngestEventItem{
		{Kind: "stdout", Payload: json.RawMessage(`{"text":"Task started"}`)},
	})
	require.NoError(t, err)

	req = httptest.NewRequest(http.MethodGet, "/api/v1/tasks/"+taskID.String()+"/events?after=0&wait=0", nil)
	req.SetPathValue("id", taskID.String())
	req = req.WithContext(context.WithValue(req.Context(), middleware.UserIDKey, userID))
	rr = httptest.NewRecorder()

	handler.GetTaskEvents(rr, req)
	assert.Equal(t, http.StatusOK, rr.Code)

	res.Data.Events = nil
	err = json.NewDecoder(rr.Body).Decode(&res)
	require.NoError(t, err)
	require.Len(t, res.Data.Events, 1)
	assert.Equal(t, "stdout", res.Data.Events[0].Kind)
	assert.Equal(t, int64(1), res.Data.Next)

	// 3. Foreign user rejected with 404
	foreignUser := uuid.New()
	req = httptest.NewRequest(http.MethodGet, "/api/v1/tasks/"+taskID.String()+"/events?after=0", nil)
	req.SetPathValue("id", taskID.String())
	req = req.WithContext(context.WithValue(req.Context(), middleware.UserIDKey, foreignUser))
	rr = httptest.NewRecorder()

	handler.GetTaskEvents(rr, req)
	assert.Equal(t, http.StatusNotFound, rr.Code)

	// 4. Long-poll test: concurrent insert wakes the long-poll
	go func() {
		time.Sleep(100 * time.Millisecond)
		_ = repo.InsertTaskEventsBatch(context.Background(), taskID, []domain.IngestEventItem{
			{Kind: "tool_call", Payload: json.RawMessage(`{"tool":"read_file","path":"main.go"}`)},
		})
	}()

	req = httptest.NewRequest(http.MethodGet, "/api/v1/tasks/"+taskID.String()+"/events?after=1&wait=2", nil)
	req.SetPathValue("id", taskID.String())
	req = req.WithContext(context.WithValue(req.Context(), middleware.UserIDKey, userID))
	rr = httptest.NewRecorder()

	handler.GetTaskEvents(rr, req)
	assert.Equal(t, http.StatusOK, rr.Code)

	res.Data.Events = nil
	err = json.NewDecoder(rr.Body).Decode(&res)
	require.NoError(t, err)
	require.Len(t, res.Data.Events, 1)
	assert.Equal(t, "tool_call", res.Data.Events[0].Kind)
	assert.Equal(t, int64(2), res.Data.Next)
}

func TestTaskEventsHandler_IngestHostAndWorkerEvents(t *testing.T) {
	repo := newFakeTaskEventsRepo()
	handler := NewTaskEventsHandler(repo)

	userID := uuid.New()
	taskID := uuid.New()
	hostID := uuid.New()
	hostWorkerID := "host:" + hostID.String()
	expires := time.Now().Add(time.Minute)

	repo.tasks[taskID] = &domain.Task{
		ID:             taskID,
		UserID:         userID,
		Status:         domain.TaskStatusRunning,
		LeasedBy:       &hostWorkerID,
		LeaseExpiresAt: &expires,
	}

	host := &domain.Host{
		ID:     hostID,
		UserID: userID,
	}

	// 1. Host with matching lease succeeds
	body := `{"events":[{"kind":"stdout","payload":{"log":"API Key: AIzaSyAbCdEfGhIjKlMnOpQrStUvWxYz12345678"}}]}` // secret-scan:allow
	req := httptest.NewRequest(http.MethodPost, "/api/v1/host/tasks/"+taskID.String()+"/events", bytes.NewBufferString(body))
	req.SetPathValue("id", taskID.String())
	req = req.WithContext(middleware.WithHost(req.Context(), host))
	rr := httptest.NewRecorder()

	handler.IngestHostEvents(rr, req)
	assert.Equal(t, http.StatusNoContent, rr.Code)

	// Check that event was stored with secret redacted
	require.Len(t, repo.events[taskID], 1)
	assert.Contains(t, string(repo.events[taskID][0].Payload), "[REDACTED]")
	assert.NotContains(t, string(repo.events[taskID][0].Payload), "AIzaSy")

	// 2. Different host refused with 403
	otherHost := &domain.Host{
		ID:     uuid.New(),
		UserID: userID,
	}
	req = httptest.NewRequest(http.MethodPost, "/api/v1/host/tasks/"+taskID.String()+"/events", bytes.NewBufferString(body))
	req.SetPathValue("id", taskID.String())
	req = req.WithContext(middleware.WithHost(req.Context(), otherHost))
	rr = httptest.NewRecorder()

	handler.IngestHostEvents(rr, req)
	assert.Equal(t, http.StatusForbidden, rr.Code)

	// 3. Worker ingest on unleased or non-running task returns 403
	notRunningTaskID := uuid.New()
	repo.tasks[notRunningTaskID] = &domain.Task{
		ID:       notRunningTaskID,
		UserID:   userID,
		Status:   domain.TaskStatusCompleted,
		LeasedBy: &hostWorkerID,
	}

	req = httptest.NewRequest(http.MethodPost, "/api/v1/workers/tasks/"+notRunningTaskID.String()+"/events", bytes.NewBufferString(body))
	req.SetPathValue("id", notRunningTaskID.String())
	rr = httptest.NewRecorder()

	handler.IngestWorkerEvents(rr, req)
	assert.Equal(t, http.StatusForbidden, rr.Code)
}
