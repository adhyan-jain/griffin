package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"math/rand"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/griffin/core/internal/domain"
	"github.com/griffin/core/internal/policy"
	"github.com/griffin/core/internal/repository"
	"github.com/griffin/core/internal/system1"
)

// orchestratorWorkerID is the synthetic lease holder the JJ orchestrator uses for root tasks.
const orchestratorWorkerID = "JJ_ORCHESTRATOR"

// TaskEngine coordinates task lifecycle, dependencies, execution leases, and approvals.
type TaskEngine struct {
	taskRepo     repository.TaskRepository
	approvalRepo repository.ApprovalRepository
	logger       *slog.Logger
	notifier     FinishNotifier
	// ownerFacts returns the owner's verified profile; outreach messages are checked against it.
	ownerFacts func(ctx context.Context, userID uuid.UUID) string
	// onApplicationApproved is told when the owner approves an application draft, so it can be recorded.
	onApplicationApproved func(ctx context.Context, a *domain.Approval)
	// onSubmitFinished is told when a submit task completes, so the Applied tracker shows what really happened.
	onSubmitFinished func(ctx context.Context, task *domain.Task, output json.RawMessage) error
	// onDMFinished is told when a LinkedIn message task completes, so the Alumni list shows what really happened.
	onDMFinished func(ctx context.Context, task *domain.Task, output json.RawMessage) error
	// onPackageDecided is told when the owner approves or rejects an application package.
	onPackageDecided func(ctx context.Context, a *domain.Approval, approved bool)
	// onOutreachDecided is told when the owner approves or rejects an alumni outreach draft. Approving only records
	// the decision; nothing is sent.
	onOutreachDecided func(ctx context.Context, a *domain.Approval, approved bool)
	// onActionDecided is told about every decided approval; the agent runs an approved external action from it.
	onActionDecided func(ctx context.Context, a *domain.Approval, approved bool)
	// onPostingMissing is told when an application draft says its posting does not exist, so the listing is closed.
	onPostingMissing func(ctx context.Context, userID uuid.UUID, company, role string) error
	// onPostingMissingEffect receives the stable completion identity for replay-safe tracker updates.
	onPostingMissingEffect func(ctx context.Context, userID uuid.UUID, company, role string, effectID uuid.UUID) error
	// prepareJJTurn transforms a completed JJ turn output (grounding check, actions, turn append).
	prepareJJTurn func(ctx context.Context, task *domain.Task, output json.RawMessage) (json.RawMessage, *domain.CompletionPublication, func(context.Context) error, error)
	// onAgentJobComplete posts the finished job report to the origin chat.
	onAgentJobComplete func(ctx context.Context, task *domain.Task, output json.RawMessage) error
	// onAgentJobFail posts the failed job notice to the origin chat.
	onAgentJobFail func(ctx context.Context, task *domain.Task, reason string) error
	// permissionMemory records approval decisions and suggests auto-approve rules.
	permissionMemory *policy.Memory
	// qualityRepo persists task quality scores.
	qualityRepo repository.TaskQualityRepository
	// scorer computes quality score and verdict on completed tasks.
	scorer *system1.Scorer
}

// SetPermissionMemory sets the permission memory manager for learning approval patterns.
func (e *TaskEngine) SetPermissionMemory(m *policy.Memory) {
	e.permissionMemory = m
}

// SetQualityScorer attaches a task quality repository and scorer to the engine.
func (e *TaskEngine) SetQualityScorer(repo repository.TaskQualityRepository, scorer *system1.Scorer) {
	e.qualityRepo = repo
	e.scorer = scorer
}

// OnPackageDecided sets what happens when the owner decides on an application package.
func (e *TaskEngine) OnPackageDecided(f func(ctx context.Context, a *domain.Approval, approved bool)) {
	e.onPackageDecided = f
}

// OnOutreachDecided sets what happens when the owner decides on an alumni outreach draft.
func (e *TaskEngine) OnOutreachDecided(f func(ctx context.Context, a *domain.Approval, approved bool)) {
	e.onOutreachDecided = f
}

// OnActionDecided sets what happens when any approval is decided (the JJ agent's external actions run from here).
func (e *TaskEngine) OnActionDecided(f func(ctx context.Context, a *domain.Approval, approved bool)) {
	e.onActionDecided = f
}

// OnPostingMissing sets what happens when an application finds no posting.
func (e *TaskEngine) OnPostingMissing(f func(ctx context.Context, userID uuid.UUID, company, role string) error) {
	e.onPostingMissing = f
}

// OnPostingMissingEffect sets the idempotent completion-effect handler. It is
// preferred for durable completion replay; OnPostingMissing remains available
// for integrations that do not use the outbox.
func (e *TaskEngine) OnPostingMissingEffect(f func(ctx context.Context, userID uuid.UUID, company, role string, effectID uuid.UUID) error) {
	e.onPostingMissingEffect = f
}

// OnDMFinished sets what happens when a task that messages an alumnus completes.
func (e *TaskEngine) OnDMFinished(f func(ctx context.Context, task *domain.Task, output json.RawMessage) error) {
	e.onDMFinished = f
}

// OnSubmitFinished sets what happens when a task that submits an application completes.
func (e *TaskEngine) OnSubmitFinished(f func(ctx context.Context, task *domain.Task, output json.RawMessage) error) {
	e.onSubmitFinished = f
}

// OnApplicationApproved sets what happens when the owner approves an application draft.
func (e *TaskEngine) OnApplicationApproved(f func(ctx context.Context, a *domain.Approval)) {
	e.onApplicationApproved = f
}

// OnPrepareJJTurn sets what happens when a JJ turn task completes.
func (e *TaskEngine) OnPrepareJJTurn(f func(ctx context.Context, task *domain.Task, output json.RawMessage) (json.RawMessage, *domain.CompletionPublication, func(context.Context) error, error)) {
	e.prepareJJTurn = f
}

// OnAgentJobComplete sets what happens when an agent job task completes.
func (e *TaskEngine) OnAgentJobComplete(f func(ctx context.Context, task *domain.Task, output json.RawMessage) error) {
	e.onAgentJobComplete = f
}

// OnAgentJobFail sets what happens when an agent job task fails.
func (e *TaskEngine) OnAgentJobFail(f func(ctx context.Context, task *domain.Task, reason string) error) {
	e.onAgentJobFail = f
}

// FinishNotifier is told when a top-level task finishes, so the owner can be told. It must be quick and must
// never fail the task: errors are its own to log.
type FinishNotifier interface {
	TaskFinished(ctx context.Context, t *domain.Task)
}

// ApprovalNotifier is the optional second half of a FinishNotifier: it is told the moment any step, top-level or
// not, asks the owner for a decision, so an approval inside a plan is not left waiting unseen.
type ApprovalNotifier interface {
	ApprovalRequested(ctx context.Context, a *domain.Approval)
}

