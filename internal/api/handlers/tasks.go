package handlers

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"

	"github.com/griffin/core/internal/api/httputil"
	"github.com/griffin/core/internal/api/middleware"
	"github.com/griffin/core/internal/domain"
	"github.com/griffin/core/internal/repository"
	"github.com/griffin/core/internal/service"
)

// badRequestFromDecode turns a JSON decode failure into a validation error a client can act on.
// The common mistake is a wrongly typed priority (a number instead of the enum string), which
// otherwise surfaces as a Go-internal "cannot unmarshal number into Go struct field" message.
func badRequestFromDecode(err error) error {
	var typeErr *json.UnmarshalTypeError
	if errors.As(err, &typeErr) {
		if strings.HasSuffix(typeErr.Field, "priority") {
			return fmt.Errorf("%w: priority must be a string, one of %s", domain.ErrValidation, domain.PriorityList())
		}
		return fmt.Errorf("%w: field %q has the wrong type (expected %s)", domain.ErrValidation, typeErr.Field, typeErr.Type)
	}
	return errors.Join(domain.ErrValidation, err)
}

// RunnerWakeup defines the interface for triggering an on-demand runner startup.
type RunnerWakeup interface {
	TriggerWakeup(ctx context.Context) error
}

// PlanReconciler finishes plans whose subtasks are all done. *service.JJOrchestrator implements it.
type PlanReconciler interface {
	ReconcileActiveForUser(ctx context.Context, userID uuid.UUID) error
}

// planReconcileEvery bounds how often one process re-checks a user's plans on task-list reads.
const planReconcileEvery = 10 * time.Second

type TaskHandler struct {
	engine             *service.TaskEngine
	taskRepo           repository.TaskRepository
	wakeup             RunnerWakeup
	scaleToZeroEnabled bool

	reconciler    PlanReconciler
	reconcileMu   sync.Mutex
	lastReconcile map[uuid.UUID]time.Time

	objectives ObjectiveSubmitter

	// archiver is the task store's archive side; nil when the store has none.
	archiver repository.TaskArchiver

	// agent executes fallback for overdue jj_turn tasks.
	agent ChatAgent
}

// WithAgent supplies the chat agent for deadline fallbacks on jj_turn tasks.
func (h *TaskHandler) WithAgent(a ChatAgent) *TaskHandler {
	h.agent = a
	return h
}

// WithObjectives lets the handler route top-level objective requests through the orchestrator.
func (h *TaskHandler) WithObjectives(o ObjectiveSubmitter) *TaskHandler {
	h.objectives = o
	return h
}

// WithPlanReconciler makes task-list reads finish plans whose subtasks have all completed.
func (h *TaskHandler) WithPlanReconciler(r PlanReconciler) *TaskHandler {
	h.reconciler = r
	return h
}

// reconcilePlans is best effort and throttled: it never delays or fails the read it piggybacks on.
func (h *TaskHandler) reconcilePlans(ctx context.Context, userID uuid.UUID) {
	if h.reconciler == nil {
		return
	}
	h.reconcileMu.Lock()
	if h.lastReconcile == nil {
		h.lastReconcile = map[uuid.UUID]time.Time{}
	}
	if time.Since(h.lastReconcile[userID]) < planReconcileEvery {
		h.reconcileMu.Unlock()
		return
	}
	h.lastReconcile[userID] = time.Now()
	h.reconcileMu.Unlock()

	rctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	if err := h.reconciler.ReconcileActiveForUser(rctx, userID); err != nil {
		slog.Warn("plan reconcile on task list failed", "user_id", userID, "error", err)
	}
}

func NewTaskHandler(engine *service.TaskEngine, taskRepo repository.TaskRepository, wakeup RunnerWakeup, scaleToZeroEnabled bool) *TaskHandler {
	archiver, _ := taskRepo.(repository.TaskArchiver)
	return &TaskHandler{
		engine:             engine,
		taskRepo:           taskRepo,
		wakeup:             wakeup,
		scaleToZeroEnabled: scaleToZeroEnabled,
		archiver:           archiver,
	}
}

