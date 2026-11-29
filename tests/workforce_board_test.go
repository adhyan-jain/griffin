package tests

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/griffin/core/internal/api/handlers"
	"github.com/griffin/core/internal/api/middleware"
	"github.com/griffin/core/internal/domain"
)

func TestWorkforceBoard_EndToEndAndIsolation(t *testing.T) {
	env := SetupTestEnv(t)
	defer env.Teardown()
	ctx := context.Background()

	userA := CreateTestUser(t, env.DB, "userA_board@example.com")
	userB := CreateTestUser(t, env.DB, "userB_board@example.com")

	h := handlers.NewWorkforceHandler(env.TaskRepo, env.TaskQualityRepo)

	// 1. User A queued task
	tQueued, err := env.Engine.CreateTask(ctx, &domain.Task{
		UserID: userA,
		Title:  "UserA Queued",
		Goal:   "Wait in queue",
		Status: domain.TaskStatusQueued,
	}, nil)
	require.NoError(t, err)

	// 2. User A running task with a streamed step_start event
	tRunning, err := env.Engine.CreateTask(ctx, &domain.Task{
		UserID: userA,
		Title:  "UserA Running",
		Goal:   "Run tests",
		Status: domain.TaskStatusQueued,
	}, nil)
	require.NoError(t, err)
	claimedRun, err := env.TaskRepo.ClaimTaskByID(ctx, tRunning.ID, "ec2-brain-1", time.Minute)
	require.NoError(t, err)
	require.NotNil(t, claimedRun)
	err = env.TaskRepo.InsertTaskEventsBatch(ctx, tRunning.ID, []domain.IngestEventItem{
		{Kind: "step_start", Payload: json.RawMessage(`{"step":"Building test binary"}`)},
	})
	require.NoError(t, err)

	// 3. User A completed task today
	tDone, err := env.Engine.CreateTask(ctx, &domain.Task{
		UserID: userA,
		Title:  "UserA Done Today",
		Goal:   "Finish something",
		Status: domain.TaskStatusQueued,
	}, nil)
	require.NoError(t, err)
	claimedDone, err := env.TaskRepo.ClaimTaskByID(ctx, tDone.ID, "laptop-host", time.Minute)
	require.NoError(t, err)
	require.NotNil(t, claimedDone)
	err = env.Engine.CompleteTask(ctx, tDone.ID, "laptop-host", json.RawMessage(`{"response":"All done","actions":["checked"]}`))
	require.NoError(t, err)

	// 4. User B running task (must not leak to User A)
	tUserB, err := env.Engine.CreateTask(ctx, &domain.Task{
		UserID: userB,
		Title:  "UserB Secret Task",
		Goal:   "Private work",
		Status: domain.TaskStatusQueued,
	}, nil)
	require.NoError(t, err)
	claimedB, err := env.TaskRepo.ClaimTaskByID(ctx, tUserB.ID, "phone-host", time.Minute)
	require.NoError(t, err)
	require.NotNil(t, claimedB)

	// Query board as User A
	reqA := httptest.NewRequest(http.MethodGet, "/api/v1/workforce/board", nil)
	reqA = reqA.WithContext(context.WithValue(reqA.Context(), middleware.UserIDKey, userA))
	recA := httptest.NewRecorder()
	h.GetBoard(recA, reqA)
	require.Equal(t, http.StatusOK, recA.Code)

	var envA struct {
		Success bool                  `json:"success"`
		Data    domain.WorkforceBoard `json:"data"`
	}
	require.NoError(t, json.Unmarshal(recA.Body.Bytes(), &envA))
	require.True(t, envA.Success)

	boardA := envA.Data
	require.Len(t, boardA.Columns.Queued, 1)
	assert.Equal(t, tQueued.ID, boardA.Columns.Queued[0].TaskID)

	require.Len(t, boardA.Columns.Running, 1)
	assert.Equal(t, tRunning.ID, boardA.Columns.Running[0].TaskID)
	require.NotNil(t, boardA.Columns.Running[0].CurrentStep)
	assert.Equal(t, "Building test binary", *boardA.Columns.Running[0].CurrentStep)

	require.Len(t, boardA.Columns.DoneToday, 1)
	assert.Equal(t, tDone.ID, boardA.Columns.DoneToday[0].TaskID)
	assert.NotNil(t, boardA.Columns.DoneToday[0].Quality)

	// Ensure User B's task is absent from User A's board
	for _, c := range append(append(boardA.Columns.Queued, boardA.Columns.Running...), boardA.Columns.DoneToday...) {
		assert.NotEqual(t, tUserB.ID, c.TaskID)
	}

	// Query board as User B
	reqB := httptest.NewRequest(http.MethodGet, "/api/v1/workforce/board", nil)
	reqB = reqB.WithContext(context.WithValue(reqB.Context(), middleware.UserIDKey, userB))
	recB := httptest.NewRecorder()
	h.GetBoard(recB, reqB)
	require.Equal(t, http.StatusOK, recB.Code)

	var envB struct {
		Success bool                  `json:"success"`
		Data    domain.WorkforceBoard `json:"data"`
	}
	require.NoError(t, json.Unmarshal(recB.Body.Bytes(), &envB))
	require.True(t, envB.Success)
	require.Len(t, envB.Data.Columns.Running, 1)
	assert.Equal(t, tUserB.ID, envB.Data.Columns.Running[0].TaskID)
	assert.Empty(t, envB.Data.Columns.Queued)
	assert.Empty(t, envB.Data.Columns.DoneToday)
}