// SetNotifier turns on finish notifications.
func (e *TaskEngine) SetNotifier(n FinishNotifier) { e.notifier = n }

// notifyFinished tells the notifier about a task that has just reached a final state. Steps of a plan are not
// announced (the plan is), and a task that is being retried is not final.
func (e *TaskEngine) notifyFinished(ctx context.Context, taskID uuid.UUID) {
	if e.notifier == nil {
		return
	}
	t, err := e.taskRepo.GetTaskByID(ctx, taskID)
	if err != nil || t == nil || t.ParentID != nil || !t.IsTerminal() {
		return
	}
	// The request may end the moment its response is sent; give the notification its own short deadline.
	nctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 8*time.Second)
	defer cancel()
	e.notifier.TaskFinished(nctx, t)
}

// NewTaskEngine constructs a new TaskEngine.
func NewTaskEngine(taskRepo repository.TaskRepository, approvalRepo repository.ApprovalRepository, logger *slog.Logger) *TaskEngine {
	if logger == nil {
		logger = slog.Default()
	}
	return &TaskEngine{
		taskRepo:     taskRepo,
		approvalRepo: approvalRepo,
		logger:       logger,
	}
}

// CreateTask registers a new task, links any prerequisite dependencies, and sets its initial state.
func (e *TaskEngine) CreateTask(ctx context.Context, task *domain.Task, dependencyIDs []uuid.UUID) (*domain.Task, error) {
	if err := task.Validate(); err != nil {
		return nil, err
	}

	if intent := domain.PhoneLaunchOf(task); intent != nil {
		now := time.Now()
		if task.DeadlineAt == nil || !task.DeadlineAt.After(now) || task.DeadlineAt.After(now.Add(domain.PhoneLaunchWindow)) ||
			intent.Package != domain.SpotifyPackage || !strings.HasPrefix(intent.WorkerID, "host:") ||
			len(intent.Requires) != 1 || intent.Requires[0] != domain.HostCapPhoneApps {
			return nil, fmt.Errorf("%w: a fresh phone launch requires a permitted phone, package and deadline", domain.ErrValidation)
		}
	}
	// 1. Determine initial status based on dependencies if not explicitly pre-set
	if task.Status != domain.TaskStatusRunning && task.Status != domain.TaskStatusAwaitingApproval {
		initialStatus := domain.TaskStatusQueued
		if len(dependencyIDs) > 0 {
			initialStatus = domain.TaskStatusWaitingForDependency
		}
		task.Status = initialStatus
	}

	// 2. Persist task (ToolModeFor resolves tool mode dynamically without mutating stored payload)

	// 3. Persist task
	created, err := e.taskRepo.CreateTask(ctx, task)
	if err != nil {
		if errors.Is(err, domain.ErrIdempotentConflict) {
			e.logger.Warn("Idempotent task submission detected", "user_id", task.UserID, "key", task.IdempotencyKey)
			return nil, domain.ErrIdempotentConflict
		}
		return nil, fmt.Errorf("task_engine: create task: %w", err)
	}

	// 3. Link dependencies
	for _, depID := range dependencyIDs {
		if err := e.taskRepo.AddDependency(ctx, created.ID, depID); err != nil {
			return nil, fmt.Errorf("task_engine: add dependency: %w", err)
		}
	}

	// If dependencies were specified, check if they are already completed (e.g., historical tasks)
	if len(dependencyIDs) > 0 {
		allDone, err := e.taskRepo.CheckDependenciesCompleted(ctx, created.ID)
		if err == nil && allDone {
			created.Status = domain.TaskStatusQueued
			_ = e.taskRepo.UpdateTask(ctx, created)
		}
	}

	// 4. Record creation event
	meta, _ := json.Marshal(map[string]any{
		"dependencies": dependencyIDs,
		"priority":     created.Priority,
	})
	_ = e.taskRepo.RecordEvent(ctx, &domain.TaskEvent{
		TaskID:    created.ID,
		EventType: "STATUS_CHANGE",
		Message:   fmt.Sprintf("Task created in status %s", created.Status),
		Metadata:  meta,
	})

	return created, nil
}

// GetTask retrieves a task by ID.
func (e *TaskEngine) GetTask(ctx context.Context, taskID uuid.UUID) (*domain.Task, error) {
	return e.taskRepo.GetTaskByID(ctx, taskID)
}

// GetTaskForUser retrieves a task by ID scoped to a specific user.
func (e *TaskEngine) GetTaskForUser(ctx context.Context, taskID uuid.UUID, userID uuid.UUID) (*domain.Task, error) {
	return e.taskRepo.GetTaskByIDAndUser(ctx, taskID, userID)
}

// GetTaskByIdempotencyKey returns the user's live task that holds the idempotency key.
func (e *TaskEngine) GetTaskByIdempotencyKey(ctx context.Context, userID uuid.UUID, key string) (*domain.Task, error) {
	return e.taskRepo.GetTaskByIdempotencyKey(ctx, userID, key)
}

// ListTasks lists tasks matching the filter criteria.
func (e *TaskEngine) ListTasks(ctx context.Context, filter repository.TaskFilter) ([]*domain.Task, error) {
	return e.taskRepo.ListTasks(ctx, filter)
}

// UpdateTask updates an existing task record.
func (e *TaskEngine) UpdateTask(ctx context.Context, task *domain.Task) error {
	return e.taskRepo.UpdateTask(ctx, task)
}

// ClaimTask atomically leases the next available QUEUED task.
func (e *TaskEngine) ClaimTask(ctx context.Context, workerID string, leaseDuration time.Duration) (*domain.Task, error) {
	task, err := e.taskRepo.ClaimNextTask(ctx, workerID, leaseDuration)
	if err != nil {
		return nil, fmt.Errorf("task_engine: claim task: %w", err)
	}
	if task == nil {
		return nil, nil // No task in queue
	}

	meta, _ := json.Marshal(map[string]any{
		"worker_id":        workerID,
		"lease_expires_at": task.LeaseExpiresAt,
	})
	_ = e.taskRepo.RecordEvent(ctx, &domain.TaskEvent{
		TaskID:    task.ID,
		EventType: "STATUS_CHANGE",
		Message:   fmt.Sprintf("Task claimed by worker %s", workerID),
		Metadata:  meta,
	})

	return task, nil
}

// Heartbeat renews an active task lease for a running worker.
func (e *TaskEngine) Heartbeat(ctx context.Context, taskID uuid.UUID, workerID string, leaseDuration time.Duration) error {
	err := e.taskRepo.RenewLease(ctx, taskID, workerID, leaseDuration)
	if err != nil {
		return fmt.Errorf("task_engine: heartbeat: %w", err)
	}
	return nil
}

