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
	"github.com/griffin/core/internal/repository"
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
	claimedHost, err := env.TaskRepo.ClaimNextTaskForHost(ctx, user, "host:laptop", []string{domain.HostCapJJBrain}, time.Minute, false)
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

	claimedHostPast, err := env.TaskRepo.ClaimNextTaskForHost(ctx, user, "host:laptop", []string{domain.HostCapJJBrain}, time.Minute, false)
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
	env.Engine.OnPrepareJJTurn(ag.PrepareJJTurn)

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

func TestTaskRepo_AgentJobOnBrain(t *testing.T) {
	env := SetupTestEnv(t)
	ctx := context.Background()
	user := CreateTestUser(t, env.DB, "job_brain_user@example.com")

	store := agent.NewPGStore(env.DB.Pool)
	originConv := uuid.New()
	require.NoError(t, store.SaveConversation(ctx, &agent.Conversation{ID: originConv, UserID: user}))

	ag := &agent.Agent{Store: store}
	env.Engine.OnAgentJobComplete(ag.CompleteAgentJob)
	env.Engine.OnAgentJobFail(ag.FailAgentJob)

	baseCount, err := env.TaskRepo.CountRunnableTasks(ctx)
	require.NoError(t, err)

	// 1. Job without jj_brain
	pNoBrain, _ := json.Marshal(domain.AgentJobPayload{
		Kind:               "agent_job",
		Goal:               "job no brain",
		ConversationID:     uuid.NewString(),
		OriginConversation: originConv.String(),
	})
	taskNoBrain := &domain.Task{
		UserID:        user,
		ManagerDomain: "JJ",
		Title:         domain.AgentJobTitlePrefix + "no brain",
		Goal:          "job no brain",
		InputPayload:  pNoBrain,
		Priority:      domain.TaskPriorityNormalP2,
		Status:        domain.TaskStatusQueued,
		MaxRetries:    1,
	}
	createdNoBrain, err := env.TaskRepo.CreateTask(ctx, taskNoBrain)
	require.NoError(t, err)

	// Runnable tasks count should not increase for agent job without brain
	cnt, err := env.TaskRepo.CountRunnableTasks(ctx)
	require.NoError(t, err)
	assert.Equal(t, baseCount, cnt, "agent job without brain must not count as runnable task for EC2")

	// Host cannot claim it even with jj_brain
	hClaim, err := env.TaskRepo.ClaimNextTaskForHost(ctx, user, "host:test", []string{domain.HostCapJJBrain}, time.Minute, false)
	require.NoError(t, err)
	assert.Nil(t, hClaim, "host cannot claim agent job without jj_brain")

	// 2. Job with jj_brain
	pWithBrain, _ := json.Marshal(domain.AgentJobPayload{
		Kind:               "agent_job",
		Goal:               "job with brain",
		ConversationID:     uuid.NewString(),
		OriginConversation: originConv.String(),
		Requires:           []string{domain.HostCapJJBrain},
	})
	taskWithBrain := &domain.Task{
		UserID:        user,
		ManagerDomain: "JJ",
		Title:         domain.AgentJobTitlePrefix + "with brain",
		Goal:          "job with brain",
		InputPayload:  pWithBrain,
		Priority:      domain.TaskPriorityNormalP2,
		Status:        domain.TaskStatusQueued,
		MaxRetries:    1,
	}
	createdWithBrain, err := env.TaskRepo.CreateTask(ctx, taskWithBrain)
	require.NoError(t, err)

	require.NoError(t, repository.NewPostgresTaskRepository(env.DB.Pool).MarkAgentJobsWaitingForProvider(ctx))
	waiting, err := env.Engine.GetTask(ctx, createdNoBrain.ID)
	require.NoError(t, err)
	require.NotNil(t, waiting.WaitingReason)
	require.Equal(t, "provider_unavailable", *waiting.WaitingReason)
	brainJob, err := env.Engine.GetTask(ctx, createdWithBrain.ID)
	require.NoError(t, err)
	require.Nil(t, brainJob.WaitingReason)

	// Runnable count must increase by 1
	cnt, err = env.TaskRepo.CountRunnableTasks(ctx)
	require.NoError(t, err)
	assert.Equal(t, baseCount+1, cnt, "agent job with jj_brain must count as runnable task for EC2")

	// Host without jj_brain cannot claim it
	hClaimNoBrain, err := env.TaskRepo.ClaimNextTaskForHost(ctx, user, "host:plain", []string{"agent"}, time.Minute, false)
	require.NoError(t, err)
	assert.Nil(t, hClaimNoBrain, "host without jj_brain cannot claim job requiring jj_brain")

	// Host with jj_brain DOES claim it
	hClaimBrain, err := env.TaskRepo.ClaimNextTaskForHost(ctx, user, "host:brain", []string{domain.HostCapJJBrain}, time.Minute, false)
	require.NoError(t, err)
	require.NotNil(t, hClaimBrain, "host with jj_brain can claim job requiring jj_brain")
	assert.Equal(t, createdWithBrain.ID, hClaimBrain.ID)

	// 3. Complete the task and verify post to origin conversation
	err = env.Engine.CompleteTask(domain.WithTaskClaim(ctx, hClaimBrain.ID, hClaimBrain.ClaimGeneration), createdWithBrain.ID, "host:brain", json.RawMessage(`{"response":"Found 25 funds."}`))
	require.NoError(t, err)

	recent, err := store.RecentTurns(ctx, user, originConv, 5)
	require.NoError(t, err)
	require.Len(t, recent, 1)
	assert.Equal(t, "assistant", recent[0].Role)
	assert.Equal(t, "Job done: Found 25 funds.", recent[0].Text)

	// 4. Job that fails permanently
	taskFail := &domain.Task{
		UserID:        user,
		ManagerDomain: "JJ",
		Title:         domain.AgentJobTitlePrefix + "fail job",
		Goal:          "fail job",
		InputPayload:  pWithBrain,
		Priority:      domain.TaskPriorityNormalP2,
		Status:        domain.TaskStatusQueued,
		MaxRetries:    1,
	}
	createdFail, err := env.TaskRepo.CreateTask(ctx, taskFail)
	require.NoError(t, err)

	claimedFail, err := env.TaskRepo.ClaimNextTaskForHost(ctx, user, "host:brain", []string{domain.HostCapJJBrain}, time.Minute, false)
	require.NoError(t, err)
	require.NotNil(t, claimedFail)

	err = env.Engine.FailTask(domain.WithTaskClaim(ctx, claimedFail.ID, claimedFail.ClaimGeneration), createdFail.ID, "host:brain", "budget exceeded", false)
	require.NoError(t, err)

	recent, err = store.RecentTurns(ctx, user, originConv, 5)
	require.NoError(t, err)
	require.Len(t, recent, 2)
	assert.Equal(t, "Job failed: budget exceeded", recent[1].Text)

	_ = createdNoBrain
}
