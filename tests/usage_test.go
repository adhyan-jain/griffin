package tests

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/griffin/core/internal/api/handlers"
	"github.com/griffin/core/internal/api/middleware"
	"github.com/griffin/core/internal/domain"
	"github.com/griffin/core/internal/repository"
)

func TestTaskUsage_RecordSummarizeAndRLSIsolation(t *testing.T) {
	env := SetupTestEnv(t)
	defer env.Teardown()
	ctx := context.Background()

	userA := CreateTestUser(t, env.DB, "userA_usage@example.com")
	_ = CreateTestUser(t, env.DB, "userB_usage@example.com")

	repo := repository.NewPostgresUsageRepository(env.DB.Pool)
	vram := 4900
	energy := 95.0
	flops := 1.2e12
	require.NoError(t, repo.Record(ctx, &domain.TaskUsage{
		UserID:       userA,
		Engine:       "ollama",
		Model:        "qwen3:8b",
		InputTokens:  100,
		OutputTokens: 50,
		DurationMS:   1200,
		VRAMPeakMB:   &vram,
		EnergyJ:      &energy,
		FLOPsEst:     &flops,
		CostUSD:      0,
	}))

	h := handlers.NewUsageHandler(repo)
	req := httptest.NewRequest(http.MethodGet, "/api/v1/usage?days=1", nil)
	req = req.WithContext(context.WithValue(req.Context(), middleware.UserIDKey, userA))
	rec := httptest.NewRecorder()
	h.GetUsage(rec, req)
	require.Equal(t, http.StatusOK, rec.Code)

	var resp struct {
		Success bool               `json:"success"`
		Data    domain.UsageReport `json:"data"`
	}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &resp))
	require.True(t, resp.Success)
	require.Len(t, resp.Data.ByEngine, 1)
	assert.Equal(t, "ollama", resp.Data.ByEngine[0].Engine)
	assert.Equal(t, 0.0, resp.Data.Totals.CostUSD)

	// RLS isolation under griffin_app
	rls := setupRLS(t, 2, "")
	rlsA, rlsB, _, _ := seedTwoUsers(t, rls)
	txA, err := rls.UserTx.Begin(ctx, rlsA)
	require.NoError(t, err)
	require.NoError(t, repository.NewPostgresUsageRepository(txA).Record(ctx, &domain.TaskUsage{
		UserID: rlsA, Engine: "gemini_api", Model: "gemini-2.5-flash", InputTokens: 20, OutputTokens: 10, DurationMS: 300, CostUSD: 0,
	}))
	require.NoError(t, txA.Commit(ctx))

	txB, err := rls.UserTx.Begin(ctx, rlsB)
	require.NoError(t, err)
	defer txB.Rollback(ctx)
	repB, err := repository.NewPostgresUsageRepository(txB).Summarize(ctx, rlsB, 1)
	require.NoError(t, err)
	assert.Empty(t, repB.ByEngine)
}
