package handlers

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/griffin/core/internal/api/middleware"
	"github.com/griffin/core/internal/domain"
)

type mockQualityRepo struct {
	mu       sync.Mutex
	verdicts []*domain.TaskQuality
	getCalls int
}

func (m *mockQualityRepo) Record(ctx context.Context, q *domain.TaskQuality) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	q.Seq = int64(len(m.verdicts) + 1)
	q.CreatedAt = time.Now().UTC()
	m.verdicts = append(m.verdicts, q)
	return nil
}

func (m *mockQualityRepo) ListAfter(ctx context.Context, userID uuid.UUID, afterSeq int64, limit int) ([]*domain.TaskQuality, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []*domain.TaskQuality
	for _, v := range m.verdicts {
		if v.UserID == userID && v.Seq > afterSeq {
			out = append(out, v)
			if limit > 0 && len(out) >= limit {
				break
			}
		}
	}
	return out, nil
}

func (m *mockQualityRepo) Get(ctx context.Context, userID, taskID uuid.UUID) (*domain.TaskQuality, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.getCalls++
	for _, v := range m.verdicts {
		if v.UserID == userID && v.TaskID == taskID {
			return v, nil
		}
	}
	return nil, domain.ErrNotFound
}

func (m *mockQualityRepo) ListDegraded(ctx context.Context, userID uuid.UUID, limit int) ([]*domain.TaskQuality, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []*domain.TaskQuality
	for _, v := range m.verdicts {
		if v.UserID == userID && v.Verdict == domain.QualityVerdictDegraded {
			out = append(out, v)
			if limit > 0 && len(out) >= limit {
				break
			}
		}
	}
	return out, nil
}

func TestStreamScorecard_NoRepo(t *testing.T) {
	h := NewReportHandler(nil)
	req := httptest.NewRequest(http.MethodGet, "/api/v1/scorecard/stream", nil)
	req = req.WithContext(context.WithValue(req.Context(), middleware.UserIDKey, uuid.New()))
	rec := httptest.NewRecorder()

	h.StreamScorecard(rec, req)
	assert.Equal(t, http.StatusNotFound, rec.Code)
}

func TestStreamScorecard_Validation(t *testing.T) {
	h := NewReportHandler(nil)
	h.SetQualityRepo(&mockQualityRepo{})
	u := uuid.New()

	for _, tc := range []string{
		"/api/v1/scorecard/stream?after=-1",
		"/api/v1/scorecard/stream?after=bad",
		"/api/v1/scorecard/stream?wait=-5",
		"/api/v1/scorecard/stream?wait=bad",
	} {
		req := httptest.NewRequest(http.MethodGet, tc, nil)
		req = req.WithContext(context.WithValue(req.Context(), middleware.UserIDKey, u))
		rec := httptest.NewRecorder()

		h.StreamScorecard(rec, req)
		assert.Equal(t, http.StatusBadRequest, rec.Code, "url %s", tc)
	}
}

func TestStreamScorecard_ImmediateReturn(t *testing.T) {
	repo := &mockQualityRepo{}
	u := uuid.New()
	taskID := uuid.New()

	_ = repo.Record(context.Background(), &domain.TaskQuality{
		TaskID:  taskID,
		UserID:  u,
		Score:   0.95,
		Verdict: domain.QualityVerdictPassed,
		Reasons: []string{"all good"},
		Scorer:  "system1",
	})

	h := NewReportHandler(nil)
	h.SetQualityRepo(repo)

	req := httptest.NewRequest(http.MethodGet, "/api/v1/scorecard/stream?after=0&wait=5", nil)
	req = req.WithContext(context.WithValue(req.Context(), middleware.UserIDKey, u))
	rec := httptest.NewRecorder()

	h.StreamScorecard(rec, req)
	require.Equal(t, http.StatusOK, rec.Code)

	var resp struct {
		Success bool `json:"success"`
		Data    struct {
			Verdicts []*domain.TaskQuality `json:"verdicts"`
			Next     int64                 `json:"next"`
		} `json:"data"`
	}
	err := json.Unmarshal(rec.Body.Bytes(), &resp)
	require.NoError(t, err)
	require.Len(t, resp.Data.Verdicts, 1)
	assert.Equal(t, int64(1), resp.Data.Next)
	assert.Equal(t, domain.QualityVerdictPassed, resp.Data.Verdicts[0].Verdict)
	assert.Equal(t, taskID, resp.Data.Verdicts[0].TaskID)
}

func TestStreamScorecard_WaitZeroEmpty(t *testing.T) {
	repo := &mockQualityRepo{}
	u := uuid.New()

	h := NewReportHandler(nil)
	h.SetQualityRepo(repo)

	req := httptest.NewRequest(http.MethodGet, "/api/v1/scorecard/stream?after=10&wait=0", nil)
	req = req.WithContext(context.WithValue(req.Context(), middleware.UserIDKey, u))
	rec := httptest.NewRecorder()

	h.StreamScorecard(rec, req)
	require.Equal(t, http.StatusOK, rec.Code)

	var resp struct {
		Success bool `json:"success"`
		Data    struct {
			Verdicts []*domain.TaskQuality `json:"verdicts"`
			Next     int64                 `json:"next"`
		} `json:"data"`
	}
	err := json.Unmarshal(rec.Body.Bytes(), &resp)
	require.NoError(t, err)
	assert.Empty(t, resp.Data.Verdicts)
	assert.Equal(t, int64(10), resp.Data.Next)
}

func TestStreamScorecard_LongPollWakeup(t *testing.T) {
	repo := &mockQualityRepo{}
	u := uuid.New()

	h := NewReportHandler(nil)
	h.SetQualityRepo(repo)

	req := httptest.NewRequest(http.MethodGet, "/api/v1/scorecard/stream?after=0&wait=2", nil)
	req = req.WithContext(context.WithValue(req.Context(), middleware.UserIDKey, u))
	rec := httptest.NewRecorder()

	go func() {
		time.Sleep(100 * time.Millisecond)
		_ = repo.Record(context.Background(), &domain.TaskQuality{
			TaskID:  uuid.New(),
			UserID:  u,
			Score:   0.45,
			Verdict: domain.QualityVerdictDegraded,
			Reasons: []string{"claimed action completion without executing any tools or generating artifacts"},
			Scorer:  "system1",
		})
	}()

	start := time.Now()
	h.StreamScorecard(rec, req)
	elapsed := time.Since(start)

	require.Equal(t, http.StatusOK, rec.Code)
	assert.True(t, elapsed < 1500*time.Millisecond, "should return as soon as row arrives, elapsed: %v", elapsed)

	var resp struct {
		Success bool `json:"success"`
		Data    struct {
			Verdicts []*domain.TaskQuality `json:"verdicts"`
			Next     int64                 `json:"next"`
		} `json:"data"`
	}
	err := json.Unmarshal(rec.Body.Bytes(), &resp)
	require.NoError(t, err)
	require.Len(t, resp.Data.Verdicts, 1)
	assert.Equal(t, domain.QualityVerdictDegraded, resp.Data.Verdicts[0].Verdict)
	assert.Equal(t, int64(1), resp.Data.Next)
}