type CreateTaskRequest struct {
	WorkspaceID    *uuid.UUID          `json:"workspace_id,omitempty"`
	ParentID       *uuid.UUID          `json:"parent_id,omitempty"`
	ManagerDomain  string              `json:"manager_domain"`
	Title          string              `json:"title"`
	Goal           string              `json:"goal"`
	InputPayload   json.RawMessage     `json:"input_payload"`
	Priority       domain.TaskPriority `json:"priority"`
	IdempotencyKey *string             `json:"idempotency_key,omitempty"`
	ScheduledFor   *time.Time          `json:"scheduled_for,omitempty"`
	Dependencies   []uuid.UUID         `json:"dependencies,omitempty"`
}

func (h *TaskHandler) CreateTask(w http.ResponseWriter, r *http.Request) {
	userID, err := middleware.GetUserID(r.Context())
	if err != nil {
		httputil.ErrorJSON(w, domain.ErrUnauthorized)
		return
	}

	var req CreateTaskRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		httputil.ErrorJSON(w, badRequestFromDecode(err))
		return
	}
	if err := domain.ValidatePriority(req.Priority); err != nil {
		httputil.ErrorJSON(w, err)
		return
	}

	// An application request, from the Apply button or anywhere else, always becomes the host task that reads the
	// real form and renders the tailored resume PDF.
	if title, goal, payload, ok := domain.CanonicalApply(req.InputPayload); ok {
		req.Title, req.Goal, req.InputPayload = title, goal, payload
		req.ManagerDomain = "career"
	}

	// Support idempotency key via header as well
	if headerKey := r.Header.Get("Idempotency-Key"); headerKey != "" && req.IdempotencyKey == nil {
		req.IdempotencyKey = &headerKey
	}

	// Route top-level JJ objective requests through the orchestrator so they get broken down into a plan
	// with proper capability constraints (e.g., messaging device hands) rather than running un-orchestrated.
	managerDomain := strings.TrimSpace(req.ManagerDomain)
	isJJ := managerDomain == "" || managerDomain == "JJ" || managerDomain == domain.DefaultManagerName
	if req.ParentID == nil && len(req.Dependencies) == 0 && h.objectives != nil && isJJ {
		goalText := strings.TrimSpace(req.Goal)
		if goalText == "" {
			goalText = strings.TrimSpace(req.Title)
		}
		if goalText != "" && service.ClassifyMessage(goalText) == service.MessageKindObjective {
			userReq := &domain.UserRequest{
				UserID:      userID,
				WorkspaceID: req.WorkspaceID,
				RequestText: goalText,
				Context:     req.InputPayload,
				Priority:    req.Priority,
			}
			orch, _, err := h.objectives.SubmitRequest(r.Context(), userReq)
			if err != nil {
				httputil.ErrorJSON(w, err)
				return
			}
			rootTask, err := h.engine.GetTaskForUser(r.Context(), orch.RootTaskID, userID)
			if err != nil {
				httputil.ErrorJSON(w, err)
				return
			}
			if h.scaleToZeroEnabled && h.wakeup != nil {
				if n, err := h.objectives.RunnableChildCount(r.Context(), orch.ID); err == nil && n > 0 {
					wakeCtx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
					_ = h.wakeup.TriggerWakeup(wakeCtx)
					cancel()
				}
			}
			httputil.JSON(w, http.StatusCreated, rootTask)
			return
		}
	}

	task := &domain.Task{
		UserID:         userID,
		WorkspaceID:    req.WorkspaceID,
		ParentID:       req.ParentID,
		ManagerDomain:  req.ManagerDomain,
		Title:          req.Title,
		Goal:           req.Goal,
		InputPayload:   req.InputPayload,
		Priority:       req.Priority,
		IdempotencyKey: req.IdempotencyKey,
		ScheduledFor:   req.ScheduledFor,
		MaxRetries:     domain.DefaultMaxRetries,
	}

	created, err := h.engine.CreateTask(r.Context(), task, req.Dependencies)
	if err != nil {
		httputil.ErrorJSON(w, err)
		return
	}

	// In scale-to-zero mode, when work is queued for a runner, asynchronously trigger wake-up
	// and return 202 Accepted with status header.
	if h.scaleToZeroEnabled && created.Status == domain.TaskStatusQueued {
		if h.wakeup != nil {
			// Synchronous (bounded) so it also completes on Lambda, where the container is frozen
			// right after the response. Best-effort: the task is durably queued and the scheduler
			// tick retries the wake-up if this fails.
			wakeCtx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
			_ = h.wakeup.TriggerWakeup(wakeCtx)
			cancel()
		}
		w.Header().Set("X-Runner-Status", "WAKEUP_SIGNALED")
		httputil.JSON(w, http.StatusAccepted, created)
		return
	}

	httputil.JSON(w, http.StatusCreated, created)
}

