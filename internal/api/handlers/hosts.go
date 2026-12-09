package handlers

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/griffin/core/internal/api/httputil"
	"github.com/griffin/core/internal/api/middleware"
	"github.com/griffin/core/internal/domain"
	"github.com/griffin/core/internal/service"
)

// HostHandler serves two audiences: the owner (user JWT) manages hosts, and a host (host token) takes work.
type HostHandler struct {
	svc    *service.HostService
	engine *service.TaskEngine
	policy *service.PolicyService // optional
	// trackers shows a task its tracker's shared list and files the list it hands back; optional.
	trackers *service.TrackerLists
	// archiver tidies the owner's old finished tasks while hosts poll for work; optional.
	archiver *service.AutoArchiver
	// codeBudget replaces RunInCodeBudget when set (tests).
	codeBudget time.Duration
}

// WithAutoArchive makes a host's claim also archive the owner's old, finished, minor tasks (at most hourly).
func (h *HostHandler) WithAutoArchive(a *service.AutoArchiver) *HostHandler {
	h.archiver = a
	return h
}

// WithTrackerLists makes tasks run on a device see and update the shared tracker lists, as in the cloud.
func (h *HostHandler) WithTrackerLists(t *service.TrackerLists) *HostHandler {
	h.trackers = t
	return h
}

// NewHostHandler builds a HostHandler.
func NewHostHandler(svc *service.HostService, engine *service.TaskEngine, policy *service.PolicyService) *HostHandler {
	return &HostHandler{svc: svc, engine: engine, policy: policy}
}

func decodeBody(r *http.Request, v any) error {
	if err := json.NewDecoder(r.Body).Decode(v); err != nil {
		return errors.Join(domain.ErrValidation, err)
	}
	return nil
}

// ---- owner endpoints (user JWT) ----

type registerHostRequest struct {
	Name         string          `json:"name"`
	Kind         domain.HostKind `json:"kind"`
	Capabilities []string        `json:"capabilities"`
}

