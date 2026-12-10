package handlers

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/griffin/core/internal/agent"
	"github.com/griffin/core/internal/api/middleware"
	"github.com/griffin/core/internal/domain"
	"github.com/griffin/core/internal/runner"
	"github.com/griffin/core/internal/service"
)

type stateWake struct {
	state runner.RunnerState
	calls int
}

func (w *stateWake) TriggerWakeup(_ context.Context) error {
	w.calls++
	return nil
}

func (w *stateWake) Wake(_ context.Context) (runner.WakeOutcome, error) {
	w.calls++
	return runner.WakeSignaled, nil
}

func (w *stateWake) GetRunnerState(_ context.Context) (runner.RunnerState, error) {
	return w.state, nil
}

type recordingAgent struct {
	fakeAgent
	recordedUserTurns []string
	brainContextCalls int
}

func (r *recordingAgent) RecordUserTurn(_ context.Context, _, _ uuid.UUID, message string) (uuid.UUID, error) {
	r.recordedUserTurns = append(r.recordedUserTurns, message)
	return uuid.New(), nil
}

func (r *recordingAgent) BrainContext(_ context.Context, _, _ uuid.UUID) (string, error) {
	r.brainContextCalls++
	return "Brain system prompt context", nil
}

func TestJJChat_AgentAnswersEvenWhenEC2Warm(t *testing.T) {
	wake := &stateWake{state: runner.RunnerStateRunning}
	h, store, _ := newChat(wake, true)
	fa := &fakeAgent{res: &agent.Result{Reply: "Answer from Bedrock"}}
	h.WithAgent(fa)

	code, env := sendChat(t, h, uuid.New(), `{"message":"whats on my plate today"}`, nil)

	require.Equal(t, http.StatusOK, code)
	assert.Equal(t, "Answer from Bedrock", env.Data.Response)
	assert.Empty(t, store.tasks, "a warm worker must not take chat away from the configured agent")
}

func TestJJChat_BrainTurn_WhenEC2Warm(t *testing.T) {
	wake := &stateWake{state: runner.RunnerStateRunning}
	h, store, _ := newChat(wake, true)
	ag := &recordingAgent{fakeAgent: fakeAgent{err: errors.New("agent unavailable")}} // the brain is the fallback when the agent cannot answer
	h.WithAgent(ag)

	user := uuid.New()
	code, env := sendChat(t, h, user, `{"message":"what is the weather today?"}`, nil)

	require.Equal(t, http.StatusOK, code)
	assert.Equal(t, "conversation", env.Data.Kind)
	require.Len(t, store.tasks, 1)

	task := store.tasks[0]
	assert.Equal(t, domain.TaskPriorityCriticalP0, task.Priority)
	assert.Equal(t, "JJ", task.ManagerDomain)
	assert.Contains(t, task.Title, "JJ TURN - ")

	var payload struct {
		Kind           string   `json:"kind"`
		ConversationID string   `json:"conversation_id"`
		Message        string   `json:"message"`
		Context        string   `json:"context"`
		HostNotBefore  string   `json:"host_not_before"`
		Requires       []string `json:"requires"`
	}
	require.NoError(t, json.Unmarshal(task.InputPayload, &payload))
	assert.Equal(t, "jj_turn", payload.Kind)
	assert.Equal(t, "what is the weather today?", payload.Message)
	assert.Equal(t, "Brain system prompt context", payload.Context)
	assert.Equal(t, []string{domain.HostCapJJBrain}, payload.Requires)

	// Since EC2 is warm, host_not_before should be roughly now + 8s
	notBefore, err := time.Parse(time.RFC3339Nano, payload.HostNotBefore)
	require.NoError(t, err)
	assert.True(t, notBefore.After(time.Now().UTC().Add(5*time.Second)))

	require.Len(t, ag.recordedUserTurns, 1)
	assert.Equal(t, "what is the weather today?", ag.recordedUserTurns[0])
	assert.Equal(t, 1, ag.brainContextCalls)
}

func TestJJChat_BrainTurn_WhenEC2ColdAndLaptopOnline(t *testing.T) {
	wake := &stateWake{state: runner.RunnerStateStopped}
	h, store, _ := newChat(wake, true)
	ag := &recordingAgent{fakeAgent: fakeAgent{err: errors.New("agent unavailable")}} // the brain is the fallback when the agent cannot answer
	h.WithAgent(ag)
	h.WithDeviceCheck(func(_ context.Context, _ uuid.UUID, caps []string) bool {
		for _, c := range caps {
			if c == domain.HostCapJJBrain {
				return true
			}
		}
		return false
	})

	user := uuid.New()
	code, env := sendChat(t, h, user, `{"message":"run analysis on stock"}`, nil)

	require.Equal(t, http.StatusOK, code)
	assert.Equal(t, "conversation", env.Data.Kind)
	assert.Equal(t, 1, wake.calls, "runner wakeup triggered when EC2 cold")

	require.Len(t, store.tasks, 1)
	task := store.tasks[0]

	var payload struct {
		Kind          string `json:"kind"`
		HostNotBefore string `json:"host_not_before"`
	}
	require.NoError(t, json.Unmarshal(task.InputPayload, &payload))
	assert.Equal(t, "jj_turn", payload.Kind)

	// When EC2 is cold, coldWait is 0s by default: laptop takes immediately
	notBefore, err := time.Parse(time.RFC3339Nano, payload.HostNotBefore)
	require.NoError(t, err)
	assert.True(t, notBefore.Before(time.Now().UTC().Add(2*time.Second)))
}

