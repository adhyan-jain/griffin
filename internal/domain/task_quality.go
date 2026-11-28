package domain

import (
	"time"

	"github.com/google/uuid"
)

// TaskQuality represents the scored quality and verdict of a completed task.
type TaskQuality struct {
	TaskID    uuid.UUID `json:"task_id"`
	UserID    uuid.UUID `json:"user_id"`
	Seq       int64     `json:"seq"`
	Score     float64   `json:"score"`
	Verdict   string    `json:"verdict"`
	Reasons   []string  `json:"reasons"`
	Scorer    string    `json:"scorer"`
	CreatedAt time.Time `json:"created_at"`
}

// Quality verdict constants.
const (
	QualityVerdictPassed   = "OK"
	QualityVerdictDegraded = "DEGRADED_NEEDS_REVIEW"
)
