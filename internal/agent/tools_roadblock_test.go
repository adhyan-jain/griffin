package agent

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/griffin/core/internal/domain"
)

type fakeAgentRoadblocks struct {
	openCalled    bool
	respondCalled bool
	lastOpened    *domain.Roadblock
	lastAnswer    string
	lastVia       string
	roadblocks    []*domain.Roadblock
}

func (f *fakeAgentRoadblocks) Open(_ context.Context, rb *domain.Roadblock) error {
	f.openCalled = true
	if rb.ID == uuid.Nil {
		rb.ID = uuid.New()
	}
	f.lastOpened = rb
	f.roadblocks = append(f.roadblocks, rb)
	return nil
}

func (f *fakeAgentRoadblocks) Respond(_ context.Context, _, id uuid.UUID, answer, via string) (*domain.Roadblock, error) {
	f.respondCalled = true
	f.lastAnswer = answer
	f.lastVia = via
	for _, rb := range f.roadblocks {
		if rb.ID == id {
			rb.Status = domain.RoadblockStatusAnswered
			rb.Response = &answer
			rb.RespondedVia = &via
			return rb, nil
		}
	}
	return nil, domain.ErrRoadblockNotFound
}

func (f *fakeAgentRoadblocks) ListOpen(_ context.Context, userID uuid.UUID) ([]*domain.Roadblock, error) {
	var out []*domain.Roadblock
	for _, rb := range f.roadblocks {
		if rb.UserID == userID && rb.Status == domain.RoadblockStatusOpen {
			out = append(out, rb)
		}
	}
	return out, nil
}

func TestAskOwnerTool(t *testing.T) {
	fake := &fakeAgentRoadblocks{}
	deps := Deps{Roadblocks: fake}
	tool := askOwner(deps)
	userID := uuid.New()
	taskID := uuid.New()

	t.Run("owner chat returns direct prompt note", func(t *testing.T) {
		call := &Call{UserID: userID, Origin: OriginOwnerChat}
		raw, _ := json.Marshal(map[string]any{
			"task_id":  taskID.String(),
			"question": "Which option?",
			"options":  []string{"A", "B"},
		})
		out, err := tool.Run(context.Background(), call, raw)
		require.NoError(t, err)
		assert.Contains(t, out.Text, "In owner chat, ask the owner directly")
		assert.False(t, fake.openCalled)
	})

	t.Run("scheduled run creates roadblock", func(t *testing.T) {
		call := &Call{UserID: userID, Origin: OriginScheduled}
		raw, _ := json.Marshal(map[string]any{
			"task_id":             taskID.String(),
			"question":            "Which queue backend?",
			"options":             []string{"Kafka", "RabbitMQ"},
			"allows_custom_input": true,
			"default_option":      "Kafka",
		})
		out, err := tool.Run(context.Background(), call, raw)
		require.NoError(t, err)
		assert.True(t, fake.openCalled)
		assert.Contains(t, out.Text, "Roadblock created with ID")
		assert.Equal(t, taskID, fake.lastOpened.TaskID)
		assert.Equal(t, "Which queue backend?", fake.lastOpened.Question)
		assert.Equal(t, []string{"Kafka", "RabbitMQ"}, fake.lastOpened.Options)
		assert.True(t, fake.lastOpened.AllowsCustomInput)
		require.NotNil(t, fake.lastOpened.DefaultOption)
		assert.Equal(t, "Kafka", *fake.lastOpened.DefaultOption)
	})

	t.Run("scheduled run uses call TaskID if omitted in args", func(t *testing.T) {
		callTaskID := uuid.New()
		call := &Call{UserID: userID, Origin: OriginScheduled, TaskID: &callTaskID}
		raw, _ := json.Marshal(map[string]any{
			"question": "Which cloud provider?",
			"options":  []string{"AWS", "GCP"},
		})
		out, err := tool.Run(context.Background(), call, raw)
		require.NoError(t, err)
		assert.Contains(t, out.Text, "Roadblock created with ID")
		assert.Equal(t, callTaskID, fake.lastOpened.TaskID)
	})

	t.Run("missing task ID errors", func(t *testing.T) {
		call := &Call{UserID: userID, Origin: OriginScheduled}
		raw, _ := json.Marshal(map[string]any{
			"question": "Missing task ID question?",
		})
		_, err := tool.Run(context.Background(), call, raw)
		assert.Error(t, err)
		assert.Contains(t, err.Error(), "task_id is required")
	})
}

func TestAnswerRoadblockTool(t *testing.T) {
	rbID := uuid.New()
	taskID := uuid.New()
	userID := uuid.New()
	rb := &domain.Roadblock{
		ID:       rbID,
		UserID:   userID,
		TaskID:   taskID,
		Question: "Which design?",
		Options:  []string{"A", "B"},
		Status:   domain.RoadblockStatusOpen,
	}
	fake := &fakeAgentRoadblocks{roadblocks: []*domain.Roadblock{rb}}
	deps := Deps{Roadblocks: fake}
	tool := answerRoadblock(deps)

	t.Run("valid answer in chat", func(t *testing.T) {
		call := &Call{UserID: userID, Origin: OriginOwnerChat, Now: time.Now()}
		raw, _ := json.Marshal(map[string]any{
			"roadblock_id": rbID.String(),
			"answer":       "A",
		})
		out, err := tool.Run(context.Background(), call, raw)
		require.NoError(t, err)
		assert.True(t, fake.respondCalled)
		assert.Equal(t, "A", fake.lastAnswer)
		assert.Equal(t, "chat", fake.lastVia)
		assert.Contains(t, out.Text, "answered with \"A\"")
	})

	t.Run("empty answer errors", func(t *testing.T) {
		call := &Call{UserID: userID, Origin: OriginOwnerChat}
		raw, _ := json.Marshal(map[string]any{
			"roadblock_id": rbID.String(),
			"answer":       "   ",
		})
		_, err := tool.Run(context.Background(), call, raw)
		assert.Error(t, err)
		assert.Contains(t, err.Error(), "answer cannot be empty")
	})

	t.Run("invalid roadblock ID errors", func(t *testing.T) {
		call := &Call{UserID: userID, Origin: OriginOwnerChat}
		raw, _ := json.Marshal(map[string]any{
			"roadblock_id": "not-a-uuid",
			"answer":       "A",
		})
		_, err := tool.Run(context.Background(), call, raw)
		assert.Error(t, err)
		assert.Contains(t, err.Error(), "invalid roadblock_id")
	})
}
