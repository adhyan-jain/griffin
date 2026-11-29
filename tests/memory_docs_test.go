package tests

import (
	"context"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/griffin/core/internal/agent"
	"github.com/griffin/core/internal/domain"
	"github.com/griffin/core/internal/service"
)

func TestMemoryDocs_TriadSyncConflictAndRLSIsolation(t *testing.T) {
	env := SetupTestEnv(t)
	defer env.Teardown()
	ctx := context.Background()

	userA := CreateTestUser(t, env.DB, "userA_mem@example.com")

	svc := service.NewMemoryDocsService(env.DB.Pool)
	svc.UserSeeder = func(context.Context, uuid.UUID) string {
		return "Owner: Adhyan"
	}

	// 1. First read seeds SOUL, USER, MEMORY
	soul, err := svc.Get(ctx, userA, domain.MemoryDocSoul)
	require.NoError(t, err)
	assert.Equal(t, 1, soul.Version)

	userDoc, err := svc.Get(ctx, userA, domain.MemoryDocUser)
	require.NoError(t, err)
	assert.Contains(t, userDoc.Content, "Owner: Adhyan")

	// 2. Edit SOUL and verify BrainContext reflects it immediately
	_, err = svc.Save(ctx, userA, domain.MemoryDocSoul, "# JJ\nAlways speak like a crisp engineering lead.\n", soul.Version, "owner")
	require.NoError(t, err)

	pgStore := agent.NewPGStore(env.DB.Pool)
	ag := &agent.Agent{
		Store:      pgStore,
		MemoryDocs: svc,
	}
	convID := uuid.New()
	require.NoError(t, pgStore.SaveConversation(ctx, &agent.Conversation{ID: convID, UserID: userA}))
	bctx, err := ag.BrainContext(ctx, userA, convID)
	require.NoError(t, err)
	assert.Contains(t, bctx, "crisp engineering lead")

	// 3. Edit MEMORY.md and verify agent_memory sync (add + soft delete)
	mem1, err := svc.Get(ctx, userA, domain.MemoryDocMemory)
	require.NoError(t, err)
	_, err = svc.Save(ctx, userA, domain.MemoryDocMemory, "# Long-Term Memory\n- Fact One\n- Fact Two\n", mem1.Version, "owner")
	require.NoError(t, err)

	active, err := svc.Store.ListActiveFacts(ctx, userA, 50)
	require.NoError(t, err)
	assert.Equal(t, []string{"Fact One", "Fact Two"}, active)

	// Stale base_version returns ErrConflict
	_, err = svc.Save(ctx, userA, domain.MemoryDocMemory, "stale", mem1.Version, "owner")
	assert.ErrorIs(t, err, domain.ErrConflict)

	// Remove Fact One, keep Fact Two, add Fact Three
	_, err = svc.Save(ctx, userA, domain.MemoryDocMemory, "# Long-Term Memory\n- Fact Two\n- Fact Three\n", 2, "owner")
	require.NoError(t, err)

	active2, err := svc.Store.ListActiveFacts(ctx, userA, 50)
	require.NoError(t, err)
	assert.Equal(t, []string{"Fact Two", "Fact Three"}, active2)

	// 4. RLS isolation under griffin_app role
	rls := setupRLS(t, 2, "")
	rlsA, rlsB, _, _ := seedTwoUsers(t, rls)
	txA, err := rls.UserTx.Begin(ctx, rlsA)
	require.NoError(t, err)
	_, err = service.NewMemoryDocsService(txA).Save(ctx, rlsA, domain.MemoryDocSoul, "# JJ\nSecret A\n", 1, "owner")
	require.NoError(t, err)
	require.NoError(t, txA.Commit(ctx))

	txB, err := rls.UserTx.Begin(ctx, rlsB)
	require.NoError(t, err)
	defer txB.Rollback(ctx)

	rlsSvc := service.NewMemoryDocsService(txB)
	soulB, getErr := rlsSvc.Get(ctx, rlsB, domain.MemoryDocSoul)
	require.NoError(t, getErr)
	assert.NotContains(t, soulB.Content, "Secret A")

	// Attempt to read rlsA's memory doc under rlsB's RLS transaction
	docA, crossErr := rlsSvc.Store.GetDoc(ctx, rlsA, domain.MemoryDocSoul)
	require.NoError(t, crossErr)
	assert.Nil(t, docA)
}
