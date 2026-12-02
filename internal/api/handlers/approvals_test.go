package handlers

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/google/uuid"
	"github.com/griffin/core/internal/api/middleware"
	"github.com/griffin/core/internal/domain"
	"github.com/griffin/core/internal/provider/gemini"
	"github.com/griffin/core/internal/repository"
	"github.com/griffin/core/internal/service"
)

type fakeApprovalRepo struct {
	approvals map[uuid.UUID]*domain.Approval
}

func (f *fakeApprovalRepo) GetApprovalByID(_ context.Context, id uuid.UUID) (*domain.Approval, error) {
	if a, ok := f.approvals[id]; ok {
		return a, nil
	}
	return nil, domain.ErrNotFound
}

func (f *fakeApprovalRepo) ListApprovals(_ context.Context, _ uuid.UUID, _ *domain.ApprovalStatus) ([]*domain.Approval, error) {
	var list []*domain.Approval
	for _, a := range f.approvals {
		list = append(list, a)
	}
	return list, nil
}

func (f *fakeApprovalRepo) RespondToApproval(_ context.Context, id, userID uuid.UUID, approved bool, reason string) (*domain.Approval, error) {
	a, ok := f.approvals[id]
	if !ok {
		return nil, domain.ErrNotFound
	}
	if approved {
		a.Status = domain.ApprovalStatusApproved
	} else {
		a.Status = domain.ApprovalStatusRejected
	}
	a.DecisionReason = &reason
	return a, nil
}

func (f *fakeApprovalRepo) EditPendingApproval(_ context.Context, id, _ uuid.UUID, text string) (*domain.Approval, error) {
	a, ok := f.approvals[id]
	if !ok {
		return nil, domain.ErrNotFound
	}
	a.ActionPayload = json.RawMessage(`{"text":"` + text + `"}`)
	return a, nil
}

func (f *fakeApprovalRepo) UpdateApprovalPayload(_ context.Context, id, _ uuid.UUID, newPayload json.RawMessage, newSummary string) (*domain.Approval, error) {
	a, ok := f.approvals[id]
	if !ok {
		return nil, domain.ErrNotFound
	}
	a.ActionPayload = newPayload
	if newSummary != "" {
		a.Summary = newSummary
	}
	return a, nil
}

func (f *fakeApprovalRepo) CreateApproval(_ context.Context, app *domain.Approval) error {
	if f.approvals == nil {
		f.approvals = make(map[uuid.UUID]*domain.Approval)
	}
	f.approvals[app.ID] = app
	return nil
}

type fakeTaskRepoForApprovals struct {
	repository.TaskRepository
}

func (f *fakeTaskRepoForApprovals) RecordEvent(context.Context, *domain.TaskEvent) error {
	return nil
}

type mockBrain struct {
	revised string
}

func (m *mockBrain) Enabled() bool { return true }
func (m *mockBrain) Chat(_ context.Context, _ string, _ []gemini.Turn) (string, error) {
	return m.revised, nil
}

