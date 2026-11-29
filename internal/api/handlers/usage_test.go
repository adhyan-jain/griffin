package handlers

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/griffin/core/internal/api/middleware"
	"github.com/griffin/core/internal/domain"
)

type fakeUsageRepo struct {
	gotDays int
}

func (f *fakeUsageRepo) Record(context.Context, *domain.TaskUsage) error { return nil }
func (f *fakeUsageRepo) Summarize(_ context.Context, _ uuid.UUID, days int) (*domain.UsageReport, error) {
	f.gotDays = days
	vram := 4500
	energy := 120.5
	flops := 1.6e12
	return &domain.UsageReport{
		Days: days,
		ByEngine: []domain.EngineUsage{
			{
				Engine:       "ollama",
				Turns:        3,
				InputTokens:  300,
				OutputTokens: 120,
				DurationMS:   2400,
				VRAMPeakMB:   &vram,
				EnergyJ:      &energy,
				FLOPsEst:     &flops,
				CostUSD:      0,
			},
		},
		Totals: domain.EngineUsage{
			Engine:       "total",
			Turns:        3,
			InputTokens:  300,
			OutputTokens: 120,
			DurationMS:   2400,
			VRAMPeakMB:   &vram,
			EnergyJ:      &energy,
			FLOPsEst:     &flops,
			CostUSD:      0,
		},
	}, nil
}

func TestUsageHandler_GetUsage(t *testing.T) {
	repo := &fakeUsageRepo{}
	h := NewUsageHandler(repo)
	userID := uuid.New()

	req := httptest.NewRequest(http.MethodGet, "/api/v1/usage?days=7", nil)
	req = req.WithContext(context.WithValue(req.Context(), middleware.UserIDKey, userID))
	rec := httptest.NewRecorder()
	h.GetUsage(rec, req)

	require.Equal(t, http.StatusOK, rec.Code)
	assert.Equal(t, 7, repo.gotDays)

	var env struct {
		Success bool               `json:"success"`
		Data    domain.UsageReport `json:"data"`
	}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &env))
	require.True(t, env.Success)
	require.Len(t, env.Data.ByEngine, 1)
	assert.Equal(t, "ollama", env.Data.ByEngine[0].Engine)
	assert.Equal(t, 0.0, env.Data.Totals.CostUSD)
}
