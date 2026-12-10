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
		result, err := ops.LatestResult(r.Context(), userID, "brief_morning_shadow")
		if err != nil {
			httputil.ErrorJSON(w, err)
			return
		}
		httputil.JSON(w, http.StatusOK, map[string]any{"available": result != nil, "latest": result})
	}
}
