package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/google/uuid"

	"github.com/griffin/core/internal/domain"
)

// RoadblockAPI is the part of the roadblocks service the tools use.
type RoadblockAPI interface {
	Open(ctx context.Context, rb *domain.Roadblock) error
	Respond(ctx context.Context, userID, id uuid.UUID, answer, via string) (*domain.Roadblock, error)
	ListOpen(ctx context.Context, userID uuid.UUID) ([]*domain.Roadblock, error)
}

func askOwner(d Deps) *Tool {
	return &Tool{
		Name:        "ask_owner",
		Description: "Ask the owner a clarifying question when a background task or job needs user input to proceed. Not for owner chat turns, where you should just ask directly in conversational text. Pauses the task in BLOCKED_AWAITING_INPUT until answered.",
		Effect:      EffectInternal,
		Schema: obj(map[string]any{
			"task_id":             str("the task ID that needs clarification (required for background tasks)"),
			"question":            str("the clarification question to present to the owner (3 to 2000 characters)"),
			"options":             strs("list of selectable choices for the owner"),
			"allows_custom_input": flag("whether the owner can type a free-form custom answer"),
			"default_option":      str("optional default option if the question times out"),
		}, "question"),
		Run: func(ctx context.Context, c *Call, raw json.RawMessage) (Output, error) {
			if c.Origin == OriginOwnerChat {
				return Output{
					Text: "In owner chat, ask the owner directly in your text reply instead of calling ask_owner.",
				}, nil
			}
			var args struct {
				TaskID            string   `json:"task_id"`
				Question          string   `json:"question"`
				Options           []string `json:"options"`
				AllowsCustomInput bool     `json:"allows_custom_input"`
				DefaultOption     string   `json:"default_option"`
			}
			if err := decode(raw, &args); err != nil {
				return Output{}, err
			}
			taskIDStr := strings.TrimSpace(args.TaskID)
			var taskID uuid.UUID
			if taskIDStr != "" {
				var err error
				taskID, err = uuid.Parse(taskIDStr)
				if err != nil {
					return Output{}, fmt.Errorf("invalid task_id: %w", err)
				}
			} else if c.TaskID != nil {
				taskID = *c.TaskID
			} else {
				return Output{}, errors.New("task_id is required")
			}

			var defOpt *string
			if strings.TrimSpace(args.DefaultOption) != "" {
				trimmed := strings.TrimSpace(args.DefaultOption)
				defOpt = &trimmed
			}

			rb := &domain.Roadblock{
				UserID:            c.UserID,
				TaskID:            taskID,
				Question:          strings.TrimSpace(args.Question),
				Options:           args.Options,
				AllowsCustomInput: args.AllowsCustomInput,
				DefaultOption:     defOpt,
			}

			if err := d.Roadblocks.Open(ctx, rb); err != nil {
				return Output{}, fmt.Errorf("open roadblock: %w", err)
			}

			return Output{
				Text:    fmt.Sprintf("Roadblock created with ID %s. The task is paused awaiting the owner's answer.", rb.ID),
				Summary: fmt.Sprintf("Asked owner: %q", rb.Question),
			}, nil
		},
	}
}

func answerRoadblock(d Deps) *Tool {
	return &Tool{
		Name:        "answer_roadblock",
		Description: "Answer an open roadblock for a paused task with the selected option or custom text.",
		Effect:      EffectInternal,
		Schema: obj(map[string]any{
			"roadblock_id": str("the UUID of the open roadblock to answer"),
			"answer":       str("the answer choice or text response"),
		}, "roadblock_id", "answer"),
		Run: func(ctx context.Context, c *Call, raw json.RawMessage) (Output, error) {
			var args struct {
				RoadblockID string `json:"roadblock_id"`
				Answer      string `json:"answer"`
			}
			if err := decode(raw, &args); err != nil {
				return Output{}, err
			}
			rbID, err := uuid.Parse(strings.TrimSpace(args.RoadblockID))
			if err != nil {
				return Output{}, fmt.Errorf("invalid roadblock_id: %w", err)
			}

			ans := strings.TrimSpace(args.Answer)
			if ans == "" {
				return Output{}, errors.New("answer cannot be empty")
			}

			via := "chat"
			if c.Origin == OriginScheduled {
				via = "web"
			}
			rb, err := d.Roadblocks.Respond(ctx, c.UserID, rbID, ans, via)
			if err != nil {
				return Output{}, fmt.Errorf("respond to roadblock: %w", err)
			}

			return Output{
				Text:    fmt.Sprintf("Roadblock %s answered with %q. Task %s has been resumed (requeued).", rb.ID, ans, rb.TaskID),
				Summary: fmt.Sprintf("Answered roadblock %s with %q", rb.ID, ans),
			}, nil
		},
	}
}
