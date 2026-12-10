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
	"github.com/griffin/core/internal/provider/gemini"
	"github.com/griffin/core/internal/repository"
	"github.com/griffin/core/internal/service"
)

type ApprovalHandler struct {
	engine       *service.TaskEngine
	approvalRepo repository.ApprovalRepository
	wakeup       RunnerWakeup
	brain        VoiceBrain
}

func NewApprovalHandler(engine *service.TaskEngine, approvalRepo repository.ApprovalRepository, wakeup RunnerWakeup) *ApprovalHandler {
	return &ApprovalHandler{
		engine:       engine,
		approvalRepo: approvalRepo,
		wakeup:       wakeup,
	}
}

func (h *ApprovalHandler) WithBrain(brain VoiceBrain) *ApprovalHandler {
	h.brain = brain
	return h
}

func (h *ApprovalHandler) ListApprovals(w http.ResponseWriter, r *http.Request) {
	userID, err := middleware.GetUserID(r.Context())
	if err != nil {
		httputil.ErrorJSON(w, domain.ErrUnauthorized)
		return
	}

	var status *domain.ApprovalStatus
	if s := r.URL.Query().Get("status"); s != "" {
		st := domain.ApprovalStatus(s)
		status = &st
	}
	pageRequested := r.URL.Query().Get("limit") != "" || r.URL.Query().Get("before") != "" || r.URL.Query().Get("before_id") != ""
	if pageRequested {
		limit := 50
		if raw := r.URL.Query().Get("limit"); raw != "" {
			parsed, parseErr := strconv.Atoi(raw)
			if parseErr != nil || parsed < 1 {
				http.Error(w, "invalid approval page limit", http.StatusBadRequest)
				return
			}
			limit = min(parsed, 100)
		}
		var before *time.Time
		var beforeID *uuid.UUID
		if raw := r.URL.Query().Get("before"); raw != "" {
			at, parseErr := time.Parse(time.RFC3339Nano, raw)
			if parseErr != nil {
				http.Error(w, "invalid before timestamp", http.StatusBadRequest)
				return
			}
			id, parseErr := uuid.Parse(r.URL.Query().Get("before_id"))
			if parseErr != nil {
				http.Error(w, "invalid before approval id", http.StatusBadRequest)
				return
			}
			before, beforeID = &at, &id
		} else if r.URL.Query().Get("before_id") != "" {
			http.Error(w, "before_id requires before timestamp", http.StatusBadRequest)
			return
		}
		pager, ok := h.approvalRepo.(interface {
			ListApprovalsBefore(context.Context, uuid.UUID, *domain.ApprovalStatus, int, *time.Time, *uuid.UUID) ([]*domain.Approval, error)
		})
		if !ok {
			if before != nil {
				http.Error(w, "approval pagination is unavailable", http.StatusNotImplemented)
				return
			}
		} else {
			approvals, err := pager.ListApprovalsBefore(r.Context(), userID, status, limit, before, beforeID)
			if err != nil {
				httputil.ErrorJSON(w, err)
				return
			}
			if approvals == nil {
				approvals = []*domain.Approval{}
			}
			httputil.JSON(w, http.StatusOK, approvals)
			return
		}
	}

	approvals, err := h.approvalRepo.ListApprovals(r.Context(), userID, status)
	if err != nil {
		httputil.ErrorJSON(w, err)
		return
	}
	if approvals == nil {
		approvals = []*domain.Approval{}
	}

	httputil.JSON(w, http.StatusOK, approvals)
}

func (h *ApprovalHandler) CountApprovals(w http.ResponseWriter, r *http.Request) {
	userID, err := middleware.GetUserID(r.Context())
	if err != nil {
		httputil.ErrorJSON(w, domain.ErrUnauthorized)
		return
	}
	var status *domain.ApprovalStatus
	if raw := r.URL.Query().Get("status"); raw != "" {
		value := domain.ApprovalStatus(raw)
		status = &value
	}
	counter, ok := h.approvalRepo.(interface {
		CountApprovals(context.Context, uuid.UUID, *domain.ApprovalStatus) (int64, error)
	})
	if !ok {
		http.Error(w, "approval counts are unavailable", http.StatusNotImplemented)
		return
	}
	count, err := counter.CountApprovals(r.Context(), userID, status)
	if err != nil {
		httputil.ErrorJSON(w, err)
		return
	}
	httputil.JSON(w, http.StatusOK, map[string]int64{"count": count})
}

