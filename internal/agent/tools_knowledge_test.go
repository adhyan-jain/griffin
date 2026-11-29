package agent

import (
	"context"
	"encoding/json"
	"path/filepath"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/griffin/core/internal/hostknowledge"
)

func TestKnowledgeSearchTool_ReturnsOfflineSnippets(t *testing.T) {
	ctx := context.Background()
	dbPath := filepath.Join(t.TempDir(), "knowledge.db")
	idx, err := hostknowledge.Open(dbPath)
	require.NoError(t, err)
	defer idx.Close()

	require.NoError(t, idx.Upsert(ctx, "/resumes/backend.md", "resume", "Backend Resume",
		"Designed ComputeHive distributed Go runner and EchoTales graph resolver."))

	tool := knowledgeSearchTool(Deps{KnowledgeSearch: idx.Search})
	out, err := tool.Run(ctx, &Call{UserID: uuid.New()}, json.RawMessage(`{"query":"ComputeHive","k":3}`))
	require.NoError(t, err)
	assert.Contains(t, out.Text, "/resumes/backend.md")
	assert.Contains(t, out.Text, "ComputeHive")
}