func (h *TaskHandler) GetTask(w http.ResponseWriter, r *http.Request) {
	userID, err := middleware.GetUserID(r.Context())
	if err != nil {
		httputil.ErrorJSON(w, domain.ErrUnauthorized)
		return
	}

	idStr := r.PathValue("id")
	taskID, err := uuid.Parse(idStr)
	if err != nil {
		httputil.ErrorJSON(w, errors.Join(domain.ErrValidation, errors.New("invalid task id format")))
		return
	}

	task, err := h.engine.GetTaskForUser(r.Context(), taskID, userID)
	if err != nil {
		httputil.ErrorJSON(w, err)
		return
	}

	if h.agent != nil && task != nil && task.Status == domain.TaskStatusQueued && len(task.InputPayload) > 0 {
		var p struct {
			Kind string `json:"kind"`
		}
		if json.Unmarshal(task.InputPayload, &p) == nil && p.Kind == "jj_turn" {
			deadline := getDurationEnv("JJ_TURN_DEADLINE", 75*time.Second)
			if time.Since(task.CreatedAt) > deadline {
				task = h.fallbackJJTurn(r.Context(), task)
			}
		}
	}

	httputil.JSON(w, http.StatusOK, task)
}

func (h *TaskHandler) fallbackJJTurn(ctx context.Context, task *domain.Task) *domain.Task {
	claimed, err := h.taskRepo.ClaimTaskByID(ctx, task.ID, "JJ_FALLBACK", 2*time.Minute)
	if err != nil || claimed == nil {
		if fresh, gerr := h.engine.GetTaskForUser(ctx, task.ID, task.UserID); gerr == nil && fresh != nil {
			return fresh
		}
		return task
	}

	out, err := h.agent.FailJJTurn(ctx, claimed, "deadline reached")
	if err != nil {
		slog.Error("jj_turn deadline fallback: agent failed", "task_id", task.ID, "error", err)
		_, _ = h.taskRepo.ReleaseLeasedTask(ctx, task.ID, "JJ_FALLBACK")
		return claimed
	}

	if err := h.engine.CompleteTask(ctx, task.ID, "JJ_FALLBACK", out); err != nil {
		slog.Error("jj_turn deadline fallback: CompleteTask failed", "task_id", task.ID, "error", err)
		return claimed
	}

	if updated, err := h.engine.GetTaskForUser(ctx, task.ID, task.UserID); err == nil && updated != nil {
		return updated
	}
	return claimed
}

func (h *TaskHandler) ListTasks(w http.ResponseWriter, r *http.Request) {
	userID, err := middleware.GetUserID(r.Context())
	if err != nil {
		httputil.ErrorJSON(w, domain.ErrUnauthorized)
		return
	}

	h.reconcilePlans(r.Context(), userID)

	query := r.URL.Query()
	filter := repository.TaskFilter{
		UserID: &userID,
	}

	if statusStr := query.Get("status"); statusStr != "" {
		st := domain.TaskStatus(statusStr)
		filter.Status = &st
	}

	if domainStr := query.Get("manager_domain"); domainStr != "" {
		filter.ManagerDomain = &domainStr
	}

	if parentStr := query.Get("parent_id"); parentStr != "" {
		if pid, err := uuid.Parse(parentStr); err == nil {
			filter.ParentID = &pid
		}
	}

	filter.Archived = query.Get("archived") == "true"

	if limitStr := query.Get("limit"); limitStr != "" {
		if l, err := strconv.Atoi(limitStr); err == nil && l > 0 {
			filter.Limit = min(l, 100)
		}
	}

	if offsetStr := query.Get("offset"); offsetStr != "" {
		if o, err := strconv.Atoi(offsetStr); err == nil && o >= 0 {
			filter.Offset = o
		}
	}
	filter.Summary = query.Get("summary") == "true"
	if before := query.Get("before"); before != "" {
		at, err := time.Parse(time.RFC3339Nano, before)
		if err != nil {
			http.Error(w, "invalid before timestamp", http.StatusBadRequest)
			return
		}
		id, err := uuid.Parse(query.Get("before_id"))
		if err != nil {
			http.Error(w, "invalid before task id", http.StatusBadRequest)
			return
		}
		filter.BeforeCreatedAt, filter.BeforeID = &at, &id
	} else if query.Get("before_id") != "" {
		http.Error(w, "before_id requires before timestamp", http.StatusBadRequest)
		return
	}

	tasks, err := h.engine.ListTasks(r.Context(), filter)
	if err != nil {
		httputil.ErrorJSON(w, err)
		return
	}

	if tasks == nil {
		tasks = []*domain.Task{}
	}

	httputil.JSON(w, http.StatusOK, tasks)
}

