package domain

import (
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
)

var (
	ErrRoadblockNotFound   = errors.New("roadblock not found")
	ErrRoadblockNotOpen    = errors.New("roadblock is not open")
	ErrInvalidAnswer       = errors.New("invalid roadblock answer")
	ErrRoadblockValidation = errors.New("roadblock validation failed")
)

// RoadblockStatus represents the lifecycle state of a roadblock.
type RoadblockStatus = string

const (
	RoadblockStatusOpen      RoadblockStatus = "open"
	RoadblockStatusAnswered  RoadblockStatus = "answered"
	RoadblockStatusExpired   RoadblockStatus = "expired"
	RoadblockStatusCancelled RoadblockStatus = "cancelled"
)

// Roadblock represents an interactive in-flight clarification question for a paused task.
type Roadblock struct {
	ID                uuid.UUID       `json:"id"`
	UserID            uuid.UUID       `json:"user_id"`
	TaskID            uuid.UUID       `json:"task_id"`
	Question          string          `json:"question"`
	Options           []string        `json:"options"`
	AllowsCustomInput bool            `json:"allows_custom_input"`
	DefaultOption     *string         `json:"default_option,omitempty"`
	Status            RoadblockStatus `json:"status"`
	Response          *string         `json:"response,omitempty"`
	RespondedVia      *string         `json:"responded_via,omitempty"`
	RespondedAt       *time.Time      `json:"responded_at,omitempty"`
	ExpiresAt         time.Time       `json:"expires_at"`
	CreatedAt         time.Time       `json:"created_at"`
}

// RoadblockAnswer records an owner's answer to a roadblock question in the task payload.
type RoadblockAnswer struct {
	RoadblockID  uuid.UUID `json:"roadblock_id"`
	Question     string    `json:"question"`
	Answer       string    `json:"answer"`
	RespondedVia string    `json:"responded_via"`
	RespondedAt  time.Time `json:"responded_at"`
}

// AppendRoadblockAnswer appends an answered roadblock to a task's input payload under roadblock_answers[].
func AppendRoadblockAnswer(raw json.RawMessage, ans RoadblockAnswer) (json.RawMessage, error) {
	var m map[string]any
	if len(raw) == 0 || string(raw) == "null" {
		m = make(map[string]any)
	} else {
		if err := json.Unmarshal(raw, &m); err != nil {
			m = make(map[string]any)
		}
	}
	var answers []any
	if existing, ok := m["roadblock_answers"].([]any); ok {
		answers = existing
	}
	ansBytes, err := json.Marshal(ans)
	if err != nil {
		return nil, fmt.Errorf("marshal roadblock answer: %w", err)
	}
	var ansMap map[string]any
	if err := json.Unmarshal(ansBytes, &ansMap); err != nil {
		return nil, fmt.Errorf("unmarshal roadblock answer map: %w", err)
	}
	answers = append(answers, ansMap)
	m["roadblock_answers"] = answers
	return json.Marshal(m)
}
