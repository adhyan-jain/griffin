package handlers

import (
	"context"
	"encoding/json"
	"net/http"
	"strconv"
	"time"

	"github.com/google/uuid"
	"github.com/griffin/core/internal/api/httputil"
	"github.com/griffin/core/internal/api/middleware"
	"github.com/griffin/core/internal/domain"
	"github.com/griffin/core/internal/repository"
)

// TaskEventsHandler manages streaming task execution events.
type TaskEventsHandler struct {
	Tasks repository.TaskRepository
}

// NewTaskEventsHandler constructs a new TaskEventsHandler.
func NewTaskEventsHandler(tasks repository.TaskRepository) *TaskEventsHandler {
	return &TaskEventsHandler{Tasks: tasks}
}

// GetTaskEvents handles GET /api/v1/tasks/{id}/events?after=&wait=
// Returns {events: TaskEvent[], next: number} with long-polling up to 20 seconds.
func (h *TaskEventsHandler) GetTaskEvents(w http.ResponseWriter, r *http.Request) {
	userID, err := middleware.GetUserID(r.Context())
	if err != nil {
		httputil.ErrorJSON(w, err)
		return
	}

	taskID, err := uuid.Parse(r.PathValue("id"))
	if err != nil {
		httputil.ErrorJSON(w, domain.ErrValidation)
		return
	}

	// Verify task exists and is owned by the authenticated user
	task, err := h.Tasks.GetTaskByID(r.Context(), taskID)
	if err != nil || task == nil || task.UserID != userID {
		httputil.ErrorJSON(w, domain.ErrNotFound)
		return
	}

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

	// Immediate fetch
	events, err := h.Tasks.GetEventsAfterSeq(r.Context(), taskID, after, 200)
	if err != nil {
		httputil.ErrorJSON(w, err)
		return
	}

	if len(events) > 0 || wait == 0 {
		nextSeq := after
		if len(events) > 0 {
			nextSeq = events[len(events)-1].Seq
		}
		httputil.JSON(w, http.StatusOK, map[string]any{
			"events": events,
			"next":   nextSeq,
		})
		return
	}

	// Long poll
	ctx, cancel := context.WithTimeout(r.Context(), time.Duration(wait)*time.Second)
	defer cancel()

	ticker := time.NewTicker(250 * time.Millisecond)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			httputil.JSON(w, http.StatusOK, map[string]any{
				"events": []*domain.TaskEvent{},
				"next":   after,
			})
			return
		case <-ticker.C:
			events, err := h.Tasks.GetEventsAfterSeq(r.Context(), taskID, after, 200)
			if err == nil && len(events) > 0 {
				nextSeq := events[len(events)-1].Seq
				httputil.JSON(w, http.StatusOK, map[string]any{
					"events": events,
					"next":   nextSeq,
				})
				return
			}

			// Check if task has reached a terminal status
			t, err := h.Tasks.GetTaskByID(r.Context(), taskID)
			if err == nil && t != nil && (t.Status == domain.TaskStatusCompleted || t.Status == domain.TaskStatusFailed || t.Status == domain.TaskStatusCancelled) {
				// Final check for remaining events
				events, _ = h.Tasks.GetEventsAfterSeq(r.Context(), taskID, after, 200)
				nextSeq := after
				if len(events) > 0 {
					nextSeq = events[len(events)-1].Seq
				}
				httputil.JSON(w, http.StatusOK, map[string]any{
					"events": events,
					"next":   nextSeq,
				})
				return
			}
		}
	}
}

type ingestEventsRequest struct {
	Events []domain.IngestEventItem `json:"events"`
}

// IngestHostEvents handles POST /api/v1/host/tasks/{id}/events
func (h *TaskEventsHandler) IngestHostEvents(w http.ResponseWriter, r *http.Request) {
	host := middleware.GetHost(r.Context())
	if host == nil {
		httputil.ErrorJSON(w, domain.ErrUnauthorized)
		return
	}

	taskID, err := uuid.Parse(r.PathValue("id"))
	if err != nil {
		httputil.ErrorJSON(w, domain.ErrValidation)
		return
	}

	task, err := h.Tasks.GetTaskByID(r.Context(), taskID)
	if err != nil || task == nil || task.UserID != host.UserID || task.Status != domain.TaskStatusRunning ||
		task.LeasedBy == nil || *task.LeasedBy != host.WorkerID() || task.LeaseExpiresAt == nil || !task.LeaseExpiresAt.After(time.Now()) || !matchesHostGeneration(r, task) {
		httputil.ErrorJSON(w, domain.ErrForbidden)
		return
	}

	var req ingestEventsRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		httputil.ErrorJSON(w, domain.ErrValidation)
		return
	}

	if len(req.Events) > 200 {
		httputil.ErrorJSON(w, domain.ErrValidation)
		return
	}

	if err := h.Tasks.InsertTaskEventsBatch(r.Context(), taskID, req.Events); err != nil {
		httputil.ErrorJSON(w, err)
		return
	}

	w.WriteHeader(http.StatusNoContent)
}

// IngestWorkerEvents handles POST /api/v1/workers/tasks/{id}/events
func (h *TaskEventsHandler) IngestWorkerEvents(w http.ResponseWriter, r *http.Request) {
	taskID, err := uuid.Parse(r.PathValue("id"))
	if err != nil {
		httputil.ErrorJSON(w, domain.ErrValidation)
		return
	}

	task, err := h.Tasks.GetTaskByID(r.Context(), taskID)
	if err != nil || !ownsWorkerLease(r, task) {
		httputil.ErrorJSON(w, domain.ErrForbidden)
		return
	}

	var req ingestEventsRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		httputil.ErrorJSON(w, domain.ErrValidation)
		return
	}

	if len(req.Events) > 200 {
		httputil.ErrorJSON(w, domain.ErrValidation)
		return
	}

	if err := h.Tasks.InsertTaskEventsBatch(r.Context(), taskID, req.Events); err != nil {
		httputil.ErrorJSON(w, err)
		return
	}

	w.WriteHeader(http.StatusNoContent)
}
