package repository

import (
	"context"
	"encoding/json"
	"os"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/griffin/core/internal/domain"
)

func TestRoadblockRepo_Validation(t *testing.T) {
	repo := NewPostgresRoadblockRepository(nil)
	ctx := context.Background()

	// nil
	assert.Error(t, repo.Open(ctx, nil))

	// missing user_id
	assert.ErrorIs(t, repo.Open(ctx, &domain.Roadblock{
		TaskID:   uuid.New(),
		Question: "What should we do?",
		Options:  []string{"A", "B"},
	}), domain.ErrValidation)

	// missing task_id
	assert.ErrorIs(t, repo.Open(ctx, &domain.Roadblock{
		UserID:   uuid.New(),
		Question: "What should we do?",
		Options:  []string{"A", "B"},
	}), domain.ErrValidation)

	// question too short
	assert.ErrorIs(t, repo.Open(ctx, &domain.Roadblock{
		UserID:   uuid.New(),
		TaskID:   uuid.New(),
		Question: "hi",
		Options:  []string{"A", "B"},
	}), domain.ErrRoadblockValidation)

	// no options and custom input disallowed
	assert.ErrorIs(t, repo.Open(ctx, &domain.Roadblock{
		UserID:            uuid.New(),
		TaskID:            uuid.New(),
		Question:          "What should we do?",
		Options:           nil,
		AllowsCustomInput: false,
	}), domain.ErrRoadblockValidation)

	// respond with empty answer
	_, err := repo.Respond(ctx, uuid.New(), uuid.New(), "   ", "web")
	assert.ErrorIs(t, err, domain.ErrInvalidAnswer)

	// respond with invalid via
	_, err = repo.Respond(ctx, uuid.New(), uuid.New(), "answer", "carrier_pigeon")
	assert.ErrorIs(t, err, domain.ErrValidation)
}

func TestRoadblockRepo_DBIntegration(t *testing.T) {
	dbURL := os.Getenv("GRIFFIN_TEST_DB_URL")
	if dbURL == "" {
		t.Skip("skipping db integration test: GRIFFIN_TEST_DB_URL not set")
	}

	ctx := context.Background()
	pool, err := pgxpool.New(ctx, dbURL)
	require.NoError(t, err)
	defer pool.Close()

	repo := NewPostgresRoadblockRepository(pool)

	// Create test user and task
	userID := uuid.New()
	email := "roadblock-" + userID.String()[:8] + "@example.com"
	_, err = pool.Exec(ctx, `INSERT INTO auth.users (id, email) VALUES ($1, $2) ON CONFLICT (id) DO NOTHING`, userID, email)
	require.NoError(t, err)
	_, err = pool.Exec(ctx, `
		INSERT INTO profiles (id, email, full_name, created_at, updated_at)
		VALUES ($1, $2, 'Roadblock Tester', NOW(), NOW())
		ON CONFLICT (id) DO NOTHING`,
		userID, email,
	)
	require.NoError(t, err)

	taskID := uuid.New()
	_, err = pool.Exec(ctx, `
		INSERT INTO tasks (id, user_id, title, goal, manager_domain, status, priority, input_payload, created_at, updated_at)
		VALUES ($1, $2, 'Test Task for Roadblock', 'Do something', 'engineering', 'RUNNING', 'HIGH_P1', '{}'::jsonb, NOW(), NOW())`,
		taskID, userID,
	)
	require.NoError(t, err)

	defOpt := "Option A"
	rb := &domain.Roadblock{
		UserID:            userID,
		TaskID:            taskID,
		Question:          "Which design approach do you prefer?",
		Options:           []string{"Option A", "Option B"},
		AllowsCustomInput: true,
		DefaultOption:     &defOpt,
	}

	// 1. Open roadblock
	err = repo.Open(ctx, rb)
	require.NoError(t, err)
	assert.NotEqual(t, uuid.Nil, rb.ID)
	assert.Equal(t, domain.RoadblockStatusOpen, rb.Status)

	// Verify task transitioned to BLOCKED_AWAITING_INPUT
	var taskStatus string
	err = pool.QueryRow(ctx, `SELECT status FROM tasks WHERE id = $1`, taskID).Scan(&taskStatus)
	require.NoError(t, err)
	assert.Equal(t, "BLOCKED_AWAITING_INPUT", taskStatus)

	// Verify notification written
	var notifCount int
	err = pool.QueryRow(ctx, `SELECT COUNT(*) FROM notifications WHERE entity_id = $1 AND kind = 'roadblock'`, rb.ID).Scan(&notifCount)
	require.NoError(t, err)
	assert.Equal(t, 1, notifCount)

	// 2. Get and ListOpen
	fetched, err := repo.Get(ctx, rb.ID)
	require.NoError(t, err)
	assert.Equal(t, rb.Question, fetched.Question)
	assert.Equal(t, []string{"Option A", "Option B"}, fetched.Options)

	openForTask, err := repo.GetOpenForTask(ctx, taskID)
	require.NoError(t, err)
	assert.Equal(t, rb.ID, openForTask.ID)

	list, err := repo.ListOpen(ctx, userID)
	require.NoError(t, err)
	assert.NotEmpty(t, list)
	assert.Equal(t, rb.ID, list[0].ID)

	// 3. Respond
	answered, err := repo.Respond(ctx, userID, rb.ID, "Option A", "web")
	require.NoError(t, err)
	assert.Equal(t, domain.RoadblockStatusAnswered, answered.Status)
	assert.Equal(t, "Option A", *answered.Response)
	assert.Equal(t, "web", *answered.RespondedVia)
	assert.NotNil(t, answered.RespondedAt)

	// Task should be requeued to QUEUED with roadblock_answers in payload
	var updatedStatus string
	var payloadBytes []byte
	err = pool.QueryRow(ctx, `SELECT status, input_payload FROM tasks WHERE id = $1`, taskID).Scan(&updatedStatus, &payloadBytes)
	require.NoError(t, err)
	assert.Equal(t, "QUEUED", updatedStatus)

	var payloadMap map[string]any
	require.NoError(t, json.Unmarshal(payloadBytes, &payloadMap))
	answers, ok := payloadMap["roadblock_answers"].([]any)
	require.True(t, ok)
	require.Len(t, answers, 1)

	// Responding again fails because it's not open
	_, err = repo.Respond(ctx, userID, rb.ID, "Option B", "web")
	assert.ErrorIs(t, err, domain.ErrRoadblockNotOpen)
}