// DeferForProvider keeps a leased task retryable while its inference provider is out of quota.
// It preserves the task's retry budget and records the wait in the same database statement.
func (e *TaskEngine) DeferForProvider(ctx context.Context, taskID uuid.UUID, workerID string, retryAfter time.Duration) error {
	if retryAfter <= 0 {
		retryAfter = 15 * time.Minute
	}
	deferer, ok := e.taskRepo.(interface {
		DeferForProvider(context.Context, uuid.UUID, string, time.Time) error
	})
	if !ok {
		return errors.New("task repository cannot defer provider work")
	}
	return deferer.DeferForProvider(ctx, taskID, workerID, time.Now().UTC().Add(retryAfter))
}

// CompleteTask marks a task as COMPLETED and unblocks any eligible downstream dependent tasks.
func (e *TaskEngine) CompleteTask(ctx context.Context, taskID uuid.UUID, workerID string, output json.RawMessage) error {
	if workerID != orchestratorWorkerID && domain.IsEmptyOutput(output) {
		return errors.Join(domain.ErrValidation, errors.New("task output is empty: a task cannot be completed without a result"))
	}
	var publish func(context.Context) error
	var publication *domain.CompletionPublication
	task, err := e.taskRepo.GetTaskByID(ctx, taskID)
	if err != nil {
		return err
	}
	if intent := domain.PhoneLaunchOf(task); intent != nil {
		generation := domain.TaskClaimGeneration(ctx, taskID)
		output = intent.VerifiedOutput(task, workerID, output)
		if generation == nil || *generation != task.ClaimGeneration || output == nil {
			return fmt.Errorf("%w: matching Android launch receipt required", domain.ErrValidation)
		}
	}
	if intent := domain.SpotifyPlayOf(task); intent != nil {
		output = intent.VerifiedOutput(task, workerID, output)
		if output == nil {
			return fmt.Errorf("%w: matching Spotify playback receipt required", domain.ErrValidation)
		}
	}
	if e.prepareJJTurn != nil && domain.IsJJTurn(task) {
		output, publication, publish, err = e.prepareJJTurn(ctx, task, output)
		if err != nil {
			return err
		}
	}
	if writer, ok := e.taskRepo.(interface {
		CompleteTaskWithPublication(context.Context, uuid.UUID, string, json.RawMessage, *domain.CompletionPublication) error
	}); ok && publication != nil {
		if err := writer.CompleteTaskWithPublication(ctx, taskID, workerID, output, publication); err != nil {
			return fmt.Errorf("task_engine: complete with publication: %w", err)
		}
		publish = nil // PostgreSQL also removed this task's working-set checkpoint atomically.
	} else if err := e.taskRepo.CompleteTask(ctx, taskID, workerID, output); err != nil {
		return fmt.Errorf("task_engine: complete task: %w", err)
	}
	if publish != nil {
		if err := publish(ctx); err != nil {
			e.logger.Error("Could not publish committed JJ turn", "task_id", taskID, "error", err)
		}
	}
	if e.onAgentJobComplete != nil {
		if task, err := e.taskRepo.GetTaskByID(ctx, taskID); err == nil && task != nil && domain.IsAgentJob(task.Title) {
			if err := e.onAgentJobComplete(ctx, task, output); err != nil {
				e.logger.Error("Could not publish committed job result", "task_id", taskID, "error", err)
			}
		}
	}
	e.createProposals(ctx, taskID, output)

	if e.scorer != nil && e.qualityRepo != nil {
		if t, gerr := e.taskRepo.GetTaskByID(ctx, taskID); gerr == nil && t != nil {
			instruction := strings.TrimSpace(t.Goal)
			if instruction == "" {
				instruction = strings.TrimSpace(t.Title)
			}
			var inMap map[string]any
			if len(t.InputPayload) > 0 {
				_ = json.Unmarshal(t.InputPayload, &inMap)
				if p, ok := inMap["prompt"].(string); ok && strings.TrimSpace(p) != "" {
					instruction = strings.TrimSpace(p)
				} else if inst, ok := inMap["instruction"].(string); ok && strings.TrimSpace(inst) != "" {
					instruction = strings.TrimSpace(inst)
				}
			}

			outStr := domain.ResultText(output)
			if outStr == "" {
				outStr = string(output)
			}

			var outMap map[string]any
			if len(output) > 0 {
				_ = json.Unmarshal(output, &outMap)
			}

			var actions []string
			if rawActions, ok := outMap["actions"].([]any); ok {
				for _, a := range rawActions {
					if s, ok := a.(string); ok && s != "" {
						actions = append(actions, s)
					}
				}
			}
			if events, err := e.taskRepo.GetEvents(ctx, taskID); err == nil {
				for _, ev := range events {
					if ev.EventType == "TOOL_CALLED" || strings.EqualFold(ev.EventType, "tool_call") {
						if ev.Message != "" {
							actions = append(actions, ev.Message)
						}
					}
				}
			}

			var artifacts []string
			if rawArts, ok := outMap["artifacts"].([]any); ok {
				for _, a := range rawArts {
					if s, ok := a.(string); ok && s != "" {
						artifacts = append(artifacts, s)
					}
				}
			}

			var grounding []string
			if rawGrounding, ok := outMap["grounding"].([]any); ok {
				for _, g := range rawGrounding {
					if s, ok := g.(string); ok && s != "" {
						grounding = append(grounding, s)
					}
				}
			}
			if rawGrounding, ok := inMap["grounding"].([]any); ok {
				for _, g := range rawGrounding {
					if s, ok := g.(string); ok && s != "" {
						grounding = append(grounding, s)
					}
				}
			}

			scoreRes := e.scorer.Score(system1.ScoreInput{
				Instruction: instruction,
				Output:      outStr,
				Actions:     actions,
				Grounding:   grounding,
				Artifacts:   artifacts,
			})

			q := &domain.TaskQuality{
				TaskID:  taskID,
				UserID:  t.UserID,
				Score:   scoreRes.Score,
				Verdict: scoreRes.Verdict,
				Reasons: scoreRes.Reasons,
				Scorer:  "system1",
			}
			if rerr := e.qualityRepo.Record(ctx, q); rerr != nil {
				e.logger.Warn("Failed to record task quality", "task_id", taskID, "error", rerr)
			}
		}
	}

	// Unblock dependent tasks
	blockedChildIDs, err := e.taskRepo.GetDependentTasks(ctx, taskID)
	if err == nil {
		for _, childID := range blockedChildIDs {
			unblocked, err := e.taskRepo.UnblockTaskIfEligible(ctx, childID)
			if err == nil && unblocked {
				e.logger.Info("Unblocked dependent task", "child_task_id", childID, "parent_task_id", taskID)
				_ = e.taskRepo.RecordEvent(ctx, &domain.TaskEvent{
					TaskID:    childID,
					EventType: "STATUS_CHANGE",
					Message:   "Dependencies fulfilled; task transitioned to QUEUED",
					Metadata:  json.RawMessage("{}"),
				})
			}
		}
	}

	// Schedule recurrence if the task defines a cadence
	if t, err := e.taskRepo.GetTaskByID(ctx, taskID); err == nil && t != nil {
		e.ScheduleNextCadence(ctx, t)
	}

	e.notifyFinished(ctx, taskID)
	return nil
}

