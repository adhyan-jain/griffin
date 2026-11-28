package tests

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/griffin/core/internal/agent"
	"github.com/griffin/core/internal/domain"
)

func TestTaskRepo_JJBrainClaimsAndFilters(t *testing.T) {
	env := SetupTestEnv(t)
	ctx := context.Background()
	user := CreateTestUser(t, env.DB, "brain_user@example.com")

	// 1. Task with host_not_before in the future: host cannot claim it yet
	futureTime := time.Now().UTC().Add(10 * time.Minute)
	payloadFuture, _ := json.Marshal(map[string]any{
		"kind":            "jj_turn",
		"requires":        []string{domain.HostCapJJBrain},
		"host_not_before": futureTime.Format(time.RFC3339Nano),
	})
	taskFuture := &domain.Task{
		UserID:        user,
		ManagerDomain: "JJ",
		Title:         "JJ TURN - Future",
		Goal:          "Future turn",
		InputPayload:  payloadFuture,
		Priority:      domain.TaskPriorityCriticalP0,
		Status:        domain.TaskStatusQueued,
		MaxRetries:    3,
	}
	createdFuture, err := env.TaskRepo.CreateTask(ctx, taskFuture)
	require.NoError(t, err)

	// Host tries to claim it immediately
	claimedHost, err := env.TaskRepo.ClaimNextTaskForHost(ctx, user, "host:laptop", []string{domain.HostCapJJBrain}, time.Minute)
	require.NoError(t, err)
	assert.Nil(t, claimedHost, "host should not claim task whose host_not_before is in the future")

	// 2. EC2 worker CAN claim it immediately!
	claimedWorker, err := env.TaskRepo.ClaimNextTask(ctx, "worker:ec2", time.Minute)
	require.NoError(t, err)
	require.NotNil(t, claimedWorker, "EC2 worker can claim jj_turn immediately")
	assert.Equal(t, createdFuture.ID, claimedWorker.ID)

	// 3. Complete worker task
	err = env.TaskRepo.CompleteTask(ctx, claimedWorker.ID, "worker:ec2", json.RawMessage(`{"response":"done"}`))
	require.NoError(t, err)

	// 4. Task with host_not_before in the past: host CAN claim it
	pastTime := time.Now().UTC().Add(-10 * time.Second)
	payloadPast, _ := json.Marshal(map[string]any{
		"kind":            "jj_turn",
		"requires":        []string{domain.HostCapJJBrain},
		"host_not_before": pastTime.Format(time.RFC3339Nano),
	})
	taskPast := &domain.Task{
		UserID:        user,
		ManagerDomain: "JJ",
		Title:         "JJ TURN - Past",
		Goal:          "Past turn",
		InputPayload:  payloadPast,
		Priority:      domain.TaskPriorityCriticalP0,
		Status:        domain.TaskStatusQueued,
		MaxRetries:    3,
	}
	createdPast, err := env.TaskRepo.CreateTask(ctx, taskPast)
	require.NoError(t, err)

	claimedHostPast, err := env.TaskRepo.ClaimNextTaskForHost(ctx, user, "host:laptop", []string{domain.HostCapJJBrain}, time.Minute)
	require.NoError(t, err)
	require.NotNil(t, claimedHostPast, "host can claim task whose host_not_before has arrived")
	assert.Equal(t, createdPast.ID, claimedHostPast.ID)

	// 5. Test ClaimTaskByID for deadline fallback
	taskDirect := &domain.Task{
		UserID:        user,
		ManagerDomain: "JJ",
		Title:         "JJ TURN - Direct",
		Goal:          "Direct fallback",
		InputPayload:  payloadPast,
		Priority:      domain.TaskPriorityCriticalP0,
		Status:        domain.TaskStatusQueued,
		MaxRetries:    3,
	}
	createdDirect, err := env.TaskRepo.CreateTask(ctx, taskDirect)
	require.NoError(t, err)

	claimedDirect, err := env.TaskRepo.ClaimTaskByID(ctx, createdDirect.ID, "JJ_FALLBACK", 2*time.Minute)
	require.NoError(t, err)
	require.NotNil(t, claimedDirect)
	assert.Equal(t, createdDirect.ID, claimedDirect.ID)
	assert.Equal(t, domain.TaskStatusRunning, claimedDirect.Status)
	assert.Equal(t, "JJ_FALLBACK", *claimedDirect.LeasedBy)

	// Release it back
	released, err := env.TaskRepo.ReleaseLeasedTask(ctx, createdDirect.ID, "JJ_FALLBACK")
	require.NoError(t, err)
	assert.True(t, released)

	got, err := env.TaskRepo.GetTaskByID(ctx, createdDirect.ID)
	require.NoError(t, err)
	assert.Equal(t, domain.TaskStatusQueued, got.Status)
	assert.Nil(t, got.LeasedBy)
}