type RespondApprovalRequest struct {
	Decision string `json:"decision"` // "APPROVE" or "REJECT"
	Reason   string `json:"reason"`
}

func (h *ApprovalHandler) RespondApproval(w http.ResponseWriter, r *http.Request) {
	userID, err := middleware.GetUserID(r.Context())
	if err != nil {
		httputil.ErrorJSON(w, domain.ErrUnauthorized)
		return
	}

	idStr := r.PathValue("id")
	approvalID, err := uuid.Parse(idStr)
	if err != nil {
		httputil.ErrorJSON(w, errors.Join(domain.ErrValidation, errors.New("invalid approval id format")))
		return
	}

	var req RespondApprovalRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		httputil.ErrorJSON(w, errors.Join(domain.ErrValidation, err))
		return
	}

	approved := false
	if strings.EqualFold(req.Decision, "APPROVE") || strings.EqualFold(req.Decision, "APPROVED") {
		approved = true
	} else if !strings.EqualFold(req.Decision, "REJECT") && !strings.EqualFold(req.Decision, "REJECTED") {
		httputil.ErrorJSON(w, errors.Join(domain.ErrValidation, errors.New("decision must be APPROVE or REJECT")))
		return
	}

	app, err := h.engine.RespondApproval(r.Context(), approvalID, userID, approved, req.Reason)
	if err != nil {
		httputil.ErrorJSON(w, err)
		return
	}

	if approved && h.wakeup != nil {
		// Synchronous (bounded) for Lambda; best-effort, the scheduler tick retries.
		wakeCtx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
		_ = h.wakeup.TriggerWakeup(wakeCtx)
		cancel()
	}

	httputil.JSON(w, http.StatusOK, app)
}

type EditApprovalRequest struct {
	Text string `json:"text"`
}

// EditApproval changes the text of a message that is waiting for approval; the owner then approves the new text.
func (h *ApprovalHandler) EditApproval(w http.ResponseWriter, r *http.Request) {
	userID, err := middleware.GetUserID(r.Context())
	if err != nil {
		httputil.ErrorJSON(w, domain.ErrUnauthorized)
		return
	}
	approvalID, err := uuid.Parse(r.PathValue("id"))
	if err != nil {
		httputil.ErrorJSON(w, errors.Join(domain.ErrValidation, errors.New("invalid approval id format")))
		return
	}
	var req EditApprovalRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil || strings.TrimSpace(req.Text) == "" {
		httputil.ErrorJSON(w, errors.Join(domain.ErrValidation, errors.New("text is required")))
		return
	}
	app, err := h.engine.EditApproval(r.Context(), approvalID, userID, req.Text)
	if err != nil {
		httputil.ErrorJSON(w, err)
		return
	}
	httputil.JSON(w, http.StatusOK, app)
}

type ReviseApprovalRequest struct {
	Instruction string `json:"instruction"`
}

func extractApprovalDraftField(payload map[string]any) (textField, currentText string) {
	for _, field := range []string{"cover_note", "draft", "body", "text", "message"} {
		if val, ok := payload[field].(string); ok && strings.TrimSpace(val) != "" {
			return field, val
		}
	}
	return "cover_note", ""
}

