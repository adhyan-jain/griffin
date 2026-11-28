package tests

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/griffin/core/internal/api/handlers"
	"github.com/griffin/core/internal/api/middleware"
	"github.com/griffin/core/internal/domain"
)

func TestRoadblockEndToEnd(t *testing.T) {
	env := SetupTestEnv(t)
	defer env.Teardown()

	ctx := context.Background()

	// 1. Create two users
	userA := CreateTestUser(t, env.DB, "userA_roadblock@example.com")
	userB := CreateTestUser(t, env.DB, "userB_roadblock@example.com")

	// 2. Create a running task for user A
	taskA, err := env.Engine.CreateTask(ctx, &domain.Task{
		UserID:        userA,
		Title:         "Deploy infrastructure stack",
		Goal:          "Provision cloud resources",
		ManagerDomain: "engineering",
		Status:        domain.TaskStatusQueued,
	}, nil)
	require.NoError(t, err)

	// Claim task so it's RUNNING
	claimed, err := env.Engine.ClaimTask(ctx, "worker-1", time.Minute)
	require.NoError(t, err)
	require.NotNil(t, claimed)

	// 3. Open a roadblock for task A
	defOpt := "Multi-AZ"
	rbA := &domain.Roadblock{
		UserID:            userA,
		TaskID:            taskA.ID,
		Question:          "Do you want single-AZ or multi-AZ deployment?",
		Options:           []string{"Single-AZ", "Multi-AZ"},
		AllowsCustomInput: true,
		DefaultOption:     &defOpt,
	}
	err = env.Roadblocks.Open(ctx, rbA)
	require.NoError(t, err)
	assert.NotEqual(t, uuid.Nil, rbA.ID)

	// Verify task A moved to BLOCKED_AWAITING_INPUT and lease cleared
	tA, err := env.Engine.GetTask(ctx, taskA.ID)
	require.NoError(t, err)
	assert.Equal(t, domain.TaskStatusBlockedAwaitingInput, tA.Status)
	assert.Nil(t, tA.LeaseExpiresAt)

	// 4. Test API GET /api/v1/roadblocks for user A
	rbHandler := handlers.NewRoadblockHandler(env.Roadblocks)

	reqA := httptest.NewRequest(http.MethodGet, "/api/v1/roadblocks", nil)
	reqA = reqA.WithContext(context.WithValue(reqA.Context(), middleware.UserIDKey, userA))
	recA := httptest.NewRecorder()
	rbHandler.ListOpen(recA, reqA)
	assert.Equal(t, http.StatusOK, recA.Code)

	var listRespA struct {
		Success bool `json:"success"`
		Data    struct {
			Roadblocks []*domain.Roadblock `json:"roadblocks"`
		} `json:"data"`
	}
	require.NoError(t, json.NewDecoder(recA.Body).Decode(&listRespA))
	assert.True(t, listRespA.Success)
	require.Len(t, listRespA.Data.Roadblocks, 1)
	assert.Equal(t, rbA.ID, listRespA.Data.Roadblocks[0].ID)

	// 5. Test API GET /api/v1/roadblocks for user B (RLS isolation: must see 0)
	reqB := httptest.NewRequest(http.MethodGet, "/api/v1/roadblocks", nil)
	reqB = reqB.WithContext(context.WithValue(reqB.Context(), middleware.UserIDKey, userB))
	recB := httptest.NewRecorder()
	rbHandler.ListOpen(recB, reqB)
	assert.Equal(t, http.StatusOK, recB.Code)

	var listRespB struct {
		Success bool `json:"success"`
		Data    struct {
			Roadblocks []*domain.Roadblock `json:"roadblocks"`
		} `json:"data"`
	}
	require.NoError(t, json.NewDecoder(recB.Body).Decode(&listRespB))
	assert.True(t, listRespB.Success)
	assert.Empty(t, listRespB.Data.Roadblocks)

	// 6. Test Respond: user B trying to respond to user A's roadblock returns 404
	badBody, _ := json.Marshal(handlers.RespondRequest{Answer: "Multi-AZ", Via: "web"})
	reqBad := httptest.NewRequest(http.MethodPost, "/api/v1/roadblocks/"+rbA.ID.String()+"/respond", bytes.NewReader(badBody))
	reqBad.SetPathValue("id", rbA.ID.String())
	reqBad = reqBad.WithContext(context.WithValue(reqBad.Context(), middleware.UserIDKey, userB))
	recBad := httptest.NewRecorder()
	rbHandler.Respond(recBad, reqBad)
	assert.Equal(t, http.StatusNotFound, recBad.Code)

	// 7. Test Respond: user A responds with valid answer
	goodBody, _ := json.Marshal(handlers.RespondRequest{Answer: "Multi-AZ", Via: "web"})
	reqGood := httptest.NewRequest(http.MethodPost, "/api/v1/roadblocks/"+rbA.ID.String()+"/respond", bytes.NewReader(goodBody))
	reqGood.SetPathValue("id", rbA.ID.String())
	reqGood = reqGood.WithContext(context.WithValue(reqGood.Context(), middleware.UserIDKey, userA))
	recGood := httptest.NewRecorder()
	rbHandler.Respond(recGood, reqGood)
	assert.Equal(t, http.StatusOK, recGood.Code)

	var respGood struct {
		Success bool `json:"success"`
		Data    struct {
			Roadblock *domain.Roadblock `json:"roadblock"`
		} `json:"data"`
	}
	require.NoError(t, json.NewDecoder(recGood.Body).Decode(&respGood))
	assert.True(t, respGood.Success)
	assert.Equal(t, domain.RoadblockStatusAnswered, respGood.Data.Roadblock.Status)
	assert.Equal(t, "Multi-AZ", *respGood.Data.Roadblock.Response)

	// 8. Verify task A requeued to QUEUED with answer in payload
	tAResumed, err := env.Engine.GetTask(ctx, taskA.ID)
	require.NoError(t, err)
	assert.Equal(t, domain.TaskStatusQueued, tAResumed.Status)

	var payloadMap map[string]any
	require.NoError(t, json.Unmarshal(tAResumed.InputPayload, &payloadMap))
	answers, ok := payloadMap["roadblock_answers"].([]any)
	require.True(t, ok)
	require.Len(t, answers, 1)
	ans0 := answers[0].(map[string]any)
	assert.Equal(t, "Multi-AZ", ans0["answer"])
	assert.Equal(t, "Do you want single-AZ or multi-AZ deployment?", ans0["question"])
}
