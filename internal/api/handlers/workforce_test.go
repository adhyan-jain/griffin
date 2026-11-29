package handlers

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/griffin/core/internal/api/middleware"
	"github.com/griffin/core/internal/domain"
	"github.com/griffin/core/internal/repository"
)

type fakeWorkforceTaskRepo struct {
	mockTaskRepoForTasksTest
	tasks        []*domain.Task
	latestEvents map[uuid.UUID]*domain.TaskEvent
}

func (f *fakeWorkforceTaskRepo) ListTasks(_ context.Context, filter repository.TaskFilter) ([]*domain.Task, error) {
	var out []*domain.Task
	for _, t := range f.tasks {
		if filter.UserID != nil && t.UserID != *filter.UserID {
			continue
		}
		out = append(out, t)
	}
	return out, nil
}

func (f *fakeWorkforceTaskRepo) GetLatestEventsForTasks(_ context.Context, taskIDs []uuid.UUID) (map[uuid.UUID]*domain.TaskEvent, error) {
	out := make(map[uuid.UUID]*domain.TaskEvent)
	for _, id := range taskIDs {
		if ev, ok := f.latestEvents[id]; ok {
			out[id] = ev
		}
	}
	return out, nil
}

func TestWorkforceHandler_GetBoard(t *testing.T) {
	userID := uuid.New()
	otherUser := uuid.New()

	loc, err := time.LoadLocation("Asia/Kolkata")
	require.NoError(t, err)
	nowIST := time.Date(2026, 11, 29, 14, 0, 0, 0, loc)
	nowUTC := nowIST.UTC()
	yesterdayUTC := nowIST.Add(-24 * time.Hour).UTC()
	leasedBy := "ec2-brain-1"

	queuedID := uuid.New()
	runningID := uuid.New()
	waitingApprovalID := uuid.New()
	waitingRoadblockID := uuid.New()
	doneTodayID := uuid.New()
	doneYesterdayID := uuid.New()
	failedTodayID := uuid.New()
	otherUserTaskID := uuid.New()

	repo := &fakeWorkforceTaskRepo{
		tasks: []*domain.Task{
			{ID: queuedID, UserID: userID, Title: "Queued Task", ManagerDomain: "JJ", Status: domain.TaskStatusQueued, UpdatedAt: nowUTC},
			{ID: runningID, UserID: userID, Title: "Running Task", ManagerDomain: "Code", Status: domain.TaskStatusRunning, LeasedBy: &leasedBy, StartedAt: &nowUTC, InputPayload: json.RawMessage(`{"risk":"reversible"}`), UpdatedAt: nowUTC},
			{ID: waitingApprovalID, UserID: userID, Title: "Approval Task", ManagerDomain: "Outreach", Status: domain.TaskStatusAwaitingApproval, UpdatedAt: nowUTC},
			{ID: waitingRoadblockID, UserID: userID, Title: "Roadblock Task", ManagerDomain: "JJ", Status: domain.TaskStatusBlockedAwaitingInput, UpdatedAt: nowUTC},
			{ID: doneTodayID, UserID: userID, Title: "Done Today", ManagerDomain: "Career", Status: domain.TaskStatusCompleted, CompletedAt: &nowUTC, UpdatedAt: nowUTC},
			{ID: doneYesterdayID, UserID: userID, Title: "Done Yesterday", ManagerDomain: "Career", Status: domain.TaskStatusCompleted, CompletedAt: &yesterdayUTC, UpdatedAt: yesterdayUTC},
			{ID: failedTodayID, UserID: userID, Title: "Failed Today", ManagerDomain: "Code", Status: domain.TaskStatusFailed, UpdatedAt: nowUTC},
			{ID: otherUserTaskID, UserID: otherUser, Title: "Other User", ManagerDomain: "JJ", Status: domain.TaskStatusRunning, UpdatedAt: nowUTC},
		},
		latestEvents: map[uuid.UUID]*domain.TaskEvent{
			runningID: {
				TaskID:  runningID,
				Seq:     4,
				Kind:    "step_start",
				Payload: json.RawMessage(`{"step":"Running unit tests"}`),
			},
		},
	}

	qRepo := &mockQualityRepo{
		verdicts: []*domain.TaskQuality{
			{UserID: userID, TaskID: doneTodayID, Score: 0.92, Verdict: "OK"},
			{UserID: userID, TaskID: failedTodayID, Score: 0.35, Verdict: "DEGRADED_NEEDS_REVIEW"},
		},
	}

	h := NewWorkforceHandler(repo, qRepo)
	h.Now = func() time.Time { return nowUTC }

	req := httptest.NewRequest(http.MethodGet, "/api/v1/workforce/board", nil)
	req = req.WithContext(context.WithValue(req.Context(), middleware.UserIDKey, userID))
	rec := httptest.NewRecorder()
	h.GetBoard(rec, req)

	require.Equal(t, http.StatusOK, rec.Code)

	var env struct {
		Success bool                  `json:"success"`
		Data    domain.WorkforceBoard `json:"data"`
	}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &env))
	require.True(t, env.Success)
	board := env.Data

	require.Len(t, board.Columns.Queued, 1)
	assert.Equal(t, queuedID, board.Columns.Queued[0].TaskID)
	assert.Equal(t, domain.RiskTierSafe, board.Columns.Queued[0].Risk)

	require.Len(t, board.Columns.Running, 1)
	assert.Equal(t, runningID, board.Columns.Running[0].TaskID)
	require.NotNil(t, board.Columns.Running[0].CurrentStep)
	assert.Equal(t, "Running unit tests", *board.Columns.Running[0].CurrentStep)
	assert.Equal(t, domain.RiskTierReversible, board.Columns.Running[0].Risk)
	require.NotNil(t, board.Columns.Running[0].LeasedBy)
	assert.Equal(t, leasedBy, *board.Columns.Running[0].LeasedBy)

	require.Len(t, board.Columns.Waiting, 2)
	assert.Equal(t, domain.RiskTierOutward, board.Columns.Waiting[0].Risk)

	require.Len(t, board.Columns.DoneToday, 1)
	assert.Equal(t, doneTodayID, board.Columns.DoneToday[0].TaskID)
	require.NotNil(t, board.Columns.DoneToday[0].Quality)
	assert.Equal(t, "OK", board.Columns.DoneToday[0].Quality.Verdict)

	require.Len(t, board.Columns.Failed, 1)
	assert.Equal(t, failedTodayID, board.Columns.Failed[0].TaskID)
	require.NotNil(t, board.Columns.Failed[0].Quality)
	assert.Equal(t, "DEGRADED_NEEDS_REVIEW", board.Columns.Failed[0].Quality.Verdict)
}

func TestWorkforceHandler_GetBoard_Unauthorized(t *testing.T) {
	h := NewWorkforceHandler(&fakeWorkforceTaskRepo{}, nil)
	req := httptest.NewRequest(http.MethodGet, "/api/v1/workforce/board", nil)
	rec := httptest.NewRecorder()
	h.GetBoard(rec, req)
	assert.Equal(t, http.StatusUnauthorized, rec.Code)
}
