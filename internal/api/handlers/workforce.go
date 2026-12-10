package handlers

import (
	"context"
	"net/http"
	"time"

	"github.com/google/uuid"

	"github.com/griffin/core/internal/api/httputil"
	"github.com/griffin/core/internal/api/middleware"
	"github.com/griffin/core/internal/domain"
	"github.com/griffin/core/internal/repository"
)

// WorkforceHandler serves the live Kanban workforce board endpoint.
type WorkforceHandler struct {
	Tasks   repository.TaskRepository
	Quality repository.TaskQualityRepository
	Now     func() time.Time
}

// NewWorkforceHandler constructs a WorkforceHandler.
func NewWorkforceHandler(tasks repository.TaskRepository, quality repository.TaskQualityRepository) *WorkforceHandler {
	return &WorkforceHandler{
		Tasks:   tasks,
		Quality: quality,
		Now:     func() time.Time { return time.Now().UTC() },
	}
}

// GetBoard handles GET /api/v1/workforce/board and returns tasks grouped into Kanban columns.
func (h *WorkforceHandler) GetBoard(w http.ResponseWriter, r *http.Request) {
	userID, err := middleware.GetUserID(r.Context())
	if err != nil {
		httputil.ErrorJSON(w, domain.ErrUnauthorized)
		return
	}

	tasks, err := h.Tasks.ListTasks(r.Context(), repository.TaskFilter{
		UserID:  &userID,
		Limit:   200,
		Summary: true,
	})
	if err != nil {
		httputil.ErrorJSON(w, err)
		return
	}

	nowFn := h.Now
	if nowFn == nil {
		nowFn = func() time.Time { return time.Now().UTC() }
	}
	now := nowFn()

	loc, err := time.LoadLocation("Asia/Kolkata")
	if err != nil || loc == nil {
		loc = time.FixedZone("IST", 5*3600+30*60)
	}
	nowIST := now.In(loc)
	startOfToday := time.Date(nowIST.Year(), nowIST.Month(), nowIST.Day(), 0, 0, 0, 0, loc).UTC()

	// Collect IDs of tasks we will include on the board so we only query latest events for relevant tasks.
	type bucketed struct {
		task   *domain.Task
		column string
	}
	var included []bucketed
	var eventTaskIDs []uuid.UUID

	for _, t := range tasks {
		if t == nil {
			continue
		}
		switch t.Status {
		case domain.TaskStatusCreated, domain.TaskStatusRouted, domain.TaskStatusQueued:
			included = append(included, bucketed{task: t, column: "queued"})
		case domain.TaskStatusRunning, domain.TaskStatusVerifying, domain.TaskStatusRetrying:
			included = append(included, bucketed{task: t, column: "running"})
			eventTaskIDs = append(eventTaskIDs, t.ID)
		case domain.TaskStatusWaitingForDependency, domain.TaskStatusAwaitingApproval,
			domain.TaskStatusBlockedAwaitingProvider, domain.TaskStatusBlockedAwaitingInput:
			included = append(included, bucketed{task: t, column: "waiting"})
			eventTaskIDs = append(eventTaskIDs, t.ID)
		case domain.TaskStatusCompleted:
			if t.CompletedAt != nil && !t.CompletedAt.Before(startOfToday) {
				included = append(included, bucketed{task: t, column: "done_today"})
				eventTaskIDs = append(eventTaskIDs, t.ID)
			}
		case domain.TaskStatusFailed, domain.TaskStatusCancelled:
			if !t.UpdatedAt.Before(startOfToday) {
				included = append(included, bucketed{task: t, column: "failed"})
				eventTaskIDs = append(eventTaskIDs, t.ID)
			}
		}
	}

	var latestEvents map[uuid.UUID]*domain.TaskEvent
	if len(eventTaskIDs) > 0 {
		latestEvents, _ = h.Tasks.GetLatestEventsForTasks(r.Context(), eventTaskIDs)
	}
	qualityIDs := make([]uuid.UUID, 0, len(included))
	for _, item := range included {
		if item.column == "done_today" || item.column == "failed" || item.column == "running" {
			qualityIDs = append(qualityIDs, item.task.ID)
		}
	}
	var qualityByTask map[uuid.UUID]*domain.TaskQuality
	qualityBatchAvailable := false
	if h.Quality != nil && len(qualityIDs) > 0 {
		if batch, ok := h.Quality.(interface {
			GetForTasks(context.Context, uuid.UUID, []uuid.UUID) (map[uuid.UUID]*domain.TaskQuality, error)
		}); ok {
			qualityByTask, err = batch.GetForTasks(r.Context(), userID, qualityIDs)
			qualityBatchAvailable = err == nil
		}
	}

	board := domain.NewWorkforceBoard()
	for _, item := range included {
		t := item.task
		card := domain.BoardCard{
			TaskID:         t.ID,
			Title:          t.Title,
			Manager:        t.ManagerDomain,
			Status:         string(t.Status),
			LeasedBy:       t.LeasedBy,
			LeaseExpiresAt: t.LeaseExpiresAt,
			StartedAt:      t.StartedAt,
			Risk:           domain.DetermineTaskRisk(t),
		}
		if latestEvents != nil {
			if ev, ok := latestEvents[t.ID]; ok {
				card.CurrentStep = domain.ExtractCurrentStep(ev)
			}
		}
		if h.Quality != nil && (item.column == "done_today" || item.column == "failed" || item.column == "running") {
			q := qualityByTask[t.ID]
			if !qualityBatchAvailable {
				q, _ = h.Quality.Get(r.Context(), userID, t.ID)
			}
			if q != nil {
				card.Quality = &domain.BoardQuality{
					Score:   q.Score,
					Verdict: q.Verdict,
				}
			}
		}

		switch item.column {
		case "queued":
			board.Columns.Queued = append(board.Columns.Queued, card)
		case "running":
			board.Columns.Running = append(board.Columns.Running, card)
		case "waiting":
			board.Columns.Waiting = append(board.Columns.Waiting, card)
		case "done_today":
			board.Columns.DoneToday = append(board.Columns.DoneToday, card)
		case "failed":
			board.Columns.Failed = append(board.Columns.Failed, card)
		}
	}

	httputil.JSON(w, http.StatusOK, board)
}
