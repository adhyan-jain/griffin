package hostknowledge

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestIndex_SearchRankingAndVaultExclusion(t *testing.T) {
	ctx := context.Background()
	tmp := t.TempDir()
	dbPath := filepath.Join(tmp, "knowledge.db")

	idx, err := Open(dbPath)
	require.NoError(t, err)
	defer idx.Close()

	// Create normal notes + resume + vault/secret files
	notesDir := filepath.Join(tmp, "notes")
	require.NoError(t, os.MkdirAll(notesDir, 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(notesDir, "resume_backend.md"), []byte(
		"# Adhyan Jain Resume\nBuilt ComputeHive distributed task runner in Go and EchoTales temporal knowledge graph.\n",
	), 0o644))
	require.NoError(t, os.WriteFile(filepath.Join(notesDir, "grocery.md"), []byte(
		"Buy milk and coffee beans.\n",
	), 0o644))

	vaultDir := filepath.Join(tmp, "vault")
	require.NoError(t, os.MkdirAll(vaultDir, 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(vaultDir, "passport.md"), []byte(
		"ComputeHive secret passport number 123456\n",
	), 0o644))
	require.NoError(t, os.WriteFile(filepath.Join(notesDir, ".env"), []byte(
		"API_KEY=ComputeHiveSecretKey\n",
	), 0o644))

	require.NoError(t, idx.IndexDir(ctx, tmp, "note"))

	// Search returns resume snippet offline
	hits, err := idx.Search(ctx, "ComputeHive Go", 5)
	require.NoError(t, err)
	require.Len(t, hits, 1)
	assert.Contains(t, hits[0].Path, "resume_backend.md")
	assert.Contains(t, hits[0].Snippet, "ComputeHive")

	// Vault and .env must never be indexed
	vaultHits, err := idx.Search(ctx, "passport", 5)
	require.NoError(t, err)
	assert.Empty(t, vaultHits)

	err = idx.Upsert(ctx, filepath.Join(vaultDir, "manual.md"), "vault", "secret", "top secret")
	assert.Error(t, err)
}
