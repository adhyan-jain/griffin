package tests

import (
	"context"
	"encoding/json"
	"github.com/griffin/core/internal/domain"
	"github.com/stretchr/testify/require"
	"testing"
	"time"
)

func TestCompletionPersistsOneRecurringSuccessor(t *testing.T) {
	env := SetupTestEnv(t)
	defer env.Teardown()
	ctx := context.Background()
	owner := CreateTestUser(t, env.DB, "cadence_atomic@example.com")
	task, err := env.Engine.CreateTask(ctx, &domain.Task{UserID: owner, Title: "Recurring check", Goal: "check", InputPayload: json.RawMessage(`{"cadence":"every 2 hours"}`)}, nil)
	require.NoError(t, err)
	_, err = env.TaskRepo.ClaimTaskByID(ctx, task.ID, "worker", time.Minute)
	require.NoError(t, err)
	require.NoError(t, env.TaskRepo.CompleteTask(ctx, task.ID, "worker", json.RawMessage(`{"response":"checked"}`)))
	expected := domain.NextCadenceTask(task, time.Now())
	next, err := env.TaskRepo.GetTaskByID(ctx, expected.ID)
	require.NoError(t, err)
	require.Equal(t, domain.TaskStatusQueued, next.Status)
	require.True(t, next.ScheduledFor.After(time.Now().Add(119*time.Minute)))
	env.Engine.ScheduleNextCadence(ctx, task)
	env.Engine.ScheduleNextCadence(ctx, task)
	var n int
	require.NoError(t, env.DB.Pool.QueryRow(ctx, `SELECT count(*) FROM tasks WHERE input_payload->>'follow_up_of'=$1`, task.ID.String()).Scan(&n))
	require.Equal(t, 1, n)
}

func TestRecurringSuccessorFailureRollsBackCompletion(t *testing.T) {
	env := SetupTestEnv(t)
	defer env.Teardown()
	ctx := context.Background()
	owner := CreateTestUser(t, env.DB, "cadence_rollback@example.com")
	task, err := env.Engine.CreateTask(ctx, &domain.Task{UserID: owner, Title: "Recurring check", Goal: "check", InputPayload: json.RawMessage(`{"cadence":"every 2 hours"}`)}, nil)
	require.NoError(t, err)
	_, err = env.TaskRepo.ClaimTaskByID(ctx, task.ID, "worker", time.Minute)
	require.NoError(t, err)
	_, err = env.DB.Pool.Exec(ctx, `CREATE FUNCTION reject_cadence_insert() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN
 IF NEW.input_payload ? 'follow_up_of' THEN RAISE EXCEPTION 'injected successor failure'; END IF;
 RETURN NEW; END $$;
 CREATE TRIGGER reject_cadence_insert BEFORE INSERT ON tasks FOR EACH ROW EXECUTE FUNCTION reject_cadence_insert()`)
	require.NoError(t, err)
	defer env.DB.Pool.Exec(ctx, `DROP TRIGGER reject_cadence_insert ON tasks; DROP FUNCTION reject_cadence_insert()`)
	require.Error(t, env.TaskRepo.CompleteTask(ctx, task.ID, "worker", json.RawMessage(`{"response":"checked"}`)))
	current, err := env.TaskRepo.GetTaskByID(ctx, task.ID)
	require.NoError(t, err)
	require.Equal(t, domain.TaskStatusRunning, current.Status)
	require.Nil(t, current.CompletedAt)
}

func TestFailedCadenceHasOneSuccessorAcrossManualResume(t *testing.T) {
	env := SetupTestEnv(t)
	defer env.Teardown()
	ctx := context.Background()
	owner := CreateTestUser(t, env.DB, "cadence_resume@example.com")
	task, err := env.Engine.CreateTask(ctx, &domain.Task{UserID: owner, Title: "Routine", Goal: "check", InputPayload: json.RawMessage(`{"cadence":"every 2 hours"}`)}, nil)
	require.NoError(t, err)
	_, err = env.TaskRepo.ClaimTaskByID(ctx, task.ID, "worker", time.Minute)
	require.NoError(t, err)
	require.NoError(t, env.TaskRepo.FailTask(ctx, task.ID, "worker", "fixture failure", false, 0))
	expected := domain.NextCadenceTask(task, time.Now())
	_, err = env.TaskRepo.GetTaskByID(ctx, expected.ID)
	require.NoError(t, err)
	require.NoError(t, env.TaskRepo.ResumeTask(ctx, task.ID))
	_, err = env.TaskRepo.ClaimTaskByID(ctx, task.ID, "worker", time.Minute)
	require.NoError(t, err)
	require.NoError(t, env.TaskRepo.CompleteTask(ctx, task.ID, "worker", json.RawMessage(`{"response":"recovered"}`)))
	var n int
	require.NoError(t, env.DB.Pool.QueryRow(ctx, `SELECT count(*) FROM tasks WHERE input_payload->>'follow_up_of'=$1`, task.ID.String()).Scan(&n))
	require.Equal(t, 1, n)
}
