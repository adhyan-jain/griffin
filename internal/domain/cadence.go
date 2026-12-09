package domain

import (
	"encoding/json"
	"github.com/google/uuid"
	"github.com/griffin/core/internal/scheduler"
	"time"
)

// NextCadenceTask gives each completed occurrence exactly one successor identity.
func NextCadenceTask(t *Task, after time.Time) *Task {
	if t == nil {
		return nil
	}
	var payload map[string]any
	if json.Unmarshal(t.InputPayload, &payload) != nil || payload == nil {
		return nil
	}
	cadence, _ := payload["cadence"].(string)
	if cadence == "" {
		return nil
	}
	next, err := scheduler.NextOccurrence(cadence, after)
	if err != nil {
		return nil
	}
	root, _ := ThreadOf(t)
	payload[ThreadIDKey] = root.String()
	payload[FollowUpOfKey] = t.ID.String()
	raw, _ := json.Marshal(payload)
	return &Task{ID: uuid.NewSHA1(uuid.NameSpaceOID, []byte("cadence-successor:"+t.ID.String())), UserID: t.UserID,
		WorkspaceID: t.WorkspaceID, ManagerDomain: t.ManagerDomain, Title: t.Title, Goal: t.Goal, InputPayload: raw,
		Priority: t.Priority, Status: TaskStatusQueued, ScheduledFor: &next}
}
