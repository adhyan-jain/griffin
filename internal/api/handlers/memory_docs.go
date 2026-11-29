package handlers

import (
	"encoding/json"
	"net/http"
	"strconv"

	"github.com/griffin/core/internal/api/httputil"
	"github.com/griffin/core/internal/api/middleware"
	"github.com/griffin/core/internal/domain"
	"github.com/griffin/core/internal/service"
)

// MemoryDocsHandler exposes the soul/user/memory Markdown triad over HTTP.
type MemoryDocsHandler struct {
	Svc *service.MemoryDocsService
}

// NewMemoryDocsHandler constructs a MemoryDocsHandler.
func NewMemoryDocsHandler(svc *service.MemoryDocsService) *MemoryDocsHandler {
	return &MemoryDocsHandler{Svc: svc}
}

// Get handles GET /api/v1/memory/{kind}.
func (h *MemoryDocsHandler) Get(w http.ResponseWriter, r *http.Request) {
	userID, err := middleware.GetUserID(r.Context())
	if err != nil {
		httputil.ErrorJSON(w, domain.ErrUnauthorized)
		return
	}
	kind, err := domain.ParseMemoryDocKind(r.PathValue("kind"))
	if err != nil {
		httputil.ErrorJSON(w, err)
		return
	}
	doc, err := h.Svc.Get(r.Context(), userID, kind)
	if err != nil {
		httputil.ErrorJSON(w, err)
		return
	}
	httputil.JSON(w, http.StatusOK, doc)
}

// Put handles PUT /api/v1/memory/{kind} with optimistic concurrency on base_version.
func (h *MemoryDocsHandler) Put(w http.ResponseWriter, r *http.Request) {
	userID, err := middleware.GetUserID(r.Context())
	if err != nil {
		httputil.ErrorJSON(w, domain.ErrUnauthorized)
		return
	}
	kind, err := domain.ParseMemoryDocKind(r.PathValue("kind"))
	if err != nil {
		httputil.ErrorJSON(w, err)
		return
	}
	var req struct {
		Content     string `json:"content"`
		BaseVersion int    `json:"base_version"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		httputil.ErrorJSON(w, domain.ErrValidation)
		return
	}
	doc, err := h.Svc.Save(r.Context(), userID, kind, req.Content, req.BaseVersion, "owner")
	if err != nil {
		httputil.ErrorJSON(w, err)
		return
	}
	httputil.JSON(w, http.StatusOK, map[string]any{
		"kind":       doc.Kind,
		"version":    doc.Version,
		"updated_at": doc.UpdatedAt,
	})
}

// ListVersions handles GET /api/v1/memory/{kind}/versions.
func (h *MemoryDocsHandler) ListVersions(w http.ResponseWriter, r *http.Request) {
	userID, err := middleware.GetUserID(r.Context())
	if err != nil {
		httputil.ErrorJSON(w, domain.ErrUnauthorized)
		return
	}
	kind, err := domain.ParseMemoryDocKind(r.PathValue("kind"))
	if err != nil {
		httputil.ErrorJSON(w, err)
		return
	}
	versions, err := h.Svc.ListVersions(r.Context(), userID, kind)
	if err != nil {
		httputil.ErrorJSON(w, err)
		return
	}
	httputil.JSON(w, http.StatusOK, map[string]any{"versions": versions})
}

// GetVersion handles GET /api/v1/memory/{kind}/versions/{v}.
func (h *MemoryDocsHandler) GetVersion(w http.ResponseWriter, r *http.Request) {
	userID, err := middleware.GetUserID(r.Context())
	if err != nil {
		httputil.ErrorJSON(w, domain.ErrUnauthorized)
		return
	}
	kind, err := domain.ParseMemoryDocKind(r.PathValue("kind"))
	if err != nil {
		httputil.ErrorJSON(w, err)
		return
	}
	v, err := strconv.Atoi(r.PathValue("v"))
	if err != nil || v < 1 {
		httputil.ErrorJSON(w, domain.ErrValidation)
		return
	}
	ver, err := h.Svc.GetVersion(r.Context(), userID, kind, v)
	if err != nil {
		httputil.ErrorJSON(w, err)
		return
	}
	httputil.JSON(w, http.StatusOK, ver)
}