type CancelTaskRequest struct {
	Reason string `json:"reason"`
}

func (h *TaskHandler) CancelTask(w http.ResponseWriter, r *http.Request) {
	userID, err := middleware.GetUserID(r.Context())
	if err != nil {
		httputil.ErrorJSON(w, domain.ErrUnauthorized)
		return
	}

	idStr := r.PathValue("id")
	taskID, err := uuid.Parse(idStr)
	if err != nil {
		httputil.ErrorJSON(w, errors.Join(domain.ErrValidation, errors.New("invalid task id format")))
		return
	}

	// Verify task belongs to user
	_, err = h.engine.GetTaskForUser(r.Context(), taskID, userID)
	if err != nil {
		httputil.ErrorJSON(w, err)
		return
	}

	var req CancelTaskRequest
	_ = json.NewDecoder(r.Body).Decode(&req)
	if req.Reason == "" {
		req.Reason = "Cancelled by user"
	}

	if err := h.engine.CancelTask(r.Context(), taskID, req.Reason); err != nil {
		httputil.ErrorJSON(w, err)
		return
	}

	httputil.JSON(w, http.StatusOK, map[string]string{
		"message": "Task cancelled successfully",
	})
}

// ownedTaskID parses {id} and verifies the task belongs to the caller.
func (h *TaskHandler) ownedTaskID(w http.ResponseWriter, r *http.Request) (uuid.UUID, *domain.Task, bool) {
	userID, err := middleware.GetUserID(r.Context())
	if err != nil {
		httputil.ErrorJSON(w, domain.ErrUnauthorized)
		return uuid.Nil, nil, false
	}
	taskID, err := uuid.Parse(r.PathValue("id"))
	if err != nil {
		httputil.ErrorJSON(w, errors.Join(domain.ErrValidation, errors.New("invalid task id format")))
		return uuid.Nil, nil, false
	}
	task, err := h.engine.GetTaskForUser(r.Context(), taskID, userID)
	if err != nil {
		httputil.ErrorJSON(w, err)
		return uuid.Nil, nil, false
	}
	return taskID, task, true
}

// ResumeTask re-queues a failed or cancelled standalone task.
func (h *TaskHandler) ResumeTask(w http.ResponseWriter, r *http.Request) {
	taskID, _, ok := h.ownedTaskID(w, r)
	if !ok {
		return
	}
	if err := h.engine.ResumeTask(r.Context(), taskID); err != nil {
		httputil.ErrorJSON(w, err)
		return
	}
	if h.scaleToZeroEnabled && h.wakeup != nil {
		wakeCtx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
		_ = h.wakeup.TriggerWakeup(wakeCtx) // best-effort: the task is durably queued
		cancel()
	}
	task, err := h.engine.GetTask(r.Context(), taskID)
	if err != nil {
		httputil.ErrorJSON(w, err)
		return
	}
	httputil.JSON(w, http.StatusOK, task)
}

