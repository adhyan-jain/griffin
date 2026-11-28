package domain

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestAppendRoadblockAnswer(t *testing.T) {
	rbID := uuid.New()
	now := time.Now().UTC().Truncate(time.Second)
	ans := RoadblockAnswer{
		RoadblockID:  rbID,
		Question:     "Which database should we use?",
		Answer:       "PostgreSQL",
		RespondedVia: "web",
		RespondedAt:  now,
	}

	t.Run("empty payload", func(t *testing.T) {
		res, err := AppendRoadblockAnswer(nil, ans)
		require.NoError(t, err)

		var m map[string]any
		require.NoError(t, json.Unmarshal(res, &m))
		answers, ok := m["roadblock_answers"].([]any)
		require.True(t, ok)
		require.Len(t, answers, 1)

		item := answers[0].(map[string]any)
		assert.Equal(t, rbID.String(), item["roadblock_id"])
		assert.Equal(t, "Which database should we use?", item["question"])
		assert.Equal(t, "PostgreSQL", item["answer"])
		assert.Equal(t, "web", item["responded_via"])
	})

	t.Run("existing payload preserves other fields and appends", func(t *testing.T) {
		initial := json.RawMessage(`{"existing_field":"keep_me","roadblock_answers":[{"roadblock_id":"prev","answer":"first"}]}`)
		res, err := AppendRoadblockAnswer(initial, ans)
		require.NoError(t, err)

		var m map[string]any
		require.NoError(t, json.Unmarshal(res, &m))
		assert.Equal(t, "keep_me", m["existing_field"])

		answers, ok := m["roadblock_answers"].([]any)
		require.True(t, ok)
		assert.Len(t, answers, 2)
	})
}
