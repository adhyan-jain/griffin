package tests

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/griffin/core/internal/domain"
	"github.com/stretchr/testify/require"
)

// Call the repository directly: no service callback can rescue a lost release.
func TestRepositoryCompletionReleasesSharedChild(t *testing.T) {
	env := SetupTestEnv(t)
	defer env.Teardown()
	ctx := context.Background()
	owner := CreateTestUser(t, env.DB, "atomic_dependencies@example.com")
	parents := make([]*domain.Task, 2)
	for i := range parents {
		p, err := env.Engine.CreateTask(ctx, &domain.Task{UserID: owner, Title: "parent", Goal: "prerequisite"}, nil)
		require.NoError(t, err)
		parents[i], err = env.TaskRepo.ClaimTaskByID(ctx, p.ID, "worker", time.Minute)
		require.NoError(t, err)
	}
	ids := []uuid.UUID{parents[0].ID, parents[1].ID}
	child, err := env.Engine.CreateTask(ctx, &domain.Task{UserID: owner, Title: "child", Goal: "use both results"}, ids)
	require.NoError(t, err)
	start := make(chan struct{})
	results := make(chan error, 2)
	for _, p := range parents {
		go func(id uuid.UUID) {
			<-start
			results <- env.TaskRepo.CompleteTask(ctx, id, "worker", json.RawMessage(`{"result":"done"}`))
		}(p.ID)
	}
	close(start)
	require.NoError(t, <-results)
	require.NoError(t, <-results)
	got, err := env.TaskRepo.GetTaskByID(ctx, child.ID)
	require.NoError(t, err)
	require.Equal(t, domain.TaskStatusQueued, got.Status)
	events, err := env.TaskRepo.GetEvents(ctx, child.ID)
	require.NoError(t, err)
	releases := 0
	for _, event := range events {
		if event.Message == "Dependencies fulfilled; task transitioned to QUEUED" {
			releases++
		}
	}
	require.Equal(t, 1, releases)
	require.ErrorIs(t, env.TaskRepo.CompleteTask(ctx, parents[0].ID, "worker", json.RawMessage(`{"result":"duplicate"}`)), domain.ErrLeaseExpired)
}

func TestDependencyEventFailureRollsBackCompletion(t *testing.T) {
	env := SetupTestEnv(t)
	defer env.Teardown()
	ctx := context.Background()
	owner := CreateTestUser(t, env.DB, "dependency_rollback@example.com")
	parent, err := env.Engine.CreateTask(ctx, &domain.Task{UserID: owner, Title: "parent", Goal: "input"}, nil)
	require.NoError(t, err)
	_, err = env.TaskRepo.ClaimTaskByID(ctx, parent.ID, "worker", time.Minute)
	require.NoError(t, err)
	child, err := env.Engine.CreateTask(ctx, &domain.Task{UserID: owner, Title: "child", Goal: "consume"}, []uuid.UUID{parent.ID})
	require.NoError(t, err)
	_, err = env.DB.Pool.Exec(ctx, `CREATE FUNCTION reject_dependency_event() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN
 IF NEW.message='Dependencies fulfilled; task transitioned to QUEUED' THEN RAISE EXCEPTION 'injected event failure'; END IF;
 RETURN NEW; END $$;
 CREATE TRIGGER reject_dependency_event BEFORE INSERT ON task_events FOR EACH ROW EXECUTE FUNCTION reject_dependency_event()`)
	require.NoError(t, err)
	defer env.DB.Pool.Exec(ctx, `DROP TRIGGER reject_dependency_event ON task_events; DROP FUNCTION reject_dependency_event()`)
	require.Error(t, env.TaskRepo.CompleteTask(ctx, parent.ID, "worker", json.RawMessage(`{"result":"done"}`)))
	p, err := env.TaskRepo.GetTaskByID(ctx, parent.ID)
	require.NoError(t, err)
	require.Equal(t, domain.TaskStatusRunning, p.Status)
	c, err := env.TaskRepo.GetTaskByID(ctx, child.ID)
	require.NoError(t, err)
	require.Equal(t, domain.TaskStatusWaitingForDependency, c.Status)
}