func TestJJChat_BrainTurn_NeitherReachableFallsThroughToAgent(t *testing.T) {
	wake := &stateWake{state: runner.RunnerStateStopped}
	h, store, _ := newChat(wake, true)
	fa := &fakeAgent{res: &agent.Result{Reply: "Answer from Gemini inline"}}
	h.WithAgent(fa)
	// deviceCheck says no host has jj_brain
	h.WithDeviceCheck(func(context.Context, uuid.UUID, []string) bool { return false })

	user := uuid.New()
	code, env := sendChat(t, h, user, `{"message":"hello there"}`, nil)

	require.Equal(t, http.StatusOK, code)
	assert.Equal(t, "conversation", env.Data.Kind)
	assert.Equal(t, "Answer from Gemini inline", env.Data.Response)
	assert.Empty(t, store.tasks, "inline agent creates no task")
	assert.Equal(t, agent.OriginOwnerChat, fa.got.Origin)
}

type fakeDeadlineRepo struct {
	mockTaskRepoForTasksTest
	claimedTask *domain.Task
	completed   bool
	output      json.RawMessage
}

func (r *fakeDeadlineRepo) ClaimTaskByID(_ context.Context, taskID uuid.UUID, workerID string, _ time.Duration) (*domain.Task, error) {
	if r.claimedTask != nil && r.claimedTask.ID == taskID {
		r.claimedTask.Status = domain.TaskStatusRunning
		r.claimedTask.LeasedBy = &workerID
		return r.claimedTask, nil
	}
	return nil, nil
}

func (r *fakeDeadlineRepo) CompleteTask(_ context.Context, taskID uuid.UUID, workerID string, output json.RawMessage) error {
	r.completed = true
	r.output = output
	if r.claimedTask != nil && r.claimedTask.ID == taskID {
		r.claimedTask.Status = domain.TaskStatusCompleted
		r.claimedTask.OutputPayload = output
	}
	return nil
}

func (r *fakeDeadlineRepo) GetTaskByIDAndUser(_ context.Context, id, _ uuid.UUID) (*domain.Task, error) {
	if r.claimedTask != nil && r.claimedTask.ID == id {
		return r.claimedTask, nil
	}
	return nil, domain.ErrNotFound
}

func TestTaskHandler_GetTask_JJTurnDeadlineFallback(t *testing.T) {
	taskID := uuid.New()
	userID := uuid.New()
	convID := uuid.New()

	payload, _ := json.Marshal(map[string]any{
		"kind":            "jj_turn",
		"conversation_id": convID.String(),
		"message":         "hello overdue message",
	})

	task := &domain.Task{
		ID:           taskID,
		UserID:       userID,
		Status:       domain.TaskStatusQueued,
		CreatedAt:    time.Now().Add(-80 * time.Second), // older than 75s
		InputPayload: payload,
	}

	repo := &fakeDeadlineRepo{claimedTask: task, mockTaskRepoForTasksTest: mockTaskRepoForTasksTest{tasks: map[uuid.UUID]*domain.Task{taskID: task}}}
	engine := service.NewTaskEngine(repo, nil, nil)
	th := NewTaskHandler(engine, repo, nil, false)
	fa := &fakeAgent{res: &agent.Result{Reply: "Gemini fallback reply"}}
	th.WithAgent(fa)

	req := httptest.NewRequest(http.MethodGet, "/api/v1/tasks/"+taskID.String(), nil)
	req.SetPathValue("id", taskID.String())
	req = req.WithContext(context.WithValue(req.Context(), middleware.UserIDKey, userID))
	rec := httptest.NewRecorder()

	th.GetTask(rec, req)

	require.Equal(t, http.StatusOK, rec.Code)
	var env struct {
		Success bool        `json:"success"`
		Data    domain.Task `json:"data"`
	}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &env))

	assert.Equal(t, domain.TaskStatusCompleted, env.Data.Status)
	assert.True(t, repo.completed)
	assert.Contains(t, string(repo.output), "Gemini fallback reply")
}