// ApplyCompletionEffect replays integrations written atomically with task completion.
// Effect identity is stable per task, so integrations should treat replay as idempotent.
func (e *TaskEngine) ApplyCompletionEffect(ctx context.Context, effect repository.CompletionEffect) error {
	if effect.Type != "task_completed" {
		return fmt.Errorf("unsupported completion effect type %q", effect.Type)
	}
	var payload struct {
		Title  string          `json:"title"`
		Input  json.RawMessage `json:"input"`
		Output json.RawMessage `json:"output"`
	}
	if err := json.Unmarshal(effect.Payload, &payload); err != nil {
		return err
	}
	if payload.Title == "" || len(payload.Input) == 0 {
		return fmt.Errorf("completion effect is missing its committed task snapshot")
	}
	t := &domain.Task{ID: effect.TaskID, UserID: effect.UserID, Title: payload.Title, InputPayload: payload.Input}
	if e.onDMFinished != nil {
		if _, _, ok := domain.AlumniDMOf(t.Title); ok {
			if err := e.onDMFinished(ctx, t, payload.Output); err != nil {
				return err
			}
		}
	}
	if e.onSubmitFinished != nil {
		if company, _ := domain.SubmitOf(t.InputPayload); company != "" {
			if err := e.onSubmitFinished(ctx, t, payload.Output); err != nil {
				return err
			}
		}
	}
	if (e.onPostingMissingEffect != nil || e.onPostingMissing != nil) && domain.IsApplyTask(payload.Input) && domain.PostingNotFound(domain.OutputText(payload.Output)) {
		var in struct {
			ApplyFor struct {
				Company string `json:"company"`
				Role    string `json:"role"`
			} `json:"apply_for"`
		}
		if err := json.Unmarshal(payload.Input, &in); err != nil {
			return err
		}
		if e.onPostingMissingEffect != nil {
			if err := e.onPostingMissingEffect(ctx, effect.UserID, in.ApplyFor.Company, in.ApplyFor.Role, effect.TaskID); err != nil {
				return err
			}
		} else if err := e.onPostingMissing(ctx, effect.UserID, in.ApplyFor.Company, in.ApplyFor.Role); err != nil {
			return err
		}
	}
	return nil
}

// ScheduleNextCadence creates the next QUEUED occurrence for a task whose input_payload defines a non-empty
// "cadence" field, preserving thread_id and follow_up_of. Safe to call after completion, permanent failure, or
// device-wait expiry so recurring routines never die silently after one missed run.
func (e *TaskEngine) ScheduleNextCadence(ctx context.Context, t *domain.Task) {
	if e == nil || e.taskRepo == nil || t == nil || len(t.InputPayload) == 0 {
		return
	}
	nextTask := domain.NextCadenceTask(t, time.Now().UTC())
	if nextTask == nil {
		return
	}
	rootID, _ := domain.ThreadOf(t)
	nextRun := nextTask.ScheduledFor
	if created, err := e.taskRepo.CreateTask(ctx, nextTask); err == nil {
		e.logger.Info("Scheduled next recurring task run",
			"task_id", created.ID, "parent_task_id", t.ID, "thread_id", rootID, "title", t.Title, "scheduled_for", nextRun)
	} else if !errors.Is(err, domain.ErrIdempotentConflict) {
		e.logger.Warn("Failed to schedule next recurring task run", "task_id", t.ID, "error", err)
	}
}

// FailTask marks a task execution as failed, scheduling a retry with exponential backoff if retries remain.
func (e *TaskEngine) FailTask(ctx context.Context, taskID uuid.UUID, workerID string, reason string, retryable bool) error {
	task, err := e.taskRepo.GetTaskByID(ctx, taskID)
	if err != nil {
		return fmt.Errorf("task_engine: fail task lookup: %w", err)
	}

	if domain.PhoneLaunchOf(task) != nil {
		retryable = false
	}
	// Calculate exponential backoff with jitter
	backoff := calculateBackoff(task.RetryCount, reason)

	err = e.taskRepo.FailTask(ctx, taskID, workerID, reason, retryable, backoff)
	if err != nil {
		return fmt.Errorf("task_engine: fail task update: %w", err)
	}

	permanent := false
	eventType := "RETRY"
	msg := fmt.Sprintf("Task failed (retryable): %s. Scheduled retry in %s", reason, backoff)
	if !retryable || task.RetryCount+1 >= task.MaxRetries {
		permanent = true
		eventType = "STATUS_CHANGE"
		msg = fmt.Sprintf("Task failed permanently: %s", reason)

		// Cascade cancellation to dependent children
		e.cascadeCancelDownstream(ctx, taskID, fmt.Sprintf("Prerequisite task %s failed", taskID))
	}

	_ = e.taskRepo.RecordEvent(ctx, &domain.TaskEvent{
		TaskID:    taskID,
		EventType: eventType,
		Message:   msg,
		Metadata:  json.RawMessage("{}"),
	})

	if permanent {
		if e.onAgentJobFail != nil && domain.IsAgentJob(task.Title) {
			_ = e.onAgentJobFail(ctx, task, reason)
		}
		e.ScheduleNextCadence(ctx, task)
		e.notifyFinished(ctx, taskID)
	}
	return nil
}

// CancelTask aborts an active or pending task and cascades cancellation to all blocked dependent children.
func (e *TaskEngine) CancelTask(ctx context.Context, taskID uuid.UUID, reason string) error {
	err := e.taskRepo.CancelTask(ctx, taskID, reason)
	if err != nil {
		return fmt.Errorf("task_engine: cancel task: %w", err)
	}

	_ = e.taskRepo.RecordEvent(ctx, &domain.TaskEvent{
		TaskID:    taskID,
		EventType: "STATUS_CHANGE",
		Message:   fmt.Sprintf("Task cancelled: %s", reason),
		Metadata:  json.RawMessage("{}"),
	})

	// Cascade cancellation to dependent children
	e.cascadeCancelDownstream(ctx, taskID, fmt.Sprintf("Prerequisite task %s was cancelled", taskID))

	// Cancelling a parent (e.g. the JJ orchestration root) must not leave its children runnable.
	e.cascadeCancelChildren(ctx, taskID, fmt.Sprintf("Parent task %s was cancelled", taskID))

	return nil
}

// RecordOwnerCommand writes one line to the task's event log saying the owner changed it by a chat command.
func (e *TaskEngine) RecordOwnerCommand(ctx context.Context, taskID uuid.UUID, message string) {
	_ = e.taskRepo.RecordEvent(ctx, &domain.TaskEvent{
		TaskID:    taskID,
		EventType: "LOG",
		Message:   message,
		Metadata:  json.RawMessage("{}"),
	})
}

