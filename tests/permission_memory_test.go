package tests

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/griffin/core/internal/domain"
	"github.com/griffin/core/internal/policy"
	"github.com/griffin/core/internal/repository"
	"github.com/griffin/core/internal/service"
)

func TestPermissionMemory_PostgresRepository(t *testing.T) {
	env := SetupTestEnv(t)
	defer env.Teardown()

	repo := repository.NewPostgresPermissionMemoryRepository(env.DB.Pool)
	userID := CreateTestUser(t, env.DB, "perm_user@example.com")
	ctx := context.Background()
	now := time.Now().UTC()

	key := "send|||gmail|domain:acme.com"

	// 1. Record 1 unedited approval
	row, err := repo.Record(ctx, userID, key, policy.Send, policy.DecisionApproved, now)
	require.NoError(t, err)
	assert.Equal(t, userID, row.UserID)
	assert.Equal(t, key, row.Key)
	assert.Equal(t, 1, row.TimesApproved)
	assert.Equal(t, 1, row.ConsecutiveUnedited)
	assert.Equal(t, "none", row.SuggestionState)

	// 2. Record 4 more unedited approvals
	for i := 0; i < 4; i++ {
		row, err = repo.Record(ctx, userID, key, policy.Send, policy.DecisionApproved, now)
		require.NoError(t, err)
	}
	assert.Equal(t, 5, row.TimesApproved)
	assert.Equal(t, 5, row.ConsecutiveUnedited)

	// 3. SetState to suggested
	err = repo.SetState(ctx, userID, key, "suggested", nil, nil)
	require.NoError(t, err)

	// 4. ListSuggested
	suggested, err := repo.ListSuggested(ctx, userID)
	require.NoError(t, err)
	require.Len(t, suggested, 1)
	assert.Equal(t, key, suggested[0].Key)
	assert.Equal(t, "suggested", suggested[0].SuggestionState)

	// 5. SetState to dismissed with snooze
	until := now.Add(14 * 24 * time.Hour)
	err = repo.SetState(ctx, userID, key, "dismissed", nil, &until)
	require.NoError(t, err)

	suggested, err = repo.ListSuggested(ctx, userID)
	require.NoError(t, err)
	assert.Empty(t, suggested)

	// 6. Record edit resets streak
	row, err = repo.Record(ctx, userID, key, policy.Send, policy.DecisionApprovedEdited, now)
	require.NoError(t, err)
	assert.Equal(t, 6, row.TimesApproved)
	assert.Equal(t, 1, row.TimesEdited)
	assert.Equal(t, 0, row.ConsecutiveUnedited)

	// 7. Record denial resets streak and sets last_denied_at
	row, err = repo.Record(ctx, userID, key, policy.Send, policy.DecisionDenied, now)
	require.NoError(t, err)
	assert.Equal(t, 1, row.TimesDenied)
	assert.Equal(t, 0, row.ConsecutiveUnedited)
	require.NotNil(t, row.LastDeniedAt)
}

func TestPermissionMemory_API_SuggestionsFlow(t *testing.T) {
	e := setupHostEnv(t)
	ctx := context.Background()

	policyRepo := repository.NewPostgresPolicyRepository(e.DB.Pool)
	policySvc := service.NewPolicyService(policyRepo)
	permMemRepo := repository.NewPostgresPermissionMemoryRepository(e.DB.Pool)
	permMem := &policy.Memory{
		Store:  permMemRepo,
		Policy: &service.PolicyMemoryAdapter{Service: policySvc},
	}
	e.Engine.SetPermissionMemory(permMem)

	// 1. Create a task and approval for send email
	task, err := e.Engine.CreateTask(ctx, &domain.Task{
		ID:            uuid.New(),
		UserID:        e.userID,
		Title:         "Outreach to Acme",
		Goal:          "Reach out to Acme",
		ManagerDomain: "JJ",
		Status:        domain.TaskStatusRunning,
	}, nil)
	require.NoError(t, err)

	payload, _ := json.Marshal(map[string]any{
		"app":       "gmail",
		"recipient": "alice@acme.com",
		"subject":   "Hello",
		"body":      "Testing",
	})

	// 2. Record 5 unedited approvals through RespondApproval
	for i := 0; i < 5; i++ {
		ap := &domain.Approval{
			ID:            uuid.New(),
			UserID:        e.userID,
			TaskID:        task.ID,
			ActionType:    "email_send",
			RiskLevel:     domain.ApprovalRiskMedium,
			Summary:       "Send email to alice@acme.com",
			ActionPayload: payload,
			Status:        domain.ApprovalStatusPending,
		}
		err = e.ApprovalRepo.CreateApproval(ctx, ap)
		require.NoError(t, err)

		_, err = e.Engine.RespondApproval(ctx, ap.ID, e.userID, true, "approved unedited")
		require.NoError(t, err)
	}

	// 3. GET /api/v1/permissions/suggestions
	code, out := e.do(t, "GET", "/api/v1/permissions/suggestions", e.auth, nil)
	assert.Equal(t, http.StatusOK, code)
	items, ok := out["data"].([]any)
	if !ok {
		raw, _ := json.Marshal(out)
		var arr []any
		if json.Unmarshal(raw, &arr) == nil {
			items = arr
		}
	}
	require.NotEmpty(t, items, "should have 1 suggestion after 5 unedited approvals")

	key := "send|||gmail|domain:acme.com"

	// 4. POST /api/v1/permissions/suggestions/dismiss (snooze)
	code, _ = e.do(t, "POST", "/api/v1/permissions/suggestions/dismiss", e.auth, map[string]any{
		"key":       key,
		"permanent": false,
	})
	assert.Equal(t, http.StatusOK, code)

	// List should now be empty
	code, out = e.do(t, "GET", "/api/v1/permissions/suggestions", e.auth, nil)
	assert.Equal(t, http.StatusOK, code)
	items, _ = out["data"].([]any)
	assert.Empty(t, items)

	// 5. Accept suggestion
	code, acceptOut := e.do(t, "POST", "/api/v1/permissions/suggestions/accept", e.auth, map[string]any{
		"key": key,
	})
	assert.Equal(t, http.StatusOK, code, "accept should succeed: %v", acceptOut)

	// 6. Verify policy now contains the accepted auto rule
	code, polOut := e.do(t, "GET", "/api/v1/permissions", e.auth, nil)
	assert.Equal(t, http.StatusOK, code)
	p, _ := policyOf(polOut)
	rules, _ := p["rules"].([]any)
	foundAutoRule := false
	for _, r := range rules {
		rm, _ := r.(map[string]any)
		if rm["mode"] == "auto" && rm["contact"] == "domain:acme.com" {
			foundAutoRule = true
			break
		}
	}
	assert.True(t, foundAutoRule, "policy must contain accepted auto rule for domain:acme.com")
}
