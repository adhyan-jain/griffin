package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"

	"github.com/griffin/core/internal/agent"
	"github.com/griffin/core/internal/domain"
	"github.com/griffin/core/internal/worker"
)

// bedrockTaskExecutor runs background tasks through the Bedrock-backed agent tool loop
// (including web_search, read_page, and tracker/task tools).
type bedrockTaskExecutor struct {
	mu    sync.RWMutex
	agent *agent.Agent
}

func (e *bedrockTaskExecutor) SetAgent(a *agent.Agent) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.agent = a
}

func (e *bedrockTaskExecutor) Name() string { return "bedrock" }

func (e *bedrockTaskExecutor) IsHealthy(_ context.Context) (bool, error) {
	e.mu.RLock()
	a := e.agent
	e.mu.RUnlock()
	if a == nil || a.Model == nil {
		return false, errors.New("bedrock agent not ready")
	}
	return true, nil
}

func (e *bedrockTaskExecutor) Execute(ctx context.Context, task *domain.Task) (*worker.ExecutionResult, error) {
	start := time.Now()
	e.mu.RLock()
	a := e.agent
	e.mu.RUnlock()
	if a == nil || a.Model == nil {
		return &worker.ExecutionResult{
			ExecutionID:  uuid.New(),
			ProviderName: "bedrock",
			Status:       "FAILED",
			Error:        errors.New("bedrock agent is not configured"),
			Retryable:    true,
			Duration:     time.Since(start),
		}, nil
	}

	agCopy := *a
	agCopy.MaxRounds = 14
	agCopy.Deadline = 3 * time.Minute

	msg := strings.TrimSpace(task.Title)
	if g := strings.TrimSpace(task.Goal); g != "" && g != msg {
		msg = fmt.Sprintf("Task: %s\n\nGoal:\n%s", msg, g)
	}

	res, err := agCopy.Run(ctx, agent.Input{
		UserID:         task.UserID,
		ConversationID: task.ID,
		Message:        msg,
		Origin:         agent.OriginScheduled,
	})
	if err != nil {
		return &worker.ExecutionResult{
			ExecutionID:  uuid.New(),
			ProviderName: "bedrock",
			Status:       "FAILED",
			Error:        err,
			Retryable:    true,
			Duration:     time.Since(start),
		}, nil
	}

	out, _ := json.Marshal(map[string]string{"response": res.Reply})
	return &worker.ExecutionResult{
		ExecutionID:  uuid.New(),
		ProviderName: "bedrock",
		Status:       "SUCCESS",
		Output:       out,
		TextOutput:   res.Reply,
		Model:        "global.amazon.nova-2-lite-v1:0",
		Duration:     time.Since(start),
	}, nil
}
