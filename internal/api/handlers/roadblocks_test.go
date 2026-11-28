package handlers

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/griffin/core/internal/api/middleware"
	"github.com/griffin/core/internal/domain"
	"github.com/griffin/core/internal/service"
)

type mockRoadblockStore struct {
	roadblocks []*domain.Roadblock
}

func (m *mockRoadblockStore) Open(_ context.Context, rb *domain.Roadblock) error {
	m.roadblocks = append(m.roadblocks, rb)
	return nil
}

func (m *mockRoadblockStore) Respond(_ context.Context, userID, id uuid.UUID, answer, via string) (*domain.Roadblock, error) {
	for _, rb := range m.roadblocks {
		if rb.ID == id && rb.UserID == userID {
			if rb.Status != domain.RoadblockStatusOpen {
				return nil, domain.ErrRoadblockNotOpen
			}
			if !rb.AllowsCustomInput {
				found := false
				for _, opt := range rb.Options {
					if opt == answer {
						found = true
						break
					}
				}
				if !found {
					return nil, domain.ErrInvalidAnswer
				}
			}
			rb.Status = domain.RoadblockStatusAnswered
			rb.Response = &answer
			rb.RespondedVia = &via
			return rb, nil
		}
	}
	return nil, domain.ErrRoadblockNotFound
}

func (m *mockRoadblockStore) ListOpen(_ context.Context, userID uuid.UUID) ([]*domain.Roadblock, error) {
	var list []*domain.Roadblock
	for _, rb := range m.roadblocks {
		if rb.UserID == userID && rb.Status == domain.RoadblockStatusOpen {
			list = append(list, rb)
		}
	}
	return list, nil
}

func (m *mockRoadblockStore) Get(_ context.Context, id uuid.UUID) (*domain.Roadblock, error) {
	for _, rb := range m.roadblocks {
		if rb.ID == id {
			return rb, nil
		}
	}
	return nil, domain.ErrRoadblockNotFound
}

func (m *mockRoadblockStore) GetForUser(_ context.Context, id, userID uuid.UUID) (*domain.Roadblock, error) {
	for _, rb := range m.roadblocks {
		if rb.ID == id && rb.UserID == userID {
			return rb, nil
		}
	}
	return nil, domain.ErrRoadblockNotFound
}

func (m *mockRoadblockStore) GetOpenForTask(_ context.Context, taskID uuid.UUID) (*domain.Roadblock, error) {
	for _, rb := range m.roadblocks {
		if rb.TaskID == taskID && rb.Status == domain.RoadblockStatusOpen {
			return rb, nil
		}
	}
	return nil, domain.ErrRoadblockNotFound
}

func (m *mockRoadblockStore) ExpireDue(_ context.Context, _ time.Time) (int, error) {
	return 0, nil
}

func TestRoadblockHandler_ListOpen(t *testing.T) {
	user := uuid.New()
	rb1 := &domain.Roadblock{
		ID:       uuid.New(),
		UserID:   user,
		Question: "Which queue system?",
		Options:  []string{"Kafka", "RabbitMQ"},
		Status:   domain.RoadblockStatusOpen,
	}
	store := &mockRoadblockStore{roadblocks: []*domain.Roadblock{rb1}}
	svc := service.NewRoadblocks(store)
	handler := NewRoadblockHandler(svc)

	req := httptest.NewRequest(http.MethodGet, "/api/v1/roadblocks", nil)
	ctx := context.WithValue(req.Context(), middleware.UserIDKey, user)
	req = req.WithContext(ctx)

	rec := httptest.NewRecorder()
	handler.ListOpen(rec, req)

	assert.Equal(t, http.StatusOK, rec.Code)
	var resp struct {
		Success bool `json:"success"`
		Data    struct {
			Roadblocks []*domain.Roadblock `json:"roadblocks"`
		} `json:"data"`
	}
	require.NoError(t, json.NewDecoder(rec.Body).Decode(&resp))
	assert.True(t, resp.Success)
	assert.Len(t, resp.Data.Roadblocks, 1)
	assert.Equal(t, rb1.ID, resp.Data.Roadblocks[0].ID)
}

func TestRoadblockHandler_Respond(t *testing.T) {
	user := uuid.New()
	rbID := uuid.New()
	rb := &domain.Roadblock{
		ID:                rbID,
		UserID:            user,
		Question:          "Which framework?",
		Options:           []string{"React", "Vue"},
		AllowsCustomInput: false,
		Status:            domain.RoadblockStatusOpen,
	}
	store := &mockRoadblockStore{roadblocks: []*domain.Roadblock{rb}}
	svc := service.NewRoadblocks(store)
	handler := NewRoadblockHandler(svc)

	t.Run("valid option", func(t *testing.T) {
		body, _ := json.Marshal(RespondRequest{Answer: "React", Via: "web"})
		req := httptest.NewRequest(http.MethodPost, "/api/v1/roadblocks/"+rbID.String()+"/respond", bytes.NewReader(body))
		req.SetPathValue("id", rbID.String())
		ctx := context.WithValue(req.Context(), middleware.UserIDKey, user)
		req = req.WithContext(ctx)

		rec := httptest.NewRecorder()
		handler.Respond(rec, req)

		assert.Equal(t, http.StatusOK, rec.Code)
		var resp struct {
			Success bool `json:"success"`
			Data    struct {
				Roadblock *domain.Roadblock `json:"roadblock"`
			} `json:"data"`
		}
		require.NoError(t, json.NewDecoder(rec.Body).Decode(&resp))
		assert.True(t, resp.Success)
		assert.Equal(t, "React", *resp.Data.Roadblock.Response)
	})

	t.Run("already answered returns 409", func(t *testing.T) {
		body, _ := json.Marshal(RespondRequest{Answer: "Vue", Via: "web"})
		req := httptest.NewRequest(http.MethodPost, "/api/v1/roadblocks/"+rbID.String()+"/respond", bytes.NewReader(body))
		req.SetPathValue("id", rbID.String())
		ctx := context.WithValue(req.Context(), middleware.UserIDKey, user)
		req = req.WithContext(ctx)

		rec := httptest.NewRecorder()
		handler.Respond(rec, req)

		assert.Equal(t, http.StatusConflict, rec.Code)
	})
}
