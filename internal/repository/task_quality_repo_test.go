package repository

import (
	"context"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"

	"github.com/griffin/core/internal/domain"
)

func TestTaskQualityRepo_Validation(t *testing.T) {
	repo := NewPostgresTaskQualityRepository(nil)
	ctx := context.Background()

	// nil
	assert.Error(t, repo.Record(ctx, nil))

	// missing task_id
	assert.ErrorIs(t, repo.Record(ctx, &domain.TaskQuality{
		UserID:  uuid.New(),
		Verdict: domain.QualityVerdictPassed,
	}), domain.ErrValidation)

	// missing user_id
	assert.ErrorIs(t, repo.Record(ctx, &domain.TaskQuality{
		TaskID:  uuid.New(),
		Verdict: domain.QualityVerdictPassed,
	}), domain.ErrValidation)

	// invalid verdict
	assert.ErrorIs(t, repo.Record(ctx, &domain.TaskQuality{
		TaskID:  uuid.New(),
		UserID:  uuid.New(),
		Verdict: "INVALID_VERDICT",
	}), domain.ErrValidation)
}
