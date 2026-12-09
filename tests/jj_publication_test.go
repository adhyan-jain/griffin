package tests

import (
	"context"
	"encoding/json"
	"github.com/google/uuid"
	"github.com/griffin/core/internal/agent"
	"github.com/griffin/core/internal/domain"
	"github.com/stretchr/testify/require"
	"testing"
	"time"
)

func TestGroundedJJPublicationCommitsWithCompletion(t *testing.T) {
	for _, reject := range []bool{false, true} {
		t.Run(map[bool]string{false: "success", true: "publication failure"}[reject], func(t *testing.T) {
			env := SetupTestEnv(t)
			defer env.Teardown()
			ctx := context.Background()
			owner := CreateTestUser(t, env.DB, "jj_atomic@example.com")
			store := agent.NewPGStore(env.DB.Pool)
			conversation := uuid.New()
			payload, _ := json.Marshal(map[string]string{"kind": "jj_turn", "conversation_id": conversation.String(), "message": "hello"})
			task, err := env.Engine.CreateTask(ctx, &domain.Task{UserID: owner, Title: "JJ TURN - hello", Goal: "hello", InputPayload: payload}, nil)
			require.NoError(t, err)
			conv := &agent.Conversation{ID: conversation, UserID: owner, WorkingSet: agent.WorkingSet{TaskTurns: map[string]*agent.TaskTurnState{task.ID.String(): {}, "another-task": {}}, Handles: map[string]string{"keep": "value"}}}
			require.NoError(t, store.SaveConversation(ctx, conv))
			ag := &agent.Agent{Store: store}
			env.Engine.OnPrepareJJTurn(ag.PrepareJJTurn)
			_, err = env.TaskRepo.ClaimTaskByID(ctx, task.ID, "worker", time.Minute)
			require.NoError(t, err)
			if reject {
				_, err = env.DB.Pool.Exec(ctx, `CREATE FUNCTION reject_jj_turn() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN RAISE EXCEPTION 'injected JJ publication failure'; END $$;
 CREATE TRIGGER reject_jj_turn BEFORE INSERT ON agent_turns FOR EACH ROW EXECUTE FUNCTION reject_jj_turn()`)
				require.NoError(t, err)
				defer env.DB.Pool.Exec(ctx, `DROP TRIGGER reject_jj_turn ON agent_turns; DROP FUNCTION reject_jj_turn()`)
			}
			err = env.Engine.CompleteTask(ctx, task.ID, "worker", json.RawMessage(`{"response":"Hello there."}`))
			current, getErr := env.TaskRepo.GetTaskByID(ctx, task.ID)
			require.NoError(t, getErr)
			saved, getErr := store.GetConversation(ctx, owner, conversation)
			require.NoError(t, getErr)
			turns, getErr := store.RecentTurns(ctx, owner, conversation, 10)
			require.NoError(t, getErr)
			if reject {
				require.Error(t, err)
				require.Equal(t, domain.TaskStatusRunning, current.Status)
				require.Empty(t, turns)
				require.Contains(t, saved.WorkingSet.TaskTurns, task.ID.String())
				return
			}
			require.NoError(t, err)
			require.Equal(t, domain.TaskStatusCompleted, current.Status)
			require.Len(t, turns, 1)
			require.Equal(t, "Hello there.", turns[0].Text)
			require.NotContains(t, saved.WorkingSet.TaskTurns, task.ID.String())
			require.Contains(t, saved.WorkingSet.TaskTurns, "another-task")
			require.Equal(t, "value", saved.WorkingSet.Handles["keep"])
		})
	}
}