// DeleteTask permanently removes a finished task and its subtasks.
func (h *TaskHandler) DeleteTask(w http.ResponseWriter, r *http.Request) {
	taskID, _, ok := h.ownedTaskID(w, r)
	if !ok {
		return
	}
	if err := h.engine.DeleteTask(r.Context(), taskID); err != nil {
		httputil.ErrorJSON(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// ArchiveTask hides a finished top-level task, its subtasks and its follow-ups from the normal list.
func (h *TaskHandler) ArchiveTask(w http.ResponseWriter, r *http.Request) {
	taskID, task, ok := h.ownedTaskID(w, r)
	if !ok {
		return
	}
	if h.archiver == nil {
		httputil.ErrorJSON(w, fmt.Errorf("%w: archiving is not available", domain.ErrConflict))
		return
	}
	if task.ParentID != nil {
		httputil.ErrorJSON(w, fmt.Errorf("%w: a subtask is archived with its parent task", domain.ErrConflict))
		return
	}
	n, err := h.archiver.ArchiveTasks(r.Context(), task.UserID, []uuid.UUID{taskID}, time.Now())
	if err != nil {
		httputil.ErrorJSON(w, err)
		return
	}
	if n == 0 {
		httputil.ErrorJSON(w, fmt.Errorf("%w: only a finished task that is not archived already can be archived", domain.ErrConflict))
		return
	}
	httputil.JSON(w, http.StatusOK, map[string]any{"archived": n})
}

// UnarchiveTask brings an archived task, with its subtasks and follow-ups, back to the normal list.
func (h *TaskHandler) UnarchiveTask(w http.ResponseWriter, r *http.Request) {
	taskID, task, ok := h.ownedTaskID(w, r)
	if !ok {
		return
	}
	if h.archiver == nil {
		httputil.ErrorJSON(w, fmt.Errorf("%w: archiving is not available", domain.ErrConflict))
		return
	}
	n, err := h.archiver.UnarchiveTask(r.Context(), task.UserID, taskID)
	if err != nil {
		httputil.ErrorJSON(w, err)
		return
	}
	if n == 0 {
		httputil.ErrorJSON(w, fmt.Errorf("%w: the task is not archived", domain.ErrConflict))
		return
	}
	httputil.JSON(w, http.StatusOK, map[string]any{"unarchived": n})
}

// DeleteArchivedTasks permanently deletes every archived task of the caller.
func (h *TaskHandler) DeleteArchivedTasks(w http.ResponseWriter, r *http.Request) {
	userID, err := middleware.GetUserID(r.Context())
	if err != nil {
		httputil.ErrorJSON(w, domain.ErrUnauthorized)
		return
	}
	if h.archiver == nil {
		httputil.ErrorJSON(w, fmt.Errorf("%w: archiving is not available", domain.ErrConflict))
		return
	}
	n, err := h.archiver.DeleteArchived(r.Context(), userID)
	if err != nil {
		httputil.ErrorJSON(w, err)
		return
	}
	httputil.JSON(w, http.StatusOK, map[string]any{"deleted": n})
}

func (h *TaskHandler) GetTaskEvents(w http.ResponseWriter, r *http.Request) {
	userID, err := middleware.GetUserID(r.Context())
	if err != nil {
		httputil.ErrorJSON(w, domain.ErrUnauthorized)
		return
	}

	idStr := r.PathValue("id")
	taskID, err := uuid.Parse(idStr)
	if err != nil {
		httputil.ErrorJSON(w, errors.Join(domain.ErrValidation, errors.New("invalid task id format")))
		return
	}

	// Verify ownership
	if _, err := h.engine.GetTaskForUser(r.Context(), taskID, userID); err != nil {
		httputil.ErrorJSON(w, err)
		return
	}

	// Bounded activity history mode: return recent events or one older page.
	if r.URL.Query().Has("latest") || r.URL.Query().Has("before_seq") {
		limit := 200
		if raw := r.URL.Query().Get("latest"); raw != "" {
			parsed, parseErr := strconv.Atoi(raw)
			if parseErr != nil || parsed < 1 {
				http.Error(w, "invalid event page limit", http.StatusBadRequest)
				return
			}
			limit = min(parsed, 200)
		}
		var events []*domain.TaskEvent
		if raw := r.URL.Query().Get("before_seq"); raw != "" {
			before, parseErr := strconv.ParseInt(raw, 10, 64)
			if parseErr != nil || before < 1 {
				http.Error(w, "invalid event cursor", http.StatusBadRequest)
				return
			}
			pager, ok := h.taskRepo.(interface {
				GetEventsBeforeSeq(context.Context, uuid.UUID, int64, int) ([]*domain.TaskEvent, error)
			})
			if !ok {
				httputil.ErrorJSON(w, errors.New("event pagination is unavailable"))
				return
			}
			events, err = pager.GetEventsBeforeSeq(r.Context(), taskID, before, limit)
		} else {
			pager, ok := h.taskRepo.(interface {
				GetRecentEvents(context.Context, uuid.UUID, int) ([]*domain.TaskEvent, error)
			})
			if !ok {
				httputil.ErrorJSON(w, errors.New("event pagination is unavailable"))
				return
			}
			events, err = pager.GetRecentEvents(r.Context(), taskID, limit)
		}
		if err != nil {
			httputil.ErrorJSON(w, err)
			return
		}
		if events == nil {
			events = []*domain.TaskEvent{}
		}
		var next, before int64
		if len(events) > 0 {
			before = events[0].Seq
			next = events[len(events)-1].Seq
		}
		httputil.JSON(w, http.StatusOK, map[string]any{"events": events, "next": next, "before": before, "has_more": len(events) == limit})
		return
	}

	// Streaming long-poll mode when after or wait is provided
	if r.URL.Query().Has("after") || r.URL.Query().Has("wait") {
		var after int64
		if aStr := r.URL.Query().Get("after"); aStr != "" {
			if n, err := strconv.ParseInt(aStr, 10, 64); err == nil && n >= 0 {
				after = n
			}
		}
		var wait int
		if wStr := r.URL.Query().Get("wait"); wStr != "" {
			if n, err := strconv.Atoi(wStr); err == nil && n > 0 {
				wait = n
			}
		}
		if wait > 20 {
			wait = 20
		}

		events, err := h.taskRepo.GetEventsAfterSeq(r.Context(), taskID, after, 200)
		if err != nil {
			httputil.ErrorJSON(w, err)
			return
		}
		if len(events) > 0 || wait == 0 {
			nextSeq := after
			if len(events) > 0 {
				nextSeq = events[len(events)-1].Seq
			}
			httputil.JSON(w, http.StatusOK, map[string]any{"events": events, "next": nextSeq})
			return
		}

		ctx, cancel := context.WithTimeout(r.Context(), time.Duration(wait)*time.Second)
		defer cancel()
		ticker := time.NewTicker(250 * time.Millisecond)
		defer ticker.Stop()

		for {
			select {
			case <-ctx.Done():
				httputil.JSON(w, http.StatusOK, map[string]any{"events": []*domain.TaskEvent{}, "next": after})
				return
			case <-ticker.C:
				events, err := h.taskRepo.GetEventsAfterSeq(r.Context(), taskID, after, 200)
				if err == nil && len(events) > 0 {
					nextSeq := events[len(events)-1].Seq
					httputil.JSON(w, http.StatusOK, map[string]any{"events": events, "next": nextSeq})
					return
				}
				t, err := h.engine.GetTaskForUser(r.Context(), taskID, userID)
				if err == nil && t != nil && (t.Status == domain.TaskStatusCompleted || t.Status == domain.TaskStatusFailed || t.Status == domain.TaskStatusCancelled) {
					events, _ = h.taskRepo.GetEventsAfterSeq(r.Context(), taskID, after, 200)
					nextSeq := after
					if len(events) > 0 {
						nextSeq = events[len(events)-1].Seq
					}
					httputil.JSON(w, http.StatusOK, map[string]any{"events": events, "next": nextSeq})
					return
				}
			}
		}
	}

	events, err := h.taskRepo.GetEvents(r.Context(), taskID)
	if err != nil {
		httputil.ErrorJSON(w, err)
		return
	}
	if events == nil {
		events = []*domain.TaskEvent{}
	}

	httputil.JSON(w, http.StatusOK, events)
}

func (h *TaskHandler) GetTaskAttempts(w http.ResponseWriter, r *http.Request) {
	userID, err := middleware.GetUserID(r.Context())
	if err != nil {
		httputil.ErrorJSON(w, domain.ErrUnauthorized)
		return
	}

	idStr := r.PathValue("id")
	taskID, err := uuid.Parse(idStr)
	if err != nil {
		httputil.ErrorJSON(w, errors.Join(domain.ErrValidation, errors.New("invalid task id format")))
		return
	}

	// Verify ownership
	if _, err := h.engine.GetTaskForUser(r.Context(), taskID, userID); err != nil {
		httputil.ErrorJSON(w, err)
		return
	}

	attempts, err := h.taskRepo.GetAttempts(r.Context(), taskID)
	if err != nil {
		httputil.ErrorJSON(w, err)
		return
	}
	if attempts == nil {
		attempts = []*domain.TaskAttempt{}
	}

	httputil.JSON(w, http.StatusOK, attempts)
}
