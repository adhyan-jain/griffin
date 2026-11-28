package handlers

import (
	"encoding/json"
	"net/http"
	"strings"

	"github.com/google/uuid"

	"github.com/griffin/core/internal/api/httputil"
	"github.com/griffin/core/internal/api/middleware"
	"github.com/griffin/core/internal/domain"
	"github.com/griffin/core/internal/service"
)

// RoadblockHandler serves endpoints for listing and answering roadblocks.
type RoadblockHandler struct {
	roadblocks *service.Roadblocks
}

// NewRoadblockHandler creates a new RoadblockHandler.
func NewRoadblockHandler(roadblocks *service.Roadblocks) *RoadblockHandler {
	return &RoadblockHandler{roadblocks: roadblocks}
}

// ListOpen serves GET /api/v1/roadblocks.
func (h *RoadblockHandler) ListOpen(w http.ResponseWriter, r *http.Request) {
	userID, err := middleware.GetUserID(r.Context())
	if err != nil {
		httputil.ErrorJSON(w, err)
		return
	}

	list, err := h.roadblocks.ListOpen(r.Context(), userID)
	if err != nil {
		httputil.ErrorJSON(w, err)
		return
	}
	if list == nil {
		list = []*domain.Roadblock{}
	}

	httputil.JSON(w, http.StatusOK, map[string]any{"roadblocks": list})
}

// RespondRequest represents the request body for POST /api/v1/roadblocks/{id}/respond.
type RespondRequest struct {
	Answer string `json:"answer"`
	Via    string `json:"via,omitempty"`
}

// Respond serves POST /api/v1/roadblocks/{id}/respond.
func (h *RoadblockHandler) Respond(w http.ResponseWriter, r *http.Request) {
	userID, err := middleware.GetUserID(r.Context())
	if err != nil {
		httputil.ErrorJSON(w, err)
		return
	}

	idStr := strings.TrimSpace(r.PathValue("id"))
	id, err := uuid.Parse(idStr)
	if err != nil {
		httputil.ErrorJSON(w, domain.ErrValidation)
		return
	}

	var req RespondRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		httputil.ErrorJSON(w, domain.ErrValidation)
		return
	}

	rb, err := h.roadblocks.Respond(r.Context(), userID, id, req.Answer, req.Via)
	if err != nil {
		httputil.ErrorJSON(w, err)
		return
	}

	httputil.JSON(w, http.StatusOK, map[string]any{"roadblock": rb})
}