func (h *ApprovalHandler) reviseSingleApproval(ctx context.Context, userID, approvalID uuid.UUID, instruction string) (*domain.Approval, error) {
	app, err := h.approvalRepo.GetApprovalByID(ctx, approvalID)
	if err != nil {
		return nil, err
	}
	if app.UserID != userID {
		return nil, domain.ErrNotFound
	}
	if app.Status != domain.ApprovalStatusPending {
		return nil, domain.ErrApprovalNotPending
	}

	var payload map[string]any
	if err := json.Unmarshal(app.ActionPayload, &payload); err != nil || payload == nil {
		payload = make(map[string]any)
	}

	textField, currentText := extractApprovalDraftField(payload)
	if h.brain == nil || !h.brain.Enabled() || currentText == "" {
		return nil, fmt.Errorf("%w: revision model is unavailable or disabled", domain.ErrValidation)
	}

	sysPrompt := "You are JJ, the owner's AI career and outreach assistant. Rewrite the provided draft or cover note based strictly on the user's instructions. Use only facts already present in the draft or the instruction; never add projects, metrics, employers, dates or other claims. Maintain a warm, polite, humble tone, strictly zero emojis. Return ONLY the revised draft with no preamble."
	turns := []gemini.Turn{
		{Role: "user", Text: fmt.Sprintf("Current draft:\n%s\n\nRevision request:\n%s", currentText, instruction)},
	}
	out, err := h.brain.Chat(ctx, sysPrompt, turns)
	if err != nil || strings.TrimSpace(out) == "" {
		slog.Warn("approval revision model failed", "approval_id", approvalID, "error", err)
		return nil, fmt.Errorf("%w: revision model failed to generate response", domain.ErrValidation)
	}
	revisedText := strings.TrimSpace(out)

	payload[textField] = revisedText
	if textField == "draft" || textField == "cover_note" || textField == "body" {
		payload["text"] = revisedText
	}
	newPayload, err := json.Marshal(payload)
	if err != nil {
		return nil, err
	}

	updatedApp, err := h.engine.ReviseApprovalWithPayload(ctx, approvalID, userID, newPayload, app.Summary, instruction)
	if err != nil {
		slog.Error("approval revision persistence failed", "approval_id", approvalID, "error", err)
		return nil, err
	}
	return updatedApp, nil
}

// ReviseApproval enables interactive AI chat to improve and revise approval text/pitches in place.
func (h *ApprovalHandler) ReviseApproval(w http.ResponseWriter, r *http.Request) {
	userID, err := middleware.GetUserID(r.Context())
	if err != nil {
		httputil.ErrorJSON(w, domain.ErrUnauthorized)
		return
	}
	approvalID, err := uuid.Parse(r.PathValue("id"))
	if err != nil {
		httputil.ErrorJSON(w, errors.Join(domain.ErrValidation, errors.New("invalid approval id format")))
		return
	}
	var req ReviseApprovalRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil || strings.TrimSpace(req.Instruction) == "" {
		httputil.ErrorJSON(w, errors.Join(domain.ErrValidation, errors.New("instruction is required")))
		return
	}

	updatedApp, err := h.reviseSingleApproval(r.Context(), userID, approvalID, strings.TrimSpace(req.Instruction))
	if err != nil {
		httputil.ErrorJSON(w, err)
		return
	}

	httputil.JSON(w, http.StatusOK, updatedApp)
}

type BatchReviseApprovalRequest struct {
	IDs         []uuid.UUID `json:"ids"`
	Instruction string      `json:"instruction"`
}

type BatchReviseResult struct {
	ID      uuid.UUID `json:"id"`
	Success bool      `json:"success"`
	Error   string    `json:"error,omitempty"`
}

type BatchReviseApprovalResponse struct {
	Revised int                 `json:"revised"`
	Failed  int                 `json:"failed"`
	Total   int                 `json:"total"`
	Items   []*domain.Approval  `json:"items"`
	Results []BatchReviseResult `json:"results"`
}