// RegisterHost creates a host and returns its token once.
func (h *HostHandler) RegisterHost(w http.ResponseWriter, r *http.Request) {
	userID, err := middleware.GetUserID(r.Context())
	if err != nil {
		httputil.ErrorJSON(w, err)
		return
	}
	var req registerHostRequest
	if err := decodeBody(r, &req); err != nil {
		httputil.ErrorJSON(w, err)
		return
	}
	host, token, err := h.svc.Register(r.Context(), userID, req.Name, req.Kind, req.Capabilities)
	if err != nil {
		httputil.ErrorJSON(w, err)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	httputil.JSON(w, http.StatusCreated, map[string]any{
		"host":  host,
		"token": token, // shown once; only its hash is kept
	})
}

// ListHosts returns the owner's hosts, the elected mode and tasks waiting for a host.
func (h *HostHandler) ListHosts(w http.ResponseWriter, r *http.Request) {
	userID, err := middleware.GetUserID(r.Context())
	if err != nil {
		httputil.ErrorJSON(w, err)
		return
	}
	ov, err := h.svc.Overview(r.Context(), userID)
	if err != nil {
		httputil.ErrorJSON(w, err)
		return
	}
	httputil.JSON(w, http.StatusOK, ov)
}

type updateHostRequest struct {
	Paused       *bool    `json:"paused,omitempty"`
	Capabilities []string `json:"capabilities,omitempty"`
	// SetCapabilities distinguishes "no change" from "grant nothing".
	SetCapabilities bool `json:"set_capabilities,omitempty"`
}

// UpdateHost pauses or resumes a host and/or replaces the capabilities the owner grants it.
func (h *HostHandler) UpdateHost(w http.ResponseWriter, r *http.Request) {
	userID, err := middleware.GetUserID(r.Context())
	if err != nil {
		httputil.ErrorJSON(w, err)
		return
	}
	id, err := uuid.Parse(r.PathValue("id"))
	if err != nil {
		httputil.ErrorJSON(w, errors.Join(domain.ErrValidation, errors.New("invalid host id")))
		return
	}
	var req updateHostRequest
	if err := decodeBody(r, &req); err != nil {
		httputil.ErrorJSON(w, err)
		return
	}
	if req.Paused == nil && !req.SetCapabilities {
		httputil.ErrorJSON(w, errors.Join(domain.ErrValidation, errors.New("nothing to update")))
		return
	}
	if req.Paused != nil {
		if err := h.svc.SetPaused(r.Context(), userID, id, *req.Paused); err != nil {
			httputil.ErrorJSON(w, err)
			return
		}
	}
	if req.SetCapabilities {
		if err := h.svc.SetGranted(r.Context(), userID, id, req.Capabilities); err != nil {
			httputil.ErrorJSON(w, err)
			return
		}
	}
	httputil.JSON(w, http.StatusOK, map[string]string{"message": "Host updated"})
}

// RevokeHost permanently disables a host's token.
func (h *HostHandler) RevokeHost(w http.ResponseWriter, r *http.Request) {
	userID, err := middleware.GetUserID(r.Context())
	if err != nil {
		httputil.ErrorJSON(w, err)
		return
	}
	id, err := uuid.Parse(r.PathValue("id"))
	if err != nil {
		httputil.ErrorJSON(w, errors.Join(domain.ErrValidation, errors.New("invalid host id")))
		return
	}
	if err := h.svc.Revoke(r.Context(), userID, id); err != nil {
		httputil.ErrorJSON(w, err)
		return
	}
	httputil.JSON(w, http.StatusOK, map[string]string{"message": "Host revoked"})
}

// ---- host endpoints (host token) ----

type hostHeartbeatRequest struct {
	Capabilities []string `json:"capabilities"`
	Version      string   `json:"version"`
}

// Heartbeat records presence and what the host can currently do. The reply tells the host what the owner
// allows right now, so a pause or a capability change takes effect within one beat.
func (h *HostHandler) Heartbeat(w http.ResponseWriter, r *http.Request) {
	host := middleware.GetHost(r.Context())
	var req hostHeartbeatRequest
	if err := decodeBody(r, &req); err != nil {
		httputil.ErrorJSON(w, err)
		return
	}
	if req.Capabilities == nil {
		req.Capabilities = []string{}
	}
	if err := h.svc.Heartbeat(r.Context(), host, req.Capabilities, req.Version); err != nil {
		httputil.ErrorJSON(w, err)
		return
	}
	// Report the owner-granted set intersected with what was just advertised.
	adv, _ := domain.NormalizeHostCapabilities(req.Capabilities)
	effective := (&domain.Host{Capabilities: host.Capabilities, Advertised: adv}).EffectiveCapabilities()
	if effective == nil {
		effective = []string{}
	}
	// The host refetches the policy only when this number changes.
	policyVersion := 0
	if h.policy != nil {
		if v, err := h.policy.Version(r.Context(), host.UserID); err == nil {
			policyVersion = v
		}
	}
	httputil.JSON(w, http.StatusOK, map[string]any{
		"policy_version":         policyVersion,
		"now":                    time.Now().UTC(),
		"paused":                 host.Paused,
		"granted":                host.Capabilities,
		"effective_capabilities": effective,
		"live_window_seconds":    int(domain.HostLiveWindow / time.Second),
	})
}

var reapEvery = &service.Every{Interval: time.Minute}

// autoArchive is best effort and bounded: it never delays or fails the claim it rides on.
func (h *HostHandler) autoArchive(ctx context.Context, userID uuid.UUID) {
	if h.archiver == nil {
		return
	}
	actx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	if n, err := h.archiver.Run(actx, userID); err != nil {
		slog.Warn("auto-archive failed", "user_id", userID, "error", err)
	} else if n > 0 {
		slog.Info("auto-archived finished tasks", "user_id", userID, "tasks", n)
	}
}

// RunInCodeBudget is how long, from the start of a claim request, work done in code may run. The API runs on AWS
// Lambda, which kills a request at 29 seconds and would leave the task RUNNING; routines read this deadline from their
// context and finish with what they did and what is left for the next run, with the rest of the time for the
// answer to be saved and the response sent.
const RunInCodeBudget = 22 * time.Second

// runInCode runs a claimed task's code-only routine under a deadline RunInCodeBudget after the request began.
func (h *HostHandler) runInCode(ctx context.Context, start time.Time, task *domain.Task) (string, service.CodeOutcome) {
	budget := RunInCodeBudget
	if h.codeBudget > 0 {
		budget = h.codeBudget
	}
	return h.trackers.RunInCodeUntil(ctx, h.engine, task, start.Add(budget))
}

// Claim leases the next task this host can do (204 when there is none).
func (h *HostHandler) Claim(w http.ResponseWriter, r *http.Request) {
	start := time.Now()
	host := middleware.GetHost(r.Context())
	// Hosts ask for work every few seconds, so this is where abandoned tasks (a host that crashed or was restarted
	// mid-task) are put back in the queue; the cloud worker that used to do it is usually asleep.
	if reapEvery.Due() {
		_, _ = h.engine.ReapExpiredLeases(r.Context())
	}
	h.autoArchive(r.Context(), host.UserID)
	res, err := h.svc.Claim(r.Context(), host, r.Header.Get(domain.HostProtocolHeader) != "2")
	if err != nil {
		httputil.ErrorJSON(w, err)
		return
	}
	if res == nil {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	r = r.WithContext(domain.WithTaskClaim(r.Context(), res.Task.ID, res.Task.ClaimGeneration))
	// Tell the host what the owner has already approved for this task. If this lookup fails the list is
	// left empty, which makes the host ask again rather than act: failing closed.
	if approved, aerr := h.engine.ApprovedActionTypes(r.Context(), res.Task); aerr == nil {
		res.ApprovedActions = approved
	}
	// Work that plain code can do (a closed listing dropped, the InternDock sync, the alumni message batch, a batch of
	// applications split into one task each) is done here, so the device has nothing to run.
	if h.trackers != nil && res.Task != nil {
		answer, how := h.runInCode(r.Context(), start, res.Task)
		switch service.FinishInCode(r.Context(), h.engine, res.Task, host.WorkerID(), answer, how) {
		case service.Dropped, service.Answered:
			w.WriteHeader(http.StatusNoContent)
			return
		}
	}
	// An application whose draft the owner approved is finished as written; the device has nothing to run.
	if res.Task != nil && h.engine.FinishApprovedApplication(r.Context(), res.Task, host.WorkerID()) {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	// The device works from a copy of the task that carries its tracker's list; the stored task is unchanged.
	if h.trackers != nil && res.Task != nil {
		res.Task = h.trackers.Prepare(r.Context(), res.Task)
	}
	httputil.JSON(w, http.StatusOK, res)
}

// HostApprovalRequest is a host asking the owner to approve one outward action.
type HostApprovalRequest struct {
	ActionType string                   `json:"action_type"`
	Summary    string                   `json:"summary"`
	RiskLevel  domain.ApprovalRiskLevel `json:"risk_level"`
	Payload    json.RawMessage          `json:"payload"`
}

// RequestApproval pauses a task this host is running until the owner decides. The action type must be a
// host action (it carries a digest of the exact action), and the approval it creates covers only that.
func (h *HostHandler) RequestApproval(w http.ResponseWriter, r *http.Request) {
	host := middleware.GetHost(r.Context())
	id, err := taskIDParam(r)
	if err != nil {
		httputil.ErrorJSON(w, err)
		return
	}
	var req HostApprovalRequest
	if err := decodeBody(r, &req); err != nil {
		httputil.ErrorJSON(w, err)
		return
	}
	if !strings.HasPrefix(req.ActionType, domain.HostActionApprovalPrefix) || len(req.ActionType) > 100 {
		httputil.ErrorJSON(w, errors.Join(domain.ErrValidation, errors.New("action_type must be a host action")))
		return
	}
	req.Summary = strings.TrimSpace(req.Summary)
	if req.Summary == "" || len(req.Summary) > 600 {
		httputil.ErrorJSON(w, errors.Join(domain.ErrValidation, errors.New("summary is required and at most 600 characters")))
		return
	}
	switch req.RiskLevel {
	case domain.ApprovalRiskLow, domain.ApprovalRiskMedium, domain.ApprovalRiskHigh, domain.ApprovalRiskCritical:
	default:
		req.RiskLevel = domain.ApprovalRiskHigh
	}
	r, task, err := h.bindHostClaim(r, host, id)
	if err != nil {
		httputil.ErrorJSON(w, err)
		return
	}
	ah := h.svc.BeginFinish(r.Context(), host, id)
	if err := h.engine.RequestApproval(r.Context(), id, &domain.Approval{
		UserID: task.UserID, TaskID: id, ActionType: req.ActionType, RiskLevel: req.RiskLevel,
		Summary: req.Summary, ActionPayload: req.Payload,
	}); err != nil {
		httputil.ErrorJSON(w, err)
		return
	}
	h.svc.EndFinish(r.Context(), host, ah, "AWAITING_APPROVAL", "")
	httputil.JSON(w, http.StatusOK, map[string]string{"message": "Waiting for the owner's approval"})
}

func taskIDParam(r *http.Request) (uuid.UUID, error) {
	id, err := uuid.Parse(r.PathValue("task_id"))
	if err != nil {
		return uuid.Nil, errors.Join(domain.ErrValidation, errors.New("invalid task_id format"))
	}
	return id, nil
}

// bindHostClaim validates the echoed claim before hooks and carries it into the
// repository so the final UPDATE checks it again under the row lock.
func (h *HostHandler) bindHostClaim(r *http.Request, host *domain.Host, id uuid.UUID) (*http.Request, *domain.Task, error) {
	task, err := h.svc.LeasedTask(r.Context(), host, id)
	if err != nil {
		return r, nil, err
	}
	if !matchesHostGeneration(r, task) {
		return r, nil, domain.ErrLeaseExpired
	}
	return r.WithContext(domain.WithTaskClaim(r.Context(), id, task.ClaimGeneration)), task, nil
}

func matchesHostGeneration(r *http.Request, task *domain.Task) bool {
	raw := r.Header.Get(domain.ClaimGenerationHeader)
	if raw == "" {
		return task.ClaimGeneration == 0 || (task.ClaimGeneration == 1 && task.LegacyHostReadOnly())
	}
	generation, err := strconv.ParseInt(raw, 10, 64)
	return err == nil && generation >= 0 && generation == task.ClaimGeneration
}

// TaskHeartbeat renews the lease on a task this host is running.
func (h *HostHandler) TaskHeartbeat(w http.ResponseWriter, r *http.Request) {
	host := middleware.GetHost(r.Context())
	id, err := taskIDParam(r)
	if err != nil {
		httputil.ErrorJSON(w, err)
		return
	}
	r, _, err = h.bindHostClaim(r, host, id)
	if err != nil {
		httputil.ErrorJSON(w, err)
		return
	}
	// A task heartbeat is also host presence.
	if err := h.svc.Heartbeat(r.Context(), host, host.Advertised, host.Version); err != nil {
		httputil.ErrorJSON(w, err)
		return
	}
	if err := h.engine.Heartbeat(r.Context(), id, host.WorkerID(), h.svc.LeaseDuration()); err != nil {
		httputil.ErrorJSON(w, err)
		return
	}
	httputil.JSON(w, http.StatusOK, map[string]string{"message": "Lease renewed successfully"})
}

// CompleteTask records a finished task. Only the host that holds the lease can complete it.
func (h *HostHandler) CompleteTask(w http.ResponseWriter, r *http.Request) {
	host := middleware.GetHost(r.Context())
	id, err := taskIDParam(r)
	if err != nil {
		httputil.ErrorJSON(w, err)
		return
	}
	var req CompleteTaskRequest
	_ = json.NewDecoder(r.Body).Decode(&req)
	if req.Output == nil {
		req.Output = json.RawMessage("{}")
	}
	r, task, err := h.bindHostClaim(r, host, id)
	if err != nil {
		// The device can lose the successful HTTP reply after the result commits.
		// Acknowledge the same intent without executing completion hooks a second time.
		if errors.Is(err, domain.ErrNotFound) {
			prior, readErr := h.engine.GetTask(r.Context(), id)
			if readErr == nil && prior != nil && prior.UserID == host.UserID && prior.Status == domain.TaskStatusCompleted &&
				prior.Outcome != nil && *prior.Outcome == "verified" && matchesHostGeneration(r, prior) {
				intent := domain.PhoneLaunchOf(prior)
				if intent != nil && intent.VerifiedOutput(prior, host.WorkerID(), req.Output) != nil && intent.VerifiedOutput(prior, host.WorkerID(), prior.OutputPayload) != nil {
					httputil.JSON(w, http.StatusOK, map[string]string{"message": "Launch receipt already recorded"})
					return
				}
			}
		}
		httputil.ErrorJSON(w, err)
		return
	}
	ah := h.svc.BeginFinish(r.Context(), host, id)
	// A finished application draft waits on the owner's Approvals page instead of completing.
	held, err := h.engine.HoldApplicationDraft(r.Context(), task, req.Output)
	if err != nil {
		httputil.ErrorJSON(w, err)
		return
	}
	if held {
		h.svc.EndFinish(r.Context(), host, ah, "AWAITING_APPROVAL", "")
		httputil.JSON(w, http.StatusOK, map[string]string{"message": "Draft is waiting for the owner's approval"})
		return
	}
	if err := h.engine.CompleteTask(r.Context(), id, host.WorkerID(), req.Output); err != nil {
		httputil.ErrorJSON(w, err)
		return
	}
	h.svc.EndFinish(r.Context(), host, ah, "COMPLETED", "")
	httputil.JSON(w, http.StatusOK, map[string]string{"message": "Task completed successfully"})
}

// FailTask records a failed task. Only the host that holds the lease can fail it.
func (h *HostHandler) FailTask(w http.ResponseWriter, r *http.Request) {
	host := middleware.GetHost(r.Context())
	id, err := taskIDParam(r)
	if err != nil {
		httputil.ErrorJSON(w, err)
		return
	}
	r, _, err = h.bindHostClaim(r, host, id)
	if err != nil {
		httputil.ErrorJSON(w, err)
		return
	}
	var req FailTaskRequest
	if err := decodeBody(r, &req); err != nil {
		httputil.ErrorJSON(w, err)
		return
	}
	if req.Reason == "" {
		req.Reason = "Host reported execution failure"
	}
	ah := h.svc.BeginFinish(r.Context(), host, id)
	if err := h.engine.FailTask(r.Context(), id, host.WorkerID(), req.Reason, req.Retryable); err != nil {
		httputil.ErrorJSON(w, err)
		return
	}
	h.svc.EndFinish(r.Context(), host, ah, "FAILED", req.Reason)
	httputil.JSON(w, http.StatusOK, map[string]string{"message": "Task failure recorded successfully"})
}
