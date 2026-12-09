package tests

import (
	"context"
	"encoding/json"
	"github.com/griffin/core/internal/domain"
	"github.com/griffin/core/internal/repository"
	"github.com/stretchr/testify/require"
	"testing"
	"time"
)

func TestProposalReplayAfterCompletionAndPartialWrite(t *testing.T) {
	env := SetupTestEnv(t)
	defer env.Teardown()
	ctx := context.Background()
	owner := CreateTestUser(t, env.DB, "proposal_replay@example.com")
	parent, err := env.Engine.CreateTask(ctx, &domain.Task{UserID: owner, Title: "INITIATIVE review", Goal: "propose work"}, nil)
	require.NoError(t, err)
	_, err = env.TaskRepo.ClaimTaskByID(ctx, parent.ID, "worker", time.Minute)
	require.NoError(t, err)
	output, _ := json.Marshal(map[string]string{"response": domain.FormatProposals([]domain.Proposal{{Title: "First proposal", Goal: "first"}, {Title: "Second proposal", Goal: "second"}})})
	require.NoError(t, env.TaskRepo.CompleteTask(ctx, parent.ID, "worker", output))
	var count int
	require.NoError(t, env.DB.Pool.QueryRow(ctx, `SELECT count(*) FROM tasks WHERE parent_id=$1`, parent.ID).Scan(&count))
	require.Zero(t, count)
	_, err = env.DB.Pool.Exec(ctx, `CREATE FUNCTION reject_second_proposal() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN
 IF NEW.title='Second proposal' THEN RAISE EXCEPTION 'injected partial proposal failure'; END IF; RETURN NEW; END $$;
 CREATE TRIGGER reject_second_proposal BEFORE INSERT ON tasks FOR EACH ROW EXECUTE FUNCTION reject_second_proposal()`)
	require.NoError(t, err)
	ops := repository.NewOperationRepository(env.DB.Pool)
	require.Error(t, env.Engine.ReplayProposalPublications(ctx, ops))
	require.NoError(t, env.DB.Pool.QueryRow(ctx, `SELECT count(*) FROM tasks WHERE parent_id=$1`, parent.ID).Scan(&count))
	require.Equal(t, 1, count)
	_, err = env.DB.Pool.Exec(ctx, `DROP TRIGGER reject_second_proposal ON tasks; DROP FUNCTION reject_second_proposal();
 UPDATE scheduled_operations SET next_attempt_at=now() WHERE op_type='completion_proposals'`)
	require.NoError(t, err)
	require.NoError(t, env.Engine.ReplayProposalPublications(ctx, ops))
	require.NoError(t, env.DB.Pool.QueryRow(ctx, `SELECT count(*) FROM tasks WHERE parent_id=$1`, parent.ID).Scan(&count))
	require.Equal(t, 2, count)
	// Even if the owner decided a proposal before replay, its stable ID prevents recreation.
	_, err = env.DB.Pool.Exec(ctx, `UPDATE tasks SET status='CANCELLED' WHERE parent_id=$1`, parent.ID)
	require.NoError(t, err)
	_, err = env.DB.Pool.Exec(ctx, `UPDATE scheduled_operations SET status='failed',next_attempt_at=now() WHERE op_type='completion_proposals'`)
	require.NoError(t, err)
	require.NoError(t, env.Engine.ReplayProposalPublications(ctx, ops))
	require.NoError(t, env.DB.Pool.QueryRow(ctx, `SELECT count(*) FROM tasks WHERE parent_id=$1`, parent.ID).Scan(&count))
	require.Equal(t, 2, count)
	var status string
	require.NoError(t, env.DB.Pool.QueryRow(ctx, `SELECT status FROM scheduled_operations WHERE op_type='completion_proposals' AND run_key=$1`, parent.ID.String()).Scan(&status))
	require.Equal(t, "succeeded", status)
}
