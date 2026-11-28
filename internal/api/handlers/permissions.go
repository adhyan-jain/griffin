package handlers

import (
	"errors"
	"net/http"

	"github.com/griffin/core/internal/api/httputil"
	"github.com/griffin/core/internal/api/middleware"
	"github.com/griffin/core/internal/policy"
	"github.com/griffin/core/internal/service"
)

// PermissionsHandler serves the owner's permission policy to the owner (JWT) and to their hosts (token).
type PermissionsHandler struct {
	svc    *service.PolicyService
	memory *policy.Memory
}

// NewPermissionsHandler builds a PermissionsHandler.
func NewPermissionsHandler(svc *service.PolicyService, memory *policy.Memory) *PermissionsHandler {
	return &PermissionsHandler{svc: svc, memory: memory}
}

// Get returns the owner's policy and its version.
func (h *PermissionsHandler) Get(w http.ResponseWriter, r *http.Request) {
	userID, err := middleware.GetUserID(r.Context())
	if err != nil {
		httputil.ErrorJSON(w, err)
		return
	}
	v, err := h.svc.Get(r.Context(), userID)
	if err != nil {
		httputil.ErrorJSON(w, err)
		return
	}
	httputil.JSON(w, http.StatusOK, v)
}

type putPolicyRequest struct {
	Policy  policy.Policy `json:"policy"`
	Version int           `json:"version"`
}

// Put replaces the policy. The request names the version it read; a stale one is a 409.
func (h *PermissionsHandler) Put(w http.ResponseWriter, r *http.Request) {
	userID, err := middleware.GetUserID(r.Context())
	if err != nil {
		httputil.ErrorJSON(w, err)
		return
	}
	var req putPolicyRequest
	if err := decodeBody(r, &req); err != nil {
		httputil.ErrorJSON(w, err)
		return
	}
	v, err := h.svc.Put(r.Context(), userID, req.Policy, req.Version)
	if err != nil {
		httputil.ErrorJSON(w, err)
		return
	}
	httputil.JSON(w, http.StatusOK, v)
}

// HostGet returns the policy to the host that belongs to the owner. It is read-only for hosts.
func (h *PermissionsHandler) HostGet(w http.ResponseWriter, r *http.Request) {
	host := middleware.GetHost(r.Context())
	v, err := h.svc.Get(r.Context(), host.UserID)
	if err != nil {
		httputil.ErrorJSON(w, err)
		return
	}
	httputil.JSON(w, http.StatusOK, v)
}

// ListSuggestions returns suggested auto-approval rules for the user.
func (h *PermissionsHandler) ListSuggestions(w http.ResponseWriter, r *http.Request) {
	userID, err := middleware.GetUserID(r.Context())
	if err != nil {
		httputil.ErrorJSON(w, err)
		return
	}
	if h.memory == nil || h.memory.Store == nil {
		httputil.JSON(w, http.StatusOK, []policy.MemoryRow{})
		return
	}
	list, err := h.memory.Store.ListSuggested(r.Context(), userID)
	if err != nil {
		httputil.ErrorJSON(w, err)
		return
	}
	if list == nil {
		list = []policy.MemoryRow{}
	}
	httputil.JSON(w, http.StatusOK, list)
}

type acceptSuggestionRequest struct {
	Key    string `json:"key"`
	RuleID string `json:"rule_id"`
}

// AcceptSuggestion accepts a suggested auto-approval rule.
func (h *PermissionsHandler) AcceptSuggestion(w http.ResponseWriter, r *http.Request) {
	userID, err := middleware.GetUserID(r.Context())
	if err != nil {
		httputil.ErrorJSON(w, err)
		return
	}
	if h.memory == nil {
		httputil.ErrorJSON(w, errors.New("permission memory not available"))
		return
	}
	var req acceptSuggestionRequest
	if err := decodeBody(r, &req); err != nil {
		httputil.ErrorJSON(w, err)
		return
	}
	key := req.Key
	if key == "" {
		key = req.RuleID
	}
	if key == "" {
		httputil.ErrorJSON(w, errors.New("key is required"))
		return
	}
	rule, err := h.memory.Accept(r.Context(), userID, key, "owner")
	if err != nil {
		httputil.ErrorJSON(w, err)
		return
	}
	httputil.JSON(w, http.StatusOK, map[string]any{"accepted": true, "rule": rule})
}

type dismissSuggestionRequest struct {
	Key       string `json:"key"`
	Permanent bool   `json:"permanent"`
}

// DismissSuggestion dismisses or snoozes a suggested auto-approval rule.
func (h *PermissionsHandler) DismissSuggestion(w http.ResponseWriter, r *http.Request) {
	userID, err := middleware.GetUserID(r.Context())
	if err != nil {
		httputil.ErrorJSON(w, err)
		return
	}
	if h.memory == nil {
		httputil.ErrorJSON(w, errors.New("permission memory not available"))
		return
	}
	var req dismissSuggestionRequest
	if err := decodeBody(r, &req); err != nil {
		httputil.ErrorJSON(w, err)
		return
	}
	if req.Key == "" {
		httputil.ErrorJSON(w, errors.New("key is required"))
		return
	}
	if err := h.memory.Dismiss(r.Context(), userID, req.Key, req.Permanent); err != nil {
		httputil.ErrorJSON(w, err)
		return
	}
	httputil.JSON(w, http.StatusOK, map[string]any{"dismissed": true})
}