// ResumeTask re-queues a failed or cancelled standalone task and records the event.
func (e *TaskEngine) ResumeTask(ctx context.Context, taskID uuid.UUID) error {
	if err := e.taskRepo.ResumeTask(ctx, taskID); err != nil {
		return fmt.Errorf("task_engine: resume task: %w", err)
	}
	_ = e.taskRepo.RecordEvent(ctx, &domain.TaskEvent{
		TaskID:    taskID,
		EventType: "STATUS_CHANGE",
		Message:   "Task resumed by user",
		Metadata:  json.RawMessage("{}"),
	})
	return nil
}

// DeleteTask permanently removes a finished task and its subtasks.
func (e *TaskEngine) DeleteTask(ctx context.Context, taskID uuid.UUID) error {
	if err := e.taskRepo.DeleteTaskTree(ctx, taskID); err != nil {
		return fmt.Errorf("task_engine: delete task: %w", err)
	}
	return nil
}

// cascadeCancelChildren cancels every non-terminal child (parent_id link) of a cancelled task.
func (e *TaskEngine) cascadeCancelChildren(ctx context.Context, parentID uuid.UUID, reason string) {
	children, err := e.taskRepo.ListTasks(ctx, repository.TaskFilter{ParentID: &parentID, Limit: 1000})
	if err != nil {
		e.logger.Warn("task_engine: list children for cancel cascade failed", "parent_id", parentID, "error", err)
		return
	}
	for _, child := range children {
		if err := e.taskRepo.CancelTask(ctx, child.ID, reason); err != nil {
			continue // already terminal
		}
		_ = e.taskRepo.RecordEvent(ctx, &domain.TaskEvent{
			TaskID:    child.ID,
			EventType: "STATUS_CHANGE",
			Message:   fmt.Sprintf("Cascaded cancellation: %s", reason),
			Metadata:  json.RawMessage("{}"),
		})
		e.cascadeCancelDownstream(ctx, child.ID, reason)
		e.cascadeCancelChildren(ctx, child.ID, reason)
	}
}

// RequestApproval pauses task execution and registers an approval gate requiring human sign-off.
func (e *TaskEngine) RequestApproval(ctx context.Context, taskID uuid.UUID, approval *domain.Approval) error {
	if err := e.taskRepo.TransitionToApproval(ctx, taskID, approval); err != nil {
		return err
	}
	e.notifyApproval(ctx, approval)
	return nil
}

func (e *TaskEngine) notifyApproval(ctx context.Context, approval *domain.Approval) {
	if an, ok := e.notifier.(ApprovalNotifier); ok && an != nil {
		nctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 8*time.Second)
		defer cancel()
		an.ApprovalRequested(nctx, approval)
	}
}

// HasApprovedAction reports whether the task's owner has approved the given action type for this task.
// It is how a task that wants to act on the user's behalf proves it was allowed to.
func (e *TaskEngine) HasApprovedAction(ctx context.Context, task *domain.Task, actionType string) (bool, error) {
	st := domain.ApprovalStatusApproved
	list, err := e.approvalRepo.ListApprovals(ctx, task.UserID, &st)
	if err != nil {
		return false, fmt.Errorf("task_engine: list approvals: %w", err)
	}
	for _, a := range list {
		if a.TaskID == task.ID && a.ActionType == actionType {
			return true, nil
		}
	}
	return false, nil
}

// ApprovedApproval returns the newest approved approval of this type for the task, or nil when there is none.
func (e *TaskEngine) ApprovedApproval(ctx context.Context, task *domain.Task, actionType string) (*domain.Approval, error) {
	st := domain.ApprovalStatusApproved
	list, err := e.approvalRepo.ListApprovals(ctx, task.UserID, &st)
	if err != nil {
		return nil, fmt.Errorf("task_engine: list approvals: %w", err)
	}
	var found *domain.Approval
	for _, a := range list {
		if a.TaskID == task.ID && a.ActionType == actionType && (found == nil || a.CreatedAt.After(found.CreatedAt)) {
			found = a
		}
	}
	return found, nil
}

// createProposals turns the proposals an initiative task ended its answer with into tasks held on the owner's
// Approvals page. Each is a child that depends on the proposing task and waits for approval; approving it runs it,
// rejecting it cancels it. A proposal that is already waiting (the same title) is not made twice, so a daily
// routine does not pile up copies. It never blocks the proposing task from completing.
func (e *TaskEngine) createProposals(ctx context.Context, taskID uuid.UUID, output json.RawMessage) error {
	parent, err := e.taskRepo.GetTaskByID(ctx, taskID)
	if err != nil {
		return err
	}
	if parent == nil || !domain.IsProposingTask(parent) {
		return nil
	}
	proposals := domain.ParseProposals(domain.OutputText(output))
	if len(proposals) == 0 {
		return nil
	}
	waiting := map[string]bool{}
	st := domain.TaskStatusAwaitingApproval
	uid := parent.UserID
	if held, lerr := e.taskRepo.ListTasks(ctx, repository.TaskFilter{UserID: &uid, Status: &st, Limit: 500}); lerr == nil {
		for _, t := range held {
			waiting[strings.ToLower(t.Title)] = true
		}
	} else {
		return lerr
	}
	outreach := domain.IsOutreachTask(parent)
	var rejected []string
	for _, p := range proposals {
		if waiting[strings.ToLower(p.Title)] {
			continue
		}
		if outreach || p.Contact != nil {
			problems := e.checkOutreach(ctx, parent.UserID, p)
			if len(problems) > 0 {
				rejected = append(rejected, p.Title+": "+strings.Join(problems, "; "))
				continue
			}
			if !domain.IsResumeFile(p.Resume) {
				p.Resume = ""
			}
			// The owner sends it by hand: no act tier, no agent, and the task is answered in code (HandOverOutreach).
			p.Goal, p.Act = domain.OutreachManualGoal(*p.Contact, p.Resume), false
		}
		child := &domain.Task{
			ID: uuid.NewSHA1(uuid.NameSpaceOID, []byte("proposal:"+parent.ID.String()+":"+strings.ToLower(strings.TrimSpace(p.Title)))), UserID: parent.UserID, ParentID: &parent.ID, Title: p.Title, Goal: p.Goal,
			ManagerDomain: parent.ManagerDomain, Priority: parent.Priority, MaxRetries: 2,
			InputPayload: json.RawMessage(`{"proposed_by":"` + parent.ID.String() + `"}`),
		}
		if p.Contact != nil || strings.HasPrefix(p.Title, domain.AlumniDMPrefix) {
			child.MaxRetries = 0 // a retry could message the same person twice
		}
		if p.Act {
			// An approved act proposal runs with tools on the laptop host, which is where messages are sent from.
			child.InputPayload = json.RawMessage(`{"proposed_by":"` + parent.ID.String() + `","requires":["agent"],"tool_mode":"act"}`)
		}
		text := p.Why
		if text != "" {
			text += "\n\n"
		}
		if domain.IsOutreachSendTask(child) {
			text += "If you approve, Griffin hands you this message to send yourself:\n" + p.Goal
		} else {
			text += "What Griffin will do if you approve:\n" + p.Goal
		}
		payload, _ := json.Marshal(map[string]string{"text": text, "title": p.Title})
		actionType, risk := domain.ProposalApprovalAction, domain.ApprovalRiskLow
		if p.Act {
			// Approving this also grants the act tier for exactly this task, which is what lets a push run.
			actionType, risk = domain.ToolApprovalAction, domain.ApprovalRiskHigh
		}
		approval := &domain.Approval{
			ID: uuid.NewSHA1(uuid.NameSpaceOID, []byte("proposal-approval:"+child.ID.String())), UserID: parent.UserID, TaskID: child.ID, ActionType: actionType,
			RiskLevel: risk, Summary: p.Title, ActionPayload: payload,
		}
		child.Status = domain.TaskStatusAwaitingApproval
		if err := e.taskRepo.CreateHeldProposal(ctx, child, approval); err != nil {
			if errors.Is(err, domain.ErrIdempotentConflict) {
				continue
			}
			return err
		}
		waiting[strings.ToLower(p.Title)] = true
		e.notifyApproval(ctx, approval)
	}
	if len(rejected) > 0 {
		return e.taskRepo.RecordEvent(ctx, &domain.TaskEvent{
			TaskID: parent.ID, EventType: "LOG", Metadata: json.RawMessage("{}"),
			Message: "Griffin did not ask you about these, because they break the outreach rules:\n- " + strings.Join(rejected, "\n- "),
		})
	}
	return nil
}

