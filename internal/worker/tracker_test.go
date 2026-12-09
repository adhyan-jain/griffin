package worker

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/griffin/core/internal/domain"
	"github.com/griffin/core/internal/repository"
	"github.com/griffin/core/internal/storage"
)

// memStore is an in-memory PlaybookStore holding living lists.
type memStore struct {
	arts  map[uuid.UUID]*domain.Artifact
	texts map[uuid.UUID]string
}

func newMemStore() *memStore {
	return &memStore{arts: map[uuid.UUID]*domain.Artifact{}, texts: map[uuid.UUID]string{}}
}

func (m *memStore) SaveArtifact(_ context.Context, in storage.SaveArtifactInput) (*domain.Artifact, error) {
	b, _ := io.ReadAll(in.Body)
	a := &domain.Artifact{ID: uuid.New(), Metadata: in.Metadata}
	m.arts[a.ID], m.texts[a.ID] = a, string(b)
	return a, nil
}
func (m *memStore) ListByKind(_ context.Context, _ uuid.UUID, kind string) ([]*domain.Artifact, error) {
	var out []*domain.Artifact
	for _, a := range m.arts {
		var md struct {
			Kind string `json:"kind"`
		}
		if json.Unmarshal(a.Metadata, &md) == nil && md.Kind == kind {
			out = append(out, a)
		}
	}
	return out, nil
}
func (m *memStore) ReadText(_ context.Context, _, id uuid.UUID, _ int64) (string, error) {
	return m.texts[id], nil
}
func (m *memStore) UpdateText(_ context.Context, id, _ uuid.UUID, text string, _ bool, _ int64) (*domain.Artifact, error) {
	m.texts[id] = text
	return m.arts[id], nil
}

const (
	list3 = "| Company | Role | Tier |\n|---|---|---|\n| Acme | SDE Intern | Tier A |\n| Beta | ML Intern | Tier C |\n| Gamma | Ops Intern | Tier C |"
	list1 = "| Company | Role | Tier |\n|---|---|---|\n| Acme | SDE Intern | Tier A |"
)

func trackerWorker(store *memStore) *Worker {
	return &Worker{playbooks: store, logger: slog.New(slog.NewTextHandler(io.Discard, nil))}
}

func TestTaskReadsExplicitOwnerTracker(t *testing.T) {
	store, user := newMemStore(), uuid.New()
	w := trackerWorker(store)
	ctx := context.Background()
	if err := w.trackers().WriteList(ctx, user, "internships", list3); err != nil {
		t.Fatal(err)
	}
	op := &domain.Task{ID: uuid.New(), UserID: user, Title: "Clean up", Goal: "Remove every Tier C row from the internship list"}
	seen := w.withTrackerList(ctx, op)
	if !strings.Contains(seen.Goal, "Gamma") || seen.Goal == op.Goal {
		t.Fatal("task did not receive the shared list as context")
	}
	if err := w.trackers().WriteList(ctx, user, "internships", list1); err != nil {
		t.Fatal(err)
	}
	seen = w.withTrackerList(ctx, op)
	if strings.Contains(seen.Goal, "Gamma") || !strings.Contains(seen.Goal, "Acme") {
		t.Fatal("owner edit missing from task context")
	}
}

func TestOtherTasksAndApplyTasksNeverTouchTheList(t *testing.T) {
	store, user := newMemStore(), uuid.New()
	w := trackerWorker(store)
	other := &domain.Task{ID: uuid.New(), UserID: user, Title: "Weekly brief", Goal: "summarise my week"}
	if w.withTrackerList(context.Background(), other) != other {
		t.Fatal("a task about nothing tracked must be left as it is")
	}
	apply := &domain.Task{ID: uuid.New(), UserID: user, Title: "APPLY - Acme - SDE Intern", Goal: "Apply for the internship", InputPayload: []byte(`{"apply_for":{"company":"Acme"}}`)}
	w.withTrackerList(context.Background(), apply)
	if len(store.arts) != 0 {
		t.Fatal("an application task works on one posting, not on the list")
	}
}

type seedRepo struct {
	repository.TaskRepository
	tasks []*domain.Task
}

func (r seedRepo) ListTasks(context.Context, repository.TaskFilter) ([]*domain.Task, error) {
	return r.tasks, nil
}

// Old task answers cannot silently become the canonical tracker.
func TestListIsNeverSeededFromEarlierResults(t *testing.T) {
	store, user := newMemStore(), uuid.New()
	out, _ := json.Marshal(map[string]string{"response": "Here:\n\n" + list3})
	old := &domain.Task{ID: uuid.New(), UserID: user, Title: "INTERNSHIP TRACKER (daily 08:00)", Goal: "x", OutputPayload: out, CreatedAt: time.Now().Add(-time.Hour)}
	w := trackerWorker(store)
	w.taskRepo = seedRepo{tasks: []*domain.Task{old}}

	op := &domain.Task{ID: uuid.New(), UserID: user, Title: "remove the passed internships, i havent applied on any of them btw", Goal: "remove the passed internships, i havent applied on any of them btw"}
	seen := w.withTrackerList(context.Background(), op)
	if strings.Contains(seen.Goal, "Gamma") || !strings.Contains(seen.Goal, "Today is") {
		t.Fatalf("historical output leaked into context or local date missing: %q", seen.Goal)
	}
	if len(store.arts) != 0 {
		t.Fatal("reading a tracker created a list")
	}
}

// If a duplicate list ever exists, tasks read (and rewrite) the newest one, never an arbitrary copy.
func TestTheNewestListWinsIfThereAreDuplicates(t *testing.T) {
	store, user := newMemStore(), uuid.New()
	meta := domain.TrackerListMetadata(storage.ListKind, "internships")
	old := &domain.Artifact{ID: uuid.New(), Metadata: meta, CreatedAt: time.Now().Add(-time.Hour)}
	newer := &domain.Artifact{ID: uuid.New(), Metadata: meta, CreatedAt: time.Now()}
	store.arts[old.ID], store.texts[old.ID] = old, "OLD COPY"
	store.arts[newer.ID], store.texts[newer.ID] = newer, "NEWEST COPY"
	seen := trackerWorker(store).withTrackerList(context.Background(), &domain.Task{ID: uuid.New(), UserID: user, Title: "INTERNSHIP TRACKER", Goal: "x"})
	if !strings.Contains(seen.Goal, "NEWEST COPY") || strings.Contains(seen.Goal, "OLD COPY") {
		t.Fatalf("the newest list must be the one shown: %q", seen.Goal)
	}
}
