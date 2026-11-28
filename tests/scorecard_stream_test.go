package tests

import (
	"context"
	"encoding/json"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/griffin/core/internal/api/handlers"
	"github.com/griffin/core/internal/api/middleware"
	"github.com/griffin/core/internal/domain"
	"github.com/griffin/core/internal/repository"
)

func TestScorecardStream_EndToEndAndIsolation(t *testing.T) {
	env := SetupTestEnv(t)
	defer env.Teardown()
	ctx := context.Background()

	userA := CreateTestUser(t, env.DB, "userA_stream@example.com")
	userB := CreateTestUser(t, env.DB, "userB_stream@example.com")

	reportRepo := repository.NewReportRepository(env.DB.Pool)
	h := handlers.NewReportHandler(reportRepo)
	h.SetQualityRepo(env.TaskQualityRepo)

	// 1. User A creates and completes a clean task with tool actions
	cleanTask, err := env.Engine.CreateTask(ctx, &domain.Task{
		UserID: userA,
		Title:  "run unit tests for auth package",
		Goal:   "run unit tests for the auth package",
		Status: domain.TaskStatusQueued,
	}, nil)
	require.NoError(t, err)

	claimedClean, err := env.Engine.ClaimTask(ctx, "w1", time.Minute)
	require.NoError(t, err)
	require.Equal(t, cleanTask.ID, claimedClean.ID)

	cleanOut := json.RawMessage(`{"response":"Ran go test ./internal/auth/... and all passed.","actions":["go test ./internal/auth/..."],"artifacts":["tests.log"]}`)
	err = env.Engine.CompleteTask(ctx, cleanTask.ID, "w1", cleanOut)
	require.NoError(t, err)

	// 2. User A creates and completes a false completion task (claims done, 0 tools)
	falseTask, err := env.Engine.CreateTask(ctx, &domain.Task{
		UserID: userA,
		Title:  "send email to client with updated invoice",
		Goal:   "send email to client with updated invoice",
		Status: domain.TaskStatusQueued,
	}, nil)
	require.NoError(t, err)

	claimedFalse, err := env.Engine.ClaimTask(ctx, "w1", time.Minute)
	require.NoError(t, err)
	require.Equal(t, falseTask.ID, claimedFalse.ID)

	falseOut := json.RawMessage(`{"response":"I have sent the email to the client with the invoice attached."}`)
	err = env.Engine.CompleteTask(ctx, falseTask.ID, "w1", falseOut)
	require.NoError(t, err)

	// Verify User A's quality records in DB
	cleanQuality, err := env.TaskQualityRepo.Get(ctx, userA, cleanTask.ID)
	require.NoError(t, err)
	assert.Equal(t, domain.QualityVerdictPassed, cleanQuality.Verdict)
	assert.GreaterOrEqual(t, cleanQuality.Score, 0.65)

	falseQuality, err := env.TaskQualityRepo.Get(ctx, userA, falseTask.ID)
	require.NoError(t, err)
	assert.Equal(t, domain.QualityVerdictDegraded, falseQuality.Verdict)
	assert.Less(t, falseQuality.Score, 0.65)
	require.NotEmpty(t, falseQuality.Reasons)

	// 3. User A streams scorecard quality verdicts (GET /api/v1/scorecard/stream?after=0&wait=0)
	reqA := httptest.NewRequest(http.MethodGet, "/api/v1/scorecard/stream?after=0&wait=0", nil)
	reqA = reqA.WithContext(context.WithValue(reqA.Context(), middleware.UserIDKey, userA))
	recA := httptest.NewRecorder()
	h.StreamScorecard(recA, reqA)
	require.Equal(t, http.StatusOK, recA.Code)

	var streamRespA struct {
		Success bool `json:"success"`
		Data    struct {
			Verdicts []*domain.TaskQuality `json:"verdicts"`
			Next     int64                 `json:"next"`
		} `json:"data"`
	}
	err = json.Unmarshal(recA.Body.Bytes(), &streamRespA)
	require.NoError(t, err)
	require.Len(t, streamRespA.Data.Verdicts, 2)
	assert.Equal(t, domain.QualityVerdictPassed, streamRespA.Data.Verdicts[0].Verdict)
	assert.Equal(t, domain.QualityVerdictDegraded, streamRespA.Data.Verdicts[1].Verdict)

	// 4. User B streams scorecard: isolation check (User B must see ZERO verdicts)
	reqB := httptest.NewRequest(http.MethodGet, "/api/v1/scorecard/stream?after=0&wait=0", nil)
	reqB = reqB.WithContext(context.WithValue(reqB.Context(), middleware.UserIDKey, userB))
	recB := httptest.NewRecorder()
	h.StreamScorecard(recB, reqB)
	require.Equal(t, http.StatusOK, recB.Code)

	var streamRespB struct {
		Success bool `json:"success"`
		Data    struct {
			Verdicts []*domain.TaskQuality `json:"verdicts"`
			Next     int64                 `json:"next"`
		} `json:"data"`
	}
	err = json.Unmarshal(recB.Body.Bytes(), &streamRespB)
	require.NoError(t, err)
	assert.Empty(t, streamRespB.Data.Verdicts, "User B must not see User A's quality verdicts")

	// 5. Scorecard endpoint verification: Degraded count is 1 for User A
	reqCard := httptest.NewRequest(http.MethodGet, "/api/v1/scorecard?days=1", nil)
	reqCard = reqCard.WithContext(context.WithValue(reqCard.Context(), middleware.UserIDKey, userA))
	recCard := httptest.NewRecorder()
	h.Scorecard(recCard, reqCard)
	require.Equal(t, http.StatusOK, recCard.Code)

	var cardResp struct {
		Success bool             `json:"success"`
		Data    domain.Scorecard `json:"data"`
	}
	err = json.Unmarshal(recCard.Body.Bytes(), &cardResp)
	require.NoError(t, err)
	assert.Equal(t, 2, cardResp.Data.Completed)
	assert.Equal(t, 1, cardResp.Data.Degraded, "One false completion must be marked degraded on scorecard")

	// 6. Markdown format check
	reqMd := httptest.NewRequest(http.MethodGet, "/api/v1/scorecard?days=1&format=md", nil)
	reqMd = reqMd.WithContext(context.WithValue(reqMd.Context(), middleware.UserIDKey, userA))
	recMd := httptest.NewRecorder()
	h.Scorecard(recMd, reqMd)
	require.Equal(t, http.StatusOK, recMd.Code)
	assert.Contains(t, recMd.Body.String(), "| Degraded (needs review) | 1 |")
}