// SetOwnerFacts gives the engine the owner's verified profile, which every outreach message is checked against.
func (e *TaskEngine) SetOwnerFacts(f func(ctx context.Context, userID uuid.UUID) string) {
	e.ownerFacts = f
}

// OwnerFacts is the owner's verified profile as outreach is checked against it, or "" when none is wired.
func (e *TaskEngine) OwnerFacts(ctx context.Context, userID uuid.UUID) string {
	if e == nil || e.ownerFacts == nil {
		return ""
	}
	return e.ownerFacts(ctx, userID)
}

// checkOutreach applies the outreach rules to one proposal. Without the owner's verified profile nothing can be
// checked, so nothing is proposed.
func (e *TaskEngine) checkOutreach(ctx context.Context, userID uuid.UUID, p domain.Proposal) []string {
	if p.Contact == nil {
		return []string{"no contact details (name, title, company, profile link and message)"}
	}
	facts := ""
	if e.ownerFacts != nil {
		facts = e.ownerFacts(ctx, userID)
	}
	if strings.TrimSpace(facts) == "" {
		return []string{"no verified owner profile to check the message against"}
	}
	return domain.CheckOutreach(*p.Contact, facts)
}

// DeferToHost hands a running task back to the queue for a laptop host, because the process holding it cannot do
// what it needs (open pages, clone repos). The cloud worker has no tools, so work that needs them would otherwise
// be done as text and look finished. It returns true when the task was handed over.
func (e *TaskEngine) DeferToHost(ctx context.Context, task *domain.Task) bool {
	d, ok := e.taskRepo.(interface {
		DeferToHost(ctx context.Context, taskID uuid.UUID) error
	})
	if !ok || task == nil {
		return false
	}
	if err := d.DeferToHost(ctx, task.ID); err != nil {
		e.logger.Warn("Could not hand a task to a host", "task_id", task.ID, "error", err)
		return false
	}
	_ = e.taskRepo.RecordEvent(ctx, &domain.TaskEvent{
		TaskID: task.ID, EventType: "STATUS_CHANGE", Metadata: json.RawMessage("{}"),
		Message: "This needs tools the cloud worker does not have; waiting for a laptop host",
	})
	return true
}

// HoldApplicationDraft stops a finished application draft at the owner's Approvals page instead of completing the
// task, whichever process ran it. It returns true when the task was paused for approval; false means the caller
// completes the task as usual (not an application, no draft text, or the owner already approved a draft).
func (e *TaskEngine) HoldApplicationDraft(ctx context.Context, task *domain.Task, output json.RawMessage) (bool, error) {
	if task == nil || !domain.IsApplyTask(task.InputPayload) {
		return false, nil
	}
	draft := strings.TrimSpace(domain.OutputText(output))
	if draft == "" {
		return false, nil
	}
	a, err := e.ApprovedApproval(ctx, task, domain.ApplyDraftApprovalAction)
	if err != nil {
		return false, err
	}
	if a != nil {
		return false, nil
	}
	var p struct {
		ApplyFor struct{ Company, Role string } `json:"apply_for"`
	}
	_ = json.Unmarshal(task.InputPayload, &p)
	if domain.PostingNotFound(draft) {
		return false, nil
	}
	if err := e.RequestApproval(ctx, task.ID, domain.ApplyDraftApproval(task, draft)); err != nil {
		return false, err
	}
	e.logger.Info("Application drafted; paused for the owner's review", "task_id", task.ID)
	// The posting is real, so now it is worth finding people for a referral.
	if p.ApplyFor.Company != "" {
		rt, rg, rp := domain.ReferralTaskFor(p.ApplyFor.Company, p.ApplyFor.Role)
		if _, err := e.CreateTask(ctx, &domain.Task{
			ID: uuid.New(), UserID: task.UserID, ParentID: &task.ID, Title: rt, Goal: rg,
			ManagerDomain: "career", Priority: task.Priority, InputPayload: rp, MaxRetries: 1,
		}, nil); err != nil {
			e.logger.Warn("Could not start the referral search", "task_id", task.ID, "error", err)
		}
	}
	return true, nil
}

// FinishApprovedApplication completes an application task whose draft the owner approved, with the draft held on
// the approval, so the draft is not written again. Nothing is submitted. It returns true when the task was finished.
func (e *TaskEngine) FinishApprovedApplication(ctx context.Context, task *domain.Task, workerID string) bool {
	if task == nil || !domain.IsApplyTask(task.InputPayload) {
		return false
	}
	a, err := e.ApprovedApproval(ctx, task, domain.ApplyDraftApprovalAction)
	if err != nil || a == nil {
		return false
	}
	var p struct {
		Text string `json:"text"`
	}
	if json.Unmarshal(a.ActionPayload, &p) != nil || strings.TrimSpace(p.Text) == "" {
		return false
	}
	out, _ := json.Marshal(map[string]string{"response": p.Text})
	if err := e.CompleteTask(ctx, task.ID, workerID, out); err != nil {
		e.logger.Error("Could not complete an approved application", "task_id", task.ID, "error", err)
		return false
	}
	return true
}