func TestReviseApproval_WithBrain(t *testing.T) {
	userID := uuid.New()
	appID := uuid.New()
	taskID := uuid.New()

	initialPayload, _ := json.Marshal(map[string]any{
		"company":    "Sarvam AI",
		"role":       "Applied AI Intern",
		"cover_note": "Original cover pitch detailing research experience.",
	})

	repo := &fakeApprovalRepo{
		approvals: map[uuid.UUID]*domain.Approval{
			appID: {
				ID:            appID,
				UserID:        userID,
				TaskID:        taskID,
				ActionType:    "JOB_APPLY",
				RiskLevel:     domain.ApprovalRiskHigh,
				Summary:       "Submit application to Sarvam AI",
				Status:        domain.ApprovalStatusPending,
				ActionPayload: initialPayload,
			},
		},
	}

	engine := service.NewTaskEngine(&fakeTaskRepoForApprovals{}, repo, nil)
	brain := &mockBrain{revised: "Punchier pitch focusing directly on SGLang docs and bitemporal graphs."}
	handler := NewApprovalHandler(engine, repo, nil).WithBrain(brain)

	body, _ := json.Marshal(map[string]string{
		"instruction": "make it punchier and emphasize SGLang docs",
	})
	req := httptest.NewRequest(http.MethodPost, "/api/v1/approvals/"+appID.String()+"/chat", bytes.NewReader(body))
	req.SetPathValue("id", appID.String())
	ctx := context.WithValue(req.Context(), middleware.UserIDKey, userID)
	req = req.WithContext(ctx)

	rec := httptest.NewRecorder()
	handler.ReviseApproval(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 OK, got %d: %s", rec.Code, rec.Body.String())
	}
	t.Logf("Response body: %s", rec.Body.String())

	var resp struct {
		Success bool            `json:"success"`
		Data    domain.Approval `json:"data"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("unmarshal error: %v", err)
	}

	var payload map[string]any
	_ = json.Unmarshal(resp.Data.ActionPayload, &payload)
	if payload["cover_note"] != brain.revised {
		t.Errorf("expected cover_note %q, got %q", brain.revised, payload["cover_note"])
	}
}

func TestReviseApproval_ForeignUserBlocked(t *testing.T) {
	appID := uuid.New()
	ownerID := uuid.New()
	foreignUserID := uuid.New()
	taskID := uuid.New()

	repo := &fakeApprovalRepo{
		approvals: map[uuid.UUID]*domain.Approval{
			appID: {
				ID:            appID,
				UserID:        ownerID,
				TaskID:        taskID,
				ActionType:    "JOB_APPLY",
				Summary:       "Submit application",
				ActionPayload: json.RawMessage(`{"cover_note":"Original note"}`),
				Status:        domain.ApprovalStatusPending,
			},
		},
	}
	engine := service.NewTaskEngine(&fakeTaskRepoForApprovals{}, repo, nil)
	handler := NewApprovalHandler(engine, repo, nil).WithBrain(&mockBrain{revised: "hacked"})

	body, _ := json.Marshal(map[string]string{"instruction": "hack it"})
	req := httptest.NewRequest(http.MethodPost, "/api/v1/approvals/"+appID.String()+"/chat", bytes.NewReader(body))
	req.SetPathValue("id", appID.String())
	req = req.WithContext(context.WithValue(req.Context(), middleware.UserIDKey, foreignUserID))

	rec := httptest.NewRecorder()
	handler.ReviseApproval(rec, req)

	if rec.Code != http.StatusNotFound {
		t.Fatalf("expected 404 Not Found for foreign user, got %d: %s", rec.Code, rec.Body.String())
	}
}

func TestReviseApproval_BrainUnavailableReturnsError(t *testing.T) {
	appID := uuid.New()
	userID := uuid.New()
	taskID := uuid.New()

	repo := &fakeApprovalRepo{
		approvals: map[uuid.UUID]*domain.Approval{
			appID: {
				ID:            appID,
				UserID:        userID,
				TaskID:        taskID,
				ActionType:    "JOB_APPLY",
				Summary:       "Submit application",
				ActionPayload: json.RawMessage(`{"cover_note":"Original note"}`),
				Status:        domain.ApprovalStatusPending,
			},
		},
	}
	engine := service.NewTaskEngine(&fakeTaskRepoForApprovals{}, repo, nil)
	// No brain configured
	handler := NewApprovalHandler(engine, repo, nil)

	body, _ := json.Marshal(map[string]string{"instruction": "make it better"})
	req := httptest.NewRequest(http.MethodPost, "/api/v1/approvals/"+appID.String()+"/chat", bytes.NewReader(body))
	req.SetPathValue("id", appID.String())
	req = req.WithContext(context.WithValue(req.Context(), middleware.UserIDKey, userID))

	rec := httptest.NewRecorder()
	handler.ReviseApproval(rec, req)

	if rec.Code == http.StatusOK {
		t.Fatalf("expected error when brain is unavailable, got 200: %s", rec.Body.String())
	}
	// Verify draft was not mutated or faked
	assert := repo.approvals[appID]
	if string(assert.ActionPayload) != `{"cover_note":"Original note"}` {
		t.Fatalf("payload should remain untouched when brain is unavailable, got: %s", string(assert.ActionPayload))
	}
}

func TestBatchReviseApprovals(t *testing.T) {
	userID := uuid.New()
	app1 := uuid.New()
	app2 := uuid.New()
	foreignApp := uuid.New()

	repo := &fakeApprovalRepo{
		approvals: map[uuid.UUID]*domain.Approval{
			app1: {
				ID:            app1,
				UserID:        userID,
				TaskID:        uuid.New(),
				ActionType:    domain.AlumniOutreachApprovalAction,
				Summary:       "Outreach draft for Alice",
				ActionPayload: json.RawMessage(`{"draft":"Hi Alice, old draft"}`),
				Status:        domain.ApprovalStatusPending,
			},
			app2: {
				ID:            app2,
				UserID:        userID,
				TaskID:        uuid.New(),
				ActionType:    domain.AlumniOutreachApprovalAction,
				Summary:       "Outreach draft for Bob",
				ActionPayload: json.RawMessage(`{"draft":"Hi Bob, old draft"}`),
				Status:        domain.ApprovalStatusPending,
			},
			foreignApp: {
				ID:            foreignApp,
				UserID:        uuid.New(),
				TaskID:        uuid.New(),
				ActionType:    domain.AlumniOutreachApprovalAction,
				Summary:       "Outreach draft for Eve",
				ActionPayload: json.RawMessage(`{"draft":"Hi Eve, old draft"}`),
				Status:        domain.ApprovalStatusPending,
			},
		},
	}

	engine := service.NewTaskEngine(&fakeTaskRepoForApprovals{}, repo, nil)
	brain := &mockBrain{revised: "Updated draft with EchoTales details."}
	handler := NewApprovalHandler(engine, repo, nil).WithBrain(brain)

	body, _ := json.Marshal(map[string]any{
		"ids":         []uuid.UUID{app1, app2, foreignApp},
		"instruction": "add echotales details",
	})
	req := httptest.NewRequest(http.MethodPost, "/api/v1/approvals/batch-revise", bytes.NewReader(body))
	req = req.WithContext(context.WithValue(req.Context(), middleware.UserIDKey, userID))

	rec := httptest.NewRecorder()
	handler.BatchReviseApprovals(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 OK, got %d: %s", rec.Code, rec.Body.String())
	}

	var resp struct {
		Success bool                        `json:"success"`
		Data    BatchReviseApprovalResponse `json:"data"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if resp.Data.Revised != 2 || resp.Data.Failed != 1 || resp.Data.Total != 3 {
		t.Fatalf("unexpected counts: %+v", resp.Data)
	}
	var p1, p2 map[string]any
	_ = json.Unmarshal(repo.approvals[app1].ActionPayload, &p1)
	_ = json.Unmarshal(repo.approvals[app2].ActionPayload, &p2)
	if p1["draft"] != brain.revised || p2["draft"] != brain.revised {
		t.Fatalf("expected both owned drafts to be revised, got p1=%v p2=%v", p1, p2)
	}
	if string(repo.approvals[foreignApp].ActionPayload) != `{"draft":"Hi Eve, old draft"}` {
		t.Fatalf("foreign approval should not be modified")
	}
}