// BatchReviseApprovals applies one revision instruction across a group of selected pending approvals.
func (h *ApprovalHandler) BatchReviseApprovals(w http.ResponseWriter, r *http.Request) {
	userID, err := middleware.GetUserID(r.Context())
	if err != nil {
		httputil.ErrorJSON(w, domain.ErrUnauthorized)
		return
	}
	var req BatchReviseApprovalRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil || strings.TrimSpace(req.Instruction) == "" {
		httputil.ErrorJSON(w, errors.Join(domain.ErrValidation, errors.New("instruction is required")))
		return
	}
	if len(req.IDs) == 0 {
		httputil.ErrorJSON(w, errors.Join(domain.ErrValidation, errors.New("ids are required")))
		return
	}
	if len(req.IDs) > 50 {
		httputil.ErrorJSON(w, errors.Join(domain.ErrValidation, errors.New("cannot revise more than 50 drafts at once")))
		return
	}
	if h.brain == nil || !h.brain.Enabled() {
		httputil.ErrorJSON(w, fmt.Errorf("%w: revision model is unavailable or disabled", domain.ErrValidation))
		return
	}

	instruction := strings.TrimSpace(req.Instruction)
	results := make([]BatchReviseResult, len(req.IDs))
	items := make([]*domain.Approval, len(req.IDs))

	sem := make(chan struct{}, 5)
	var wg sync.WaitGroup
	for i, id := range req.IDs {
		wg.Add(1)
		go func(idx int, approvalID uuid.UUID) {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()

			updated, revErr := h.reviseSingleApproval(r.Context(), userID, approvalID, instruction)
			if revErr != nil {
				results[idx] = BatchReviseResult{ID: approvalID, Success: false, Error: revErr.Error()}
				return
			}
			results[idx] = BatchReviseResult{ID: approvalID, Success: true}
			items[idx] = updated
		}(i, id)
	}
	wg.Wait()

	res := BatchReviseApprovalResponse{
		Total:   len(req.IDs),
		Items:   make([]*domain.Approval, 0, len(req.IDs)),
		Results: results,
	}
	for i, r := range results {
		if r.Success {
			res.Revised++
			res.Items = append(res.Items, items[i])
		} else {
			res.Failed++
		}
	}

	httputil.JSON(w, http.StatusOK, res)
}

type BatchRespondApprovalRequest struct {
	Decision string      `json:"decision"` // "APPROVE" or "REJECT"
	Reason   string      `json:"reason,omitempty"`
	IDs      []uuid.UUID `json:"ids,omitempty"`
}

type BatchRespondApprovalResponse struct {
	Approved int                `json:"approved"`
	Rejected int                `json:"rejected"`
	Failed   int                `json:"failed"`
	Total    int                `json:"total"`
	Items    []*domain.Approval `json:"items"`
}

func (h *ApprovalHandler) BatchRespondApprovals(w http.ResponseWriter, r *http.Request) {
	userID, err := middleware.GetUserID(r.Context())
	if err != nil {
		httputil.ErrorJSON(w, domain.ErrUnauthorized)
		return
	}

	var req BatchRespondApprovalRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		httputil.ErrorJSON(w, errors.Join(domain.ErrValidation, err))
		return
	}

	approved := false
	if strings.EqualFold(req.Decision, "APPROVE") || strings.EqualFold(req.Decision, "APPROVED") {
		approved = true
	} else if !strings.EqualFold(req.Decision, "REJECT") && !strings.EqualFold(req.Decision, "REJECTED") {
		httputil.ErrorJSON(w, errors.Join(domain.ErrValidation, errors.New("decision must be APPROVE or REJECT")))
		return
	}

	targetIDs := req.IDs
	if len(targetIDs) == 0 {
		statusPending := domain.ApprovalStatusPending
		pending, err := h.approvalRepo.ListApprovals(r.Context(), userID, &statusPending)
		if err != nil {
			httputil.ErrorJSON(w, err)
			return
		}
		for _, a := range pending {
			targetIDs = append(targetIDs, a.ID)
		}
	}

	res := BatchRespondApprovalResponse{
		Total: len(targetIDs),
		Items: make([]*domain.Approval, 0, len(targetIDs)),
	}

	reason := req.Reason
	if reason == "" {
		if approved {
			reason = "Bulk approved"
		} else {
			reason = "Bulk rejected"
		}
	}

	for _, id := range targetIDs {
		app, err := h.engine.RespondApproval(r.Context(), id, userID, approved, reason)
		if err != nil {
			res.Failed++
			continue
		}
		if approved {
			res.Approved++
		} else {
			res.Rejected++
		}
		res.Items = append(res.Items, app)
	}

	if res.Approved > 0 && h.wakeup != nil {
		wakeCtx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
		_ = h.wakeup.TriggerWakeup(wakeCtx)
		cancel()
	}

	httputil.JSON(w, http.StatusOK, res)
}
