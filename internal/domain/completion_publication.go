package domain

import (
	"encoding/json"
	"github.com/google/uuid"
)

// CompletionPublication is prepared by trusted grounding code, never read from
// executor-controlled output. The repository persists it with the task result.
type CompletionPublication struct {
	ID, ConversationID uuid.UUID
	Text               string
	Actions            json.RawMessage
}