// ApprovedDraftTasks returns the tasks whose application draft the owner approved.
func (e *TaskEngine) ApprovedDraftTasks(ctx context.Context, userID uuid.UUID) map[uuid.UUID]bool {
	st := domain.ApprovalStatusApproved
	list, err := e.approvalRepo.ListApprovals(ctx, userID, &st)
	out := map[uuid.UUID]bool{}
	if err != nil {
		return out
	}
	for _, a := range list {
		if a.ActionType == domain.ApplyDraftApprovalAction {
			out[a.TaskID] = true
		}
	}
	return out
}

// ApprovedActionTypes lists the action types the owner has approved for this task.
func (e *TaskEngine) ApprovedActionTypes(ctx context.Context, task *domain.Task) ([]string, error) {
	st := domain.ApprovalStatusApproved
	list, err := e.approvalRepo.ListApprovals(ctx, task.UserID, &st)
	if err != nil {
		return nil, fmt.Errorf("task_engine: list approvals: %w", err)
	}
	var out []string
	for _, a := range list {
		if a.TaskID == task.ID {
			out = append(out, a.ActionType)
		}
	}
	return out, nil
}

// RespondApproval applies a human decision to an approval, resuming or cancelling the underlying task.
func (e *TaskEngine) RespondApproval(ctx context.Context, approvalID uuid.UUID, userID uuid.UUID, approved bool, reason string) (*domain.Approval, error) {
	app, err := e.approvalRepo.RespondToApproval(ctx, approvalID, userID, approved, reason)
	if err != nil {
		return nil, fmt.Errorf("task_engine: respond approval: %w", err)
	}

	if approved && app.ActionType == domain.ApplyDraftApprovalAction && e.onApplicationApproved != nil {
		e.onApplicationApproved(ctx, app)
	}
	if app.ActionType == domain.PackageApprovalAction && e.onPackageDecided != nil {
		e.onPackageDecided(ctx, app, approved)
	}
	if app.ActionType == domain.AlumniOutreachApprovalAction && e.onOutreachDecided != nil {
		e.onOutreachDecided(ctx, app, approved)
	}

	if e.onActionDecided != nil && domain.IsAgentAction(app.ActionType) {
		e.onActionDecided(ctx, app, approved)
	}

	if e.permissionMemory != nil {
		edited := false
		var p map[string]any
		if json.Unmarshal(app.ActionPayload, &p) == nil && p != nil {
			if b, ok := p["edited"].(bool); ok && b {
				edited = true
			}
		}
		e.permissionMemory.OnDecided(ctx, app, approved, edited)
	}

	eventType := "STATUS_CHANGE"
	msg := fmt.Sprintf("Approval granted by user: %s", reason)
	if !approved {
		msg = fmt.Sprintf("Approval rejected by user: %s", reason)
	}

	_ = e.taskRepo.RecordEvent(ctx, &domain.TaskEvent{
		TaskID:    app.TaskID,
		EventType: eventType,
		Message:   msg,
		Metadata:  json.RawMessage("{}"),
	})

	return app, nil
}

// EditApproval lets the owner change the message text of a pending approval before deciding on it.
func (e *TaskEngine) EditApproval(ctx context.Context, approvalID, userID uuid.UUID, text string) (*domain.Approval, error) {
	app, err := e.approvalRepo.EditPendingApproval(ctx, approvalID, userID, text)
	if err != nil {
		return nil, fmt.Errorf("task_engine: edit approval: %w", err)
	}
	_ = e.taskRepo.RecordEvent(ctx, &domain.TaskEvent{
		TaskID: app.TaskID, EventType: "STATUS_CHANGE", Message: "Owner edited the draft before approving", Metadata: json.RawMessage("{}"),
	})
	return app, nil
}

// ReviseApprovalWithPayload updates the action payload and summary of a pending approval based on interactive chat revision.
func (e *TaskEngine) ReviseApprovalWithPayload(ctx context.Context, approvalID, userID uuid.UUID, newPayload json.RawMessage, newSummary, instruction string) (*domain.Approval, error) {
	app, err := e.approvalRepo.UpdateApprovalPayload(ctx, approvalID, userID, newPayload, newSummary)
	if err != nil {
		return nil, fmt.Errorf("task_engine: revise approval payload: %w", err)
	}
	_ = e.taskRepo.RecordEvent(ctx, &domain.TaskEvent{
		TaskID: app.TaskID, EventType: "STATUS_CHANGE", Message: fmt.Sprintf("Owner revised draft with JJ: %s", instruction), Metadata: json.RawMessage("{}"),
	})
	return app, nil
}

// ReapExpiredLeases reclaims tasks abandoned by crashed workers.
func (e *TaskEngine) ReapExpiredLeases(ctx context.Context) (int64, error) {
	reaped, err := e.taskRepo.ReapExpiredLeases(ctx)
	if err != nil {
		return 0, fmt.Errorf("task_engine: reap leases: %w", err)
	}
	if reaped > 0 {
		e.logger.Warn("Reaped expired task leases", "count", reaped)
	}
	return reaped, nil
}

func (e *TaskEngine) cascadeCancelDownstream(ctx context.Context, taskID uuid.UUID, reason string) {
	children, err := e.taskRepo.GetDependentTasks(ctx, taskID)
	if err != nil {
		return
	}
	for _, childID := range children {
		_ = e.taskRepo.CancelTask(ctx, childID, reason)
		_ = e.taskRepo.RecordEvent(ctx, &domain.TaskEvent{
			TaskID:    childID,
			EventType: "STATUS_CHANGE",
			Message:   fmt.Sprintf("Cascaded cancellation: %s", reason),
			Metadata:  json.RawMessage("{}"),
		})
		// Recurse to cancel grandchildren
		e.cascadeCancelDownstream(ctx, childID, reason)
	}
}

func calculateBackoff(retryCount int, reason string) time.Duration {
	base := 5.0 // 5 seconds
	lower := strings.ToLower(reason)
	if strings.Contains(lower, "rate limit") || strings.Contains(lower, "quota exceeded") || strings.Contains(lower, "too many requests") {
		base = 60.0 // rate limits require waiting for the sliding 1-minute window to refresh
	}
	maxSec := 600.0 // 10 minutes

	mult := math.Pow(2, float64(retryCount))
	sec := base * mult
	if sec > maxSec {
		sec = maxSec
	}

	// Add 10-20% jitter
	jitter := sec * (0.1 + rand.Float64()*0.1)
	return time.Duration(sec+jitter) * time.Second
}