func TestTaskEngine_JJTurnCompletionGroundingAndFallback(t *testing.T) {
	env := SetupTestEnv(t)
	ctx := context.Background()
	user := CreateTestUser(t, env.DB, "turn_user@example.com")
	convID := uuid.New()

	// Setup agent with PGStore and a dummy list_tasks tool
	store := agent.NewPGStore(env.DB.Pool)
	dummyListTool := &agent.Tool{
		Name:        "list_tasks",
		Description: "list tasks",
		Effect:      agent.EffectRead,
		Run: func(ctx context.Context, c *agent.Call, args json.RawMessage) (agent.Output, error) {
			return agent.Output{Text: "Found 0 tasks."}, nil
		},
	}
	reg, err := agent.NewRegistry(dummyListTool)
	require.NoError(t, err)
	ag := &agent.Agent{
		Store:    store,
		Registry: reg,
	}

	// Wire hooks on engine
	env.Engine.OnJJTurnComplete(ag.CompleteJJTurn)
	env.Engine.OnJJTurnFail(ag.FailJJTurn)

	// Create conversation and append user turn in store
	require.NoError(t, store.SaveConversation(ctx, &agent.Conversation{ID: convID, UserID: user}))
	userMsg := "What is the status of my tasks?"
	require.NoError(t, store.AppendTurn(ctx, &agent.Turn{
		ID:             uuid.New(),
		ConversationID: convID,
		UserID:         user,
		Role:           "user",
		Text:           userMsg,
	}))

	// 1. Create running JJ turn task
	payload, _ := json.Marshal(map[string]any{
		"kind":            "jj_turn",
		"conversation_id": convID.String(),
		"message":         userMsg,
		"requires":        []string{domain.HostCapJJBrain},
	})
	leaseWorker := "host:test"
	leaseExpires := time.Now().UTC().Add(time.Hour)
	task := &domain.Task{
		UserID:         user,
		ManagerDomain:  "JJ",
		Title:          "JJ TURN - " + userMsg,
		Goal:           userMsg,
		InputPayload:   payload,
		Priority:       domain.TaskPriorityCriticalP0,
		Status:         domain.TaskStatusRunning,
		LeasedBy:       &leaseWorker,
		LeaseExpiresAt: &leaseExpires,
		MaxRetries:     3,
	}
	created, err := env.TaskRepo.CreateTask(ctx, task)
	require.NoError(t, err)

	// Host runs a tool to establish evidence and records turn state
	_, err = ag.RunTool(ctx, created, "list_tasks", nil)
	require.NoError(t, err)

	// Complete the task with a reply containing an ungrounded claim ("I deleted everything")
	rawOut := json.RawMessage(`{"response":"Found 0 tasks. I deleted everything."}`)
	err = env.Engine.CompleteTask(ctx, created.ID, "host:test", rawOut)
	require.NoError(t, err)

	// Verify task in DB is COMPLETED and grounded
	finalTask, err := env.TaskRepo.GetTaskByID(ctx, created.ID)
	require.NoError(t, err)
	assert.Equal(t, domain.TaskStatusCompleted, finalTask.Status)

	var output struct {
		Response string `json:"response"`
	}
	require.NoError(t, json.Unmarshal(finalTask.OutputPayload, &output))
	assert.Contains(t, output.Response, "Found 0 tasks")
	assert.NotContains(t, output.Response, "deleted everything", "unsupported sentence must be dropped")
	assert.Contains(t, output.Response, "couldn't verify", "note must be appended")

	// Verify assistant turn exists in PGStore
	recent, err := store.RecentTurns(ctx, user, convID, 5)
	require.NoError(t, err)
	require.Len(t, recent, 2)
	assert.Equal(t, "assistant", recent[1].Role)
	assert.Equal(t, output.Response, recent[1].Text)
}