func TestRoadblockRepo_Expiry(t *testing.T) {
	dbURL := os.Getenv("GRIFFIN_TEST_DB_URL")
	if dbURL == "" {
		t.Skip("skipping db integration test: GRIFFIN_TEST_DB_URL not set")
	}

	ctx := context.Background()
	pool, err := pgxpool.New(ctx, dbURL)
	require.NoError(t, err)
	defer pool.Close()

	repo := NewPostgresRoadblockRepository(pool)

	userID := uuid.New()
	email := "expiry-" + userID.String()[:8] + "@example.com"
	_, err = pool.Exec(ctx, `INSERT INTO auth.users (id, email) VALUES ($1, $2) ON CONFLICT (id) DO NOTHING`, userID, email)
	require.NoError(t, err)
	_, err = pool.Exec(ctx, `
		INSERT INTO profiles (id, email, full_name, created_at, updated_at)
		VALUES ($1, $2, 'Expiry Tester', NOW(), NOW())
		ON CONFLICT (id) DO NOTHING`,
		userID, email,
	)
	require.NoError(t, err)

	// Case 1: Expired with default option -> auto-answers
	taskID1 := uuid.New()
	_, err = pool.Exec(ctx, `
		INSERT INTO tasks (id, user_id, title, goal, manager_domain, status, priority, input_payload, created_at, updated_at)
		VALUES ($1, $2, 'Task with default option', 'Goal', 'engineering', 'RUNNING', 'HIGH_P1', '{}'::jsonb, NOW(), NOW())`,
		taskID1, userID,
	)
	require.NoError(t, err)

	defOpt := "Auto Choose This"
	rb1 := &domain.Roadblock{
		UserID:            userID,
		TaskID:            taskID1,
		Question:          "Auto-answer test?",
		Options:           []string{"Auto Choose This", "Other"},
		AllowsCustomInput: false,
		DefaultOption:     &defOpt,
		ExpiresAt:         time.Now().UTC().Add(-1 * time.Hour), // already expired
	}
	require.NoError(t, repo.Open(ctx, rb1))

	// Case 2: Expired without default option -> fails task
	taskID2 := uuid.New()
	_, err = pool.Exec(ctx, `
		INSERT INTO tasks (id, user_id, title, goal, manager_domain, status, priority, input_payload, created_at, updated_at)
		VALUES ($1, $2, 'Task without default option', 'Goal', 'engineering', 'RUNNING', 'HIGH_P1', '{}'::jsonb, NOW(), NOW())`,
		taskID2, userID,
	)
	require.NoError(t, err)

	rb2 := &domain.Roadblock{
		UserID:            userID,
		TaskID:            taskID2,
		Question:          "No-default test?",
		Options:           []string{"X", "Y"},
		AllowsCustomInput: false,
		ExpiresAt:         time.Now().UTC().Add(-1 * time.Hour), // already expired
	}
	require.NoError(t, repo.Open(ctx, rb2))

	// Run ExpireDue
	n, err := repo.ExpireDue(ctx, time.Now().UTC())
	require.NoError(t, err)
	assert.GreaterOrEqual(t, n, 2)

	// Verify task 1 is QUEUED with default answer
	var status1 string
	err = pool.QueryRow(ctx, `SELECT status FROM tasks WHERE id = $1`, taskID1).Scan(&status1)
	require.NoError(t, err)
	assert.Equal(t, "QUEUED", status1)

	// Verify task 2 is FAILED
	var status2 string
	err = pool.QueryRow(ctx, `SELECT status FROM tasks WHERE id = $1`, taskID2).Scan(&status2)
	require.NoError(t, err)
	assert.Equal(t, "FAILED", status2)
}
