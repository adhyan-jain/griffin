package tests

import (
	"context"
	"encoding/json"
	"github.com/google/uuid"
	"github.com/griffin/core/internal/domain"
	"github.com/stretchr/testify/require"
	"testing"
	"time"
)

func TestCompletedJobPublicationIsAtomicAndOwnerScoped(t *testing.T) {
	for _, mode := range []string{"success", "wrong owner", "write failure"} {
		t.Run(mode, func(t *testing.T) {
			env := SetupTestEnv(t)
			defer env.Teardown()
			ctx := context.Background()
			owner := CreateTestUser(t, env.DB, "publication@example.com")
			conversationOwner := owner
			if mode == "wrong owner" {
				conversationOwner = CreateTestUser(t, env.DB, "other_publication@example.com")
			}
			conversation := uuid.New()
			_, err := env.DB.Pool.Exec(ctx, `INSERT INTO agent_conversations(id,user_id) VALUES($1,$2)`, conversation, conversationOwner)
			require.NoError(t, err)
			payload, _ := json.Marshal(domain.AgentJobPayload{Kind: "agent_job", OriginConversation: conversation.String()})
			task, err := env.Engine.CreateTask(ctx, &domain.Task{UserID: owner, Title: domain.AgentJobTitlePrefix + "test", Goal: "test", InputPayload: payload}, nil)
			require.NoError(t, err)
			_, err = env.TaskRepo.ClaimTaskByID(ctx, task.ID, "worker", time.Minute)
			require.NoError(t, err)
			if mode == "write failure" {
				_, err = env.DB.Pool.Exec(ctx, `CREATE FUNCTION reject_job_turn() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN RAISE EXCEPTION 'injected publication failure'; END $$;
 CREATE TRIGGER reject_job_turn BEFORE INSERT ON agent_turns FOR EACH ROW EXECUTE FUNCTION reject_job_turn()`)
				require.NoError(t, err)
				defer env.DB.Pool.Exec(ctx, `DROP TRIGGER reject_job_turn ON agent_turns; DROP FUNCTION reject_job_turn()`)
			}
			output := json.RawMessage(`{"response":"verified result"}`)
			err = env.TaskRepo.CompleteTask(ctx, task.ID, "worker", output)
			current, getErr := env.TaskRepo.GetTaskByID(ctx, task.ID)
			require.NoError(t, getErr)
			var count int
			require.NoError(t, env.DB.Pool.QueryRow(ctx, `SELECT count(*) FROM agent_turns WHERE conversation_id=$1`, conversation).Scan(&count))
			if mode != "success" {
				require.Error(t, err)
				require.Equal(t, domain.TaskStatusRunning, current.Status)
				require.Zero(t, count)
				return
			}
			require.NoError(t, err)
			require.Equal(t, domain.TaskStatusCompleted, current.Status)
			require.Equal(t, 1, count)
			publication := domain.CompletedJobPublication(task, output)
			var text string
			require.NoError(t, env.DB.Pool.QueryRow(ctx, `SELECT text FROM agent_turns WHERE id=$1`, publication.ID).Scan(&text))
			require.Equal(t, "Job done: verified result", text)
			require.ErrorIs(t, env.TaskRepo.CompleteTask(ctx, task.ID, "worker", output), domain.ErrLeaseExpired)
		})
	}
}

func TestFailedJobPublicationWaitsForTerminalFailure(t *testing.T) {
	env := SetupTestEnv(t)
	defer env.Teardown()
	ctx := context.Background()
	owner := CreateTestUser(t, env.DB, "failure_publication@example.com")
	conversation := uuid.New()
	_, err := env.DB.Pool.Exec(ctx, `INSERT INTO agent_conversations(id,user_id) VALUES($1,$2)`, conversation, owner)
	require.NoError(t, err)
	payload, _ := json.Marshal(domain.AgentJobPayload{Kind: "agent_job", OriginConversation: conversation.String()})
	task, err := env.Engine.CreateTask(ctx, &domain.Task{UserID: owner, Title: domain.AgentJobTitlePrefix + "failure", Goal: "test", MaxRetries: 2, InputPayload: payload}, nil)
	require.NoError(t, err)
	_, err = env.TaskRepo.ClaimTaskByID(ctx, task.ID, "worker", time.Minute)
	require.NoError(t, err)
	require.NoError(t, env.TaskRepo.FailTask(ctx, task.ID, "worker", "temporary", true, 0))
	var n int
	require.NoError(t, env.DB.Pool.QueryRow(ctx, `SELECT count(*) FROM agent_turns WHERE conversation_id=$1`, conversation).Scan(&n))
	require.Zero(t, n)
	_, err = env.TaskRepo.ClaimTaskByID(ctx, task.ID, "worker", time.Minute)
	require.NoError(t, err)
	require.NoError(t, env.TaskRepo.FailTask(ctx, task.ID, "worker", "quota-free fixture failure", true, 0))
	current, err := env.TaskRepo.GetTaskByID(ctx, task.ID)
	require.NoError(t, err)
	require.Equal(t, domain.TaskStatusFailed, current.Status)
	var text string
	publication := domain.FailedJobPublication(task, "quota-free fixture failure")
	require.NoError(t, env.DB.Pool.QueryRow(ctx, `SELECT text FROM agent_turns WHERE id=$1`, publication.ID).Scan(&text))
	require.Equal(t, "Job failed: quota-free fixture failure", text)
}

func TestFailedJobPublicationFailureRollsBackTask(t *testing.T) {
	env := SetupTestEnv(t)
	defer env.Teardown()
	ctx := context.Background()
	owner := CreateTestUser(t, env.DB, "failure_rollback@example.com")
	other := CreateTestUser(t, env.DB, "failure_other@example.com")
	conversation := uuid.New()
	_, err := env.DB.Pool.Exec(ctx, `INSERT INTO agent_conversations(id,user_id) VALUES($1,$2)`, conversation, other)
	require.NoError(t, err)
	payload, _ := json.Marshal(domain.AgentJobPayload{Kind: "agent_job", OriginConversation: conversation.String()})
	task, err := env.Engine.CreateTask(ctx, &domain.Task{UserID: owner, Title: domain.AgentJobTitlePrefix + "failure", Goal: "test", InputPayload: payload}, nil)
	require.NoError(t, err)
	_, err = env.TaskRepo.ClaimTaskByID(ctx, task.ID, "worker", time.Minute)
	require.NoError(t, err)
	require.ErrorIs(t, env.TaskRepo.FailTask(ctx, task.ID, "worker", "failure", false, 0), domain.ErrForbidden)
	current, err := env.TaskRepo.GetTaskByID(ctx, task.ID)
	require.NoError(t, err)
	require.Equal(t, domain.TaskStatusRunning, current.Status)
}
