package service

import (
	"context"
	"io"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/griffin/core/internal/domain"
	"github.com/griffin/core/internal/storage"
)

// memTrackerStore keeps living lists in memory, so Save can be run twice against the list it made the first time.
type memTrackerStore struct {
	arts  []*domain.Artifact
	texts map[uuid.UUID]string
}

func (s *memTrackerStore) SaveArtifact(_ context.Context, in storage.SaveArtifactInput) (*domain.Artifact, error) {
	b, _ := io.ReadAll(in.Body)
	a := &domain.Artifact{ID: uuid.New(), Metadata: in.Metadata, CreatedAt: time.Now()}
	if s.texts == nil {
		s.texts = map[uuid.UUID]string{}
	}
	s.texts[a.ID] = string(b)
	s.arts = append(s.arts, a)
	return a, nil
}
func (s *memTrackerStore) ListByKind(_ context.Context, _ uuid.UUID, kind string) ([]*domain.Artifact, error) {
	var out []*domain.Artifact
	for _, a := range s.arts {
		if strings.Contains(string(a.Metadata), `"kind":"`+kind+`"`) {
			out = append(out, a)
		}
	}
	return out, nil
}
func (s *memTrackerStore) ReadText(_ context.Context, _, id uuid.UUID, _ int64) (string, error) {
	return s.texts[id], nil
}
func (s *memTrackerStore) UpdateText(_ context.Context, id, _ uuid.UUID, text string, _ bool, _ int64) (*domain.Artifact, error) {
	s.texts[id] = text
	return nil, nil
}

// Even a typed people-search task can only read the owner-selected tracker.
func TestPreparingAlumniSearchLeavesTheOwnerListIntact(t *testing.T) {
	store := &memTrackerStore{}
	lists := &TrackerLists{Store: store, Logger: slog.Default()}
	user := uuid.New()
	ctx := context.Background()
	task := &domain.Task{ID: uuid.New(), UserID: user, Title: "ALUMNI OUTREACH TRACKER", InputPayload: []byte(`{"linkedin_people":{"max":40}}`)}
	lists.Prepare(ctx, task)
	if len(store.arts) != 0 {
		t.Fatal("reading a tracker created a canonical record")
	}
	table := `| Name | Company |
|---|---|
| Test Person | Test Company |`
	if err := lists.WriteList(ctx, user, "alumni", table); err != nil {
		t.Fatal(err)
	}
	lists.Prepare(ctx, task)
	got, ok, err := lists.ReadList(ctx, user, "alumni")
	if err != nil || !ok || got != table {
		t.Fatalf("owner list changed: %q %v", got, err)
	}
}