// HoldAlumniOutreach puts an outreach draft on the owner's approvals page. The approvals table needs a task, so
// one is made that only carries the approval: it has no tools, and the approval repository finishes it (it never
// queues) when the owner approves. Nothing is sent, now or later: the owner sends the message by hand.
func (e *TaskEngine) HoldAlumniOutreach(ctx context.Context, userID uuid.UUID, name string, payload json.RawMessage) (*domain.Approval, error) {
	title := "ALUMNI OUTREACH DRAFT - " + strings.TrimSpace(name)
	if r := []rune(title); len(r) > 100 {
		title = string(r[:100])
	}
	taskPayload, _ := json.Marshal(map[string]any{domain.ToolModeKey: domain.ToolNone})
	task, err := e.CreateTask(ctx, &domain.Task{
		ID: uuid.New(), UserID: userID, Title: title, ManagerDomain: "career", Status: domain.TaskStatusRunning,
		Goal:         "Hold an outreach draft to " + strings.TrimSpace(name) + " until the owner approves or rejects it. This task sends nothing; the owner sends the message by hand.",
		InputPayload: taskPayload, MaxRetries: 0,
	}, nil)
	if err != nil {
		return nil, err
	}
	approval := &domain.Approval{
		ID: uuid.New(), UserID: userID, TaskID: task.ID, ActionType: domain.AlumniOutreachApprovalAction, RiskLevel: domain.ApprovalRiskLow,
		Summary: "Outreach draft for " + strings.TrimSpace(name) + " (you send it yourself)", ActionPayload: payload, Status: domain.ApprovalStatusPending,
	}
	if err := e.RequestApproval(ctx, task.ID, approval); err != nil {
		_ = e.taskRepo.CancelTask(ctx, task.ID, "the approval could not be requested")
		return nil, err
	}
	return approval, nil
}

// HoldApplicationPackage puts a finished application package on the owner's approvals page. The approvals table
// needs a task, so one is made that only carries the approval: it is paused at once, has no tools, and does nothing
// when the owner decides. Nothing is sent. It returns the approval's and the task's ids.
func (e *TaskEngine) HoldApplicationPackage(ctx context.Context, l *domain.Listing, p *domain.ApplicationPackage) (approvalID, taskID uuid.UUID, err error) {
	title := domain.ApplicationPackageTaskPrefix + strings.TrimSpace(l.Company+" - "+l.Role)
	if r := []rune(title); len(r) > 100 {
		title = string(r[:100])
	}
	payload, _ := json.Marshal(map[string]any{
		"application_package": map[string]any{"package_id": p.ID, "listing_id": l.ID},
		domain.ToolModeKey:    domain.ToolNone,
	})
	task, err := e.CreateTask(ctx, &domain.Task{
		ID: uuid.New(), UserID: l.UserID, Title: title, ManagerDomain: "career", Status: domain.TaskStatusRunning,
		Goal:         "Hold the application package for " + strings.TrimSpace(l.Role+" at "+l.Company) + " until the owner approves or rejects it. This task sends nothing.",
		InputPayload: payload, MaxRetries: 0,
	}, nil)
	if err != nil {
		return uuid.Nil, uuid.Nil, err
	}
	approval := &domain.Approval{
		ID: uuid.New(), UserID: l.UserID, TaskID: task.ID, ActionType: domain.PackageApprovalAction, RiskLevel: domain.ApprovalRiskLow,
		Summary: domain.PackageApprovalSummary(l), ActionPayload: domain.PackageApprovalPayload(l, p),
	}
	if err := e.RequestApproval(ctx, task.ID, approval); err != nil {
		_ = e.taskRepo.CancelTask(ctx, task.ID, "the approval could not be requested")
		return uuid.Nil, uuid.Nil, err
	}
	return approval.ID, task.ID, nil
}

// HoldAgentAction puts one exact agent action on the owner's approvals page. The approvals table needs a task, so
// one is made that only carries the approval: it has no tools and does nothing itself. Approving it runs the stored
// payload through the agent's executor for actionType, once; the task is finished by the approval repository.
func (e *TaskEngine) HoldAgentAction(ctx context.Context, userID uuid.UUID, actionType, summary string, payload []byte) (*domain.Approval, error) {
	title := "JJ ACTION - " + strings.TrimSpace(summary)
	if r := []rune(title); len(r) > 100 {
		title = string(r[:100])
	}
	taskPayload, _ := json.Marshal(map[string]any{domain.ToolModeKey: domain.ToolNone})
	task, err := e.CreateTask(ctx, &domain.Task{
		ID: uuid.New(), UserID: userID, Title: title, ManagerDomain: "JJ", Status: domain.TaskStatusRunning,
		Goal:         "Hold one action JJ proposed (" + strings.TrimSpace(summary) + ") until the owner approves or rejects it. This task does nothing itself.",
		InputPayload: taskPayload, MaxRetries: 0,
	}, nil)
	if err != nil {
		return nil, err
	}
	approval := &domain.Approval{
		ID: uuid.New(), UserID: userID, TaskID: task.ID, ActionType: actionType, RiskLevel: domain.ApprovalRiskMedium,
		Summary: summary, ActionPayload: payload, Status: domain.ApprovalStatusPending,
	}
	if err := e.RequestApproval(ctx, task.ID, approval); err != nil {
		_ = e.taskRepo.CancelTask(ctx, task.ID, "the approval could not be requested")
		return nil, err
	}
	return approval, nil
}

// RecordAutoApprovedAction writes an audit row for an action auto-approved under an accepted permission rule.
func (e *TaskEngine) RecordAutoApprovedAction(ctx context.Context, userID uuid.UUID, actionType, summary string, payload []byte, ruleID string) (*domain.Approval, error) {
	title := "AUTO-APPROVED - " + strings.TrimSpace(summary)
	if r := []rune(title); len(r) > 100 {
		title = string(r[:100])
	}
	taskPayload, _ := json.Marshal(map[string]any{domain.ToolModeKey: domain.ToolNone})
	task, err := e.CreateTask(ctx, &domain.Task{
		ID: uuid.New(), UserID: userID, Title: title, ManagerDomain: "JJ", Status: domain.TaskStatusCompleted,
		Goal:         "Auto-approved action under rule: " + ruleID,
		InputPayload: taskPayload, MaxRetries: 0,
	}, nil)
	if err != nil {
		return nil, err
	}
	reason := "auto-rule:" + ruleID
	now := time.Now().UTC()
	approval := &domain.Approval{
		ID:             uuid.New(),
		UserID:         userID,
		TaskID:         task.ID,
		ActionType:     actionType,
		RiskLevel:      domain.ApprovalRiskMedium,
		Summary:        summary,
		ActionPayload:  payload,
		Status:         domain.ApprovalStatusApproved,
		DecisionReason: &reason,
		DecidedAt:      &now,
	}
	if err := e.approvalRepo.CreateApproval(ctx, approval); err != nil {
		return nil, err
	}
	return approval, nil
}
