package domain

import (
	"encoding/json"
	"github.com/google/uuid"
	"strings"
)

// JobPublication is the deterministic chat result of a completed background job.
type JobPublication struct {
	ID, ConversationID uuid.UUID
	Text               string
}

func CompletedJobPublication(task *Task, output json.RawMessage) *JobPublication {
	if task == nil || !IsAgentJob(task.Title) {
		return nil
	}
	var p AgentJobPayload
	if json.Unmarshal(task.InputPayload, &p) != nil || p.OriginConversation == "" {
		return nil
	}
	origin, err := uuid.Parse(p.OriginConversation)
	if err != nil || origin == uuid.Nil {
		return nil
	}
	var out struct {
		Response string `json:"response"`
	}
	text := "Job done."
	if json.Unmarshal(output, &out) == nil && strings.TrimSpace(out.Response) != "" {
		text = "Job done: " + strings.TrimSpace(out.Response)
	} else if len(output) > 0 && string(output) != "{}" {
		text = "Job done: " + string(output)
	}
	return &JobPublication{ID: uuid.NewSHA1(uuid.NameSpaceOID, []byte("agent-job-result:"+task.ID.String())), ConversationID: origin, Text: text}
}

// FailedJobPublication uses the same result identity as a successful job reply.
func FailedJobPublication(task *Task, reason string) *JobPublication {
	if task == nil || !IsAgentJob(task.Title) {
		return nil
	}
	var p AgentJobPayload
	if json.Unmarshal(task.InputPayload, &p) != nil {
		return nil
	}
	origin, err := uuid.Parse(p.OriginConversation)
	if err != nil || origin == uuid.Nil {
		return nil
	}
	return &JobPublication{ID: uuid.NewSHA1(uuid.NameSpaceOID, []byte("agent-job-result:"+task.ID.String())), ConversationID: origin, Text: "Job failed: " + reason}
}
