package handlers

import (
	"net/http"

	"github.com/griffin/core/internal/api/httputil"
	"github.com/griffin/core/internal/api/middleware"
	"github.com/griffin/core/internal/repository"
)

// MorningShadowHandler returns only the signed-in owner's latest read-only shadow brief.
func MorningShadowHandler(ops *repository.OperationRepository) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		userID, err := middleware.GetUserID(r.Context())
		if err != nil {
			httputil.ErrorJSON(w, err)
			return
		}
		history, err := ops.RecentResults(r.Context(), userID, "brief_morning_shadow", 7)
		if err != nil {
			httputil.ErrorJSON(w, err)
			return
		}
		var latest *repository.OperationResult
		if len(history) > 0 {
			latest = &history[0]
		}
		httputil.JSON(w, http.StatusOK, map[string]any{"available": latest != nil, "latest": latest, "history": history})
	}
}
