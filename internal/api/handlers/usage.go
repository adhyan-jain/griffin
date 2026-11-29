package handlers

import (
	"net/http"
	"strconv"

	"github.com/griffin/core/internal/api/httputil"
	"github.com/griffin/core/internal/api/middleware"
	"github.com/griffin/core/internal/domain"
	"github.com/griffin/core/internal/repository"
)

// UsageHandler exposes GET /api/v1/usage?days=.
type UsageHandler struct {
	Repo repository.UsageRepository
}

// NewUsageHandler constructs a UsageHandler.
func NewUsageHandler(repo repository.UsageRepository) *UsageHandler {
	return &UsageHandler{Repo: repo}
}

// GetUsage handles GET /api/v1/usage?days=.
func (h *UsageHandler) GetUsage(w http.ResponseWriter, r *http.Request) {
	userID, err := middleware.GetUserID(r.Context())
	if err != nil {
		httputil.ErrorJSON(w, domain.ErrUnauthorized)
		return
	}
	days := 1
	if raw := r.URL.Query().Get("days"); raw != "" {
		if n, err := strconv.Atoi(raw); err == nil && n > 0 {
			days = n
		}
	}
	report, err := h.Repo.Summarize(r.Context(), userID, days)
	if err != nil {
		httputil.ErrorJSON(w, err)
		return
	}
	httputil.JSON(w, http.StatusOK, report)
}
