package handlers

import (
	"encoding/json"
	"net/http"
	"strings"

	"github.com/griffin/core/internal/api/httputil"
	"github.com/griffin/core/internal/api/middleware"
	"github.com/griffin/core/internal/domain"
	"github.com/griffin/core/internal/repository"
	"github.com/griffin/core/internal/service"
)

// InboxHandler provides HTTP endpoints for Gmail synchronization and assessment tracking.
type InboxHandler struct {
	syncer *service.GmailSyncer
	repo   *repository.InboxRepository
}

// NewInboxHandler constructs an InboxHandler.
func NewInboxHandler(syncer *service.GmailSyncer, repo *repository.InboxRepository) *InboxHandler {
	return &InboxHandler{syncer: syncer, repo: repo}
}

// SyncRequest represents the payload to process new or incremental email batches.
type SyncRequest struct {
	Messages   []domain.EmailMessage `json:"messages"`
	NextCursor string                `json:"next_cursor,omitempty"`
}

// Sync processes email messages and extracts recruiter assessments and deadlines.
func (h *InboxHandler) Sync(w http.ResponseWriter, r *http.Request) {
	if h.syncer == nil {
		http.Error(w, "syncer not configured", http.StatusServiceUnavailable)
		return
	}

	userID, err := middleware.GetUserID(r.Context())
	if err != nil {
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}

	var req SyncRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, "invalid request body: "+err.Error(), http.StatusBadRequest)
		return
	}
	if len(req.NextCursor) > 1024 || strings.ContainsAny(req.NextCursor, "\x00\r\n") {
		http.Error(w, "invalid Gmail history cursor", http.StatusBadRequest)
		return
	}

	res, err := h.syncer.ProcessMessagesWithCursor(r.Context(), userID, req.Messages, req.NextCursor)
	if err != nil {
		httputil.ErrorJSON(w, err)
		return
	}

	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(res)
}

// SyncState returns the owner's durable Gmail history cursor for an incremental
// fetch. The cursor advances only when the corresponding message batch commits.
func (h *InboxHandler) SyncState(w http.ResponseWriter, r *http.Request) {
	if h.syncer == nil {
		http.Error(w, "syncer not configured", http.StatusServiceUnavailable)
		return
	}
	userID, err := middleware.GetUserID(r.Context())
	if err != nil {
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}
	cursor, err := h.syncer.CurrentCursor(r.Context(), userID)
	if err != nil {
		http.Error(w, "connector sync state unavailable", http.StatusServiceUnavailable)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]string{"source": "gmail", "cursor": cursor})
}

// Assessments lists pending technical assessments for the authenticated user.
func (h *InboxHandler) Assessments(w http.ResponseWriter, r *http.Request) {
	if h.repo == nil {
		http.Error(w, "inbox repository not configured", http.StatusServiceUnavailable)
		return
	}

	userID, err := middleware.GetUserID(r.Context())
	if err != nil {
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}

	assessments, err := h.repo.ListActiveAssessments(r.Context(), userID, nil)
	if err != nil {
		httputil.ErrorJSON(w, err)
		return
	}

	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{
		"assessments": assessments,
	})
}
