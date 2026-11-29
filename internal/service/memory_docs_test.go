package service

import (
	"context"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/griffin/core/internal/domain"
)

type memDocStoreFake struct {
	docs     map[string]*domain.MemoryDoc
	versions map[string][]domain.MemoryDocVersion
	facts    []string
}

func newMemDocStoreFake() *memDocStoreFake {
	return &memDocStoreFake{
		docs:     make(map[string]*domain.MemoryDoc),
		versions: make(map[string][]domain.MemoryDocVersion),
	}
}

func (m *memDocStoreFake) key(u uuid.UUID, k domain.MemoryDocKind) string {
	return u.String() + ":" + string(k)
}

func (m *memDocStoreFake) GetDoc(_ context.Context, userID uuid.UUID, kind domain.MemoryDocKind) (*domain.MemoryDoc, error) {
	return m.docs[m.key(userID, kind)], nil
}

func (m *memDocStoreFake) SeedDoc(_ context.Context, userID uuid.UUID, kind domain.MemoryDocKind, content string) (*domain.MemoryDoc, error) {
	k := m.key(userID, kind)
	if d, ok := m.docs[k]; ok {
		return d, nil
	}
	now := time.Now().UTC()
	d := &domain.MemoryDoc{UserID: userID, Kind: kind, Content: content, Version: 1, UpdatedAt: now}
	m.docs[k] = d
	m.versions[k] = []domain.MemoryDocVersion{{UserID: userID, Kind: kind, Version: 1, Content: content, EditedBy: "seed", CreatedAt: now}}
	return d, nil
}

func (m *memDocStoreFake) SaveDoc(_ context.Context, userID uuid.UUID, kind domain.MemoryDocKind, content string, baseVersion int, editedBy string, s3Key *string) (*domain.MemoryDoc, error) {
	k := m.key(userID, kind)
	cur := m.docs[k]
	if cur == nil || cur.Version != baseVersion {
		return nil, domain.ErrConflict
	}
	now := time.Now().UTC()
	next := &domain.MemoryDoc{UserID: userID, Kind: kind, Content: content, Version: cur.Version + 1, UpdatedAt: now}
	m.docs[k] = next
	m.versions[k] = append([]domain.MemoryDocVersion{{UserID: userID, Kind: kind, Version: next.Version, Content: content, EditedBy: editedBy, S3Key: s3Key, CreatedAt: now}}, m.versions[k]...)
	return next, nil
}

func (m *memDocStoreFake) ListVersions(_ context.Context, userID uuid.UUID, kind domain.MemoryDocKind) ([]domain.MemoryDocVersion, error) {
	return m.versions[m.key(userID, kind)], nil
}

func (m *memDocStoreFake) GetVersion(_ context.Context, userID uuid.UUID, kind domain.MemoryDocKind, version int) (*domain.MemoryDocVersion, error) {
	for _, v := range m.versions[m.key(userID, kind)] {
		if v.Version == version {
			cp := v
			return &cp, nil
		}
	}
	return nil, domain.ErrNotFound
}

func (m *memDocStoreFake) ListActiveFacts(_ context.Context, _ uuid.UUID, _ int) ([]string, error) {
	return m.facts, nil
}

func (m *memDocStoreFake) SyncFacts(_ context.Context, _ uuid.UUID, facts []string) error {
	m.facts = append([]string(nil), facts...)
	return nil
}

func TestMemoryDocsService_SeedConflictAndMemorySync(t *testing.T) {
	ctx := context.Background()
	userID := uuid.New()
	store := newMemDocStoreFake()
	store.facts = []string{"Owner lives in Bengaluru"}

	var s3Keys []string
	svc := &MemoryDocsService{
		Store:      store,
		UserSeeder: func(context.Context, uuid.UUID) string { return "Name: Adhyan" },
		BackupToS3: func(_ context.Context, key string, _ []byte) error {
			s3Keys = append(s3Keys, key)
			return nil
		},
	}

	soul, err := svc.Get(ctx, userID, domain.MemoryDocSoul)
	require.NoError(t, err)
	assert.Equal(t, 1, soul.Version)
	assert.Contains(t, soul.Content, "JJ")

	userDoc, err := svc.Get(ctx, userID, domain.MemoryDocUser)
	require.NoError(t, err)
	assert.Contains(t, userDoc.Content, "Name: Adhyan")

	memDoc, err := svc.Get(ctx, userID, domain.MemoryDocMemory)
	require.NoError(t, err)
	assert.Contains(t, memDoc.Content, "- Owner lives in Bengaluru")

	// Save MEMORY.md with new fact and removed old fact
	updated, err := svc.Save(ctx, userID, domain.MemoryDocMemory, "# Long-Term Memory\n- Prefers Go and TypeScript\n", 1, "owner")
	require.NoError(t, err)
	assert.Equal(t, 2, updated.Version)
	assert.Equal(t, []string{"Prefers Go and TypeScript"}, store.facts)
	require.Len(t, s3Keys, 1)

	// Stale base_version returns ErrConflict
	_, err = svc.Save(ctx, userID, domain.MemoryDocMemory, "stale", 1, "owner")
	assert.ErrorIs(t, err, domain.ErrConflict)

	// Versions list has v2 then v1
	vers, err := svc.ListVersions(ctx, userID, domain.MemoryDocMemory)
	require.NoError(t, err)
	require.Len(t, vers, 2)
	assert.Equal(t, 2, vers[0].Version)
	assert.Equal(t, 1, vers[1].Version)
}
