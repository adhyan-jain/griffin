package handlers

import (
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"time"

	"github.com/google/uuid"

	"github.com/griffin/core/internal/api/httputil"
	"github.com/griffin/core/internal/api/middleware"
	"github.com/griffin/core/internal/domain"
	"github.com/griffin/core/internal/service"
)

type WorkerHandler struct {
	engine        *service.TaskEngine
	leaseDuration time.Duration
}

func NewWorkerHandler(engine *service.TaskEngine, leaseDuration time.Duration) *WorkerHandler {
	if leaseDuration <= 0 {
		leaseDuration = 60 * time.Second
	}
	return &WorkerHandler{
		engine:        engine,
		leaseDuration: leaseDuration,
	}
}

type ClaimTaskRequest struct {
	WorkerID string `json:"worker_id,omitempty"`
}

func (h *WorkerHandler) ClaimTask(w http.ResponseWriter, r *http.Request) {
	workerID := middleware.GetWorkerID(r.Context())

	// Optional override from body
	var req ClaimTaskRequest
	_ = json.NewDecoder(r.Body).Decode(&req)
	if req.WorkerID != "" {
		if middleware.ReservedWorkerID(req.WorkerID) {
			httputil.ErrorJSON(w, domain.ErrForbidden)
			return
		}
		workerID = req.WorkerID
	}

	task, err := h.engine.ClaimTask(r.Context(), workerID, h.leaseDuration)
	if err != nil {
		httputil.ErrorJSON(w, err)
		return
	}

	if task == nil {
		w.WriteHeader(http.StatusNoContent)
		return
	}

	httputil.JSON(w, http.StatusOK, task)
}

func (h *WorkerHandler) Heartbeat(w http.ResponseWriter, r *http.Request) {
	workerID := middleware.GetWorkerID(r.Context())

	idStr := r.PathValue("task_id")
	taskID, err := uuid.Parse(idStr)
	if err != nil {
		httputil.ErrorJSON(w, errors.Join(domain.ErrValidation, errors.New("invalid task_id format")))
		return
	}

	if err := h.engine.Heartbeat(r.Context(), taskID, workerID, h.leaseDuration); err != nil {
		httputil.ErrorJSON(w, err)
		return
	}

	httputil.JSON(w, http.StatusOK, map[string]string{
		"message": "Lease renewed successfully",
	})
}

type CompleteTaskRequest struct {
	Output json.RawMessage `json:"output"`
}

func (h *WorkerHandler) CompleteTask(w http.ResponseWriter, r *http.Request) {
	workerID := middleware.GetWorkerID(r.Context())

	idStr := r.PathValue("task_id")
	taskID, err := uuid.Parse(idStr)
	if err != nil {
		httputil.ErrorJSON(w, errors.Join(domain.ErrValidation, errors.New("invalid task_id format")))
		return
	}
	r, err = h.bindClaim(r, taskID, workerID)
	if err != nil {
		httputil.ErrorJSON(w, err)
		return
	}

	var req CompleteTaskRequest
	_ = json.NewDecoder(r.Body).Decode(&req)
	if req.Output == nil {
		req.Output = json.RawMessage("{}")
	}

	if err := h.engine.CompleteTask(r.Context(), taskID, workerID, req.Output); err != nil {
		httputil.ErrorJSON(w, err)
		return
	}

	httputil.JSON(w, http.StatusOK, map[string]string{
		"message": "Task completed successfully",
	})
}

type FailTaskRequest struct {
	Reason    string `json:"reason"`
	Retryable bool   `json:"retryable"`
}

func (h *WorkerHandler) FailTask(w http.ResponseWriter, r *http.Request) {
	workerID := middleware.GetWorkerID(r.Context())

	idStr := r.PathValue("task_id")
	taskID, err := uuid.Parse(idStr)
	if err != nil {
		httputil.ErrorJSON(w, errors.Join(domain.ErrValidation, errors.New("invalid task_id format")))
		return
	}
	r, err = h.bindClaim(r, taskID, workerID)
	if err != nil {
		httputil.ErrorJSON(w, err)
		return
	}

	var req FailTaskRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		httputil.ErrorJSON(w, errors.Join(domain.ErrValidation, err))
		return
	}

	if req.Reason == "" {
		req.Reason = "Worker reported execution failure"
	}

	if err := h.engine.FailTask(r.Context(), taskID, workerID, req.Reason, req.Retryable); err != nil {
		httputil.ErrorJSON(w, err)
		return
	}

	httputil.JSON(w, http.StatusOK, map[string]string{
		"message": "Task failure recorded successfully",
	})
}

// bindClaim carries the generation returned at claim time into finalization. Legacy generation-zero
// workers remain compatible; once an upgraded claim exists, a missing or mismatched generation is stale.
func (h *WorkerHandler) bindClaim(r *http.Request, taskID uuid.UUID, workerID string) (*http.Request, error) {
	task, err := h.engine.GetTask(r.Context(), taskID)
	if err != nil {
		return nil, err
	}
	if task == nil || task.Status != domain.TaskStatusRunning || task.LeasedBy == nil || *task.LeasedBy != workerID ||
		task.LeaseExpiresAt == nil || !task.LeaseExpiresAt.After(time.Now().UTC()) {
		return nil, domain.ErrLeaseExpired
	}
	raw := r.Header.Get(domain.ClaimGenerationHeader)
	if raw == "" {
		if task.ClaimGeneration > 0 || task.ActiveAttemptID != nil {
			return nil, domain.ErrLeaseExpired
		}
		return r, nil
	}
	generation, err := strconv.ParseInt(raw, 10, 64)
	if err != nil || generation < 0 || generation != task.ClaimGeneration {
		return nil, domain.ErrLeaseExpired
	}
	return r.WithContext(domain.WithTaskClaim(r.Context(), taskID, generation)), nil
}

// ownsWorkerLease checks the authenticated worker identity and the generation of upgraded claims.
func ownsWorkerLease(r *http.Request, task *domain.Task) bool {
	if task == nil || task.Status != domain.TaskStatusRunning || task.LeasedBy == nil ||
		*task.LeasedBy != middleware.GetWorkerID(r.Context()) || middleware.ReservedWorkerID(*task.LeasedBy) ||
		task.LeaseExpiresAt == nil || !task.LeaseExpiresAt.After(time.Now()) {
		return false
	}
	if task.ActiveAttemptID != nil && r.Header.Get(domain.ClaimGenerationHeader) == "" {
		return false
	}
	return matchesHostGeneration(r, task)
}
