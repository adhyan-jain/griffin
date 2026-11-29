package service

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/griffin/core/internal/database"
	"github.com/griffin/core/internal/domain"
)

const DefaultSoulMarkdown = `# JJ — Persona & Tone

I am JJ, the owner's personal AI assistant inside Griffin.
- Concise, direct, and grounded strictly in verified tool outputs and facts.
- Never fabricate actions, file paths, or outcomes; flag uncertainty or roadblocks immediately.
- Respect approval boundaries for outward actions and preserve the owner's voice in outreach.
`

// MemoryDocStore persists memory triad docs, version history, and agent_memory sync.
type MemoryDocStore interface {
	GetDoc(ctx context.Context, userID uuid.UUID, kind domain.MemoryDocKind) (*domain.MemoryDoc, error)
	SeedDoc(ctx context.Context, userID uuid.UUID, kind domain.MemoryDocKind, content string) (*domain.MemoryDoc, error)
	SaveDoc(ctx context.Context, userID uuid.UUID, kind domain.MemoryDocKind, content string, baseVersion int, editedBy string, s3Key *string) (*domain.MemoryDoc, error)
	ListVersions(ctx context.Context, userID uuid.UUID, kind domain.MemoryDocKind) ([]domain.MemoryDocVersion, error)
	GetVersion(ctx context.Context, userID uuid.UUID, kind domain.MemoryDocKind, version int) (*domain.MemoryDocVersion, error)
	ListActiveFacts(ctx context.Context, userID uuid.UUID, limit int) ([]string, error)
	SyncFacts(ctx context.Context, userID uuid.UUID, facts []string) error
}

// MemoryDocsService manages the soul, user, and memory Markdown triad.
type MemoryDocsService struct {
	Store      MemoryDocStore
	UserSeeder func(ctx context.Context, userID uuid.UUID) string
	BackupToS3 func(ctx context.Context, key string, content []byte) error
}

// NewMemoryDocsService constructs a MemoryDocsService backed by Postgres.
func NewMemoryDocsService(pool database.Querier) *MemoryDocsService {
	return &MemoryDocsService{
		Store: &PostgresMemoryDocStore{pool: pool},
	}
}

// ParseMemoryBullets extracts non-empty `- <fact>` lines from MEMORY.md content.
func ParseMemoryBullets(content string) []string {
	var facts []string
	seen := make(map[string]struct{})
	for _, line := range strings.Split(content, "\n") {
		trimmed := strings.TrimSpace(line)
		if !strings.HasPrefix(trimmed, "- ") && !strings.HasPrefix(trimmed, "* ") {
			continue
		}
		fact := strings.TrimSpace(trimmed[2:])
		if fact == "" {
			continue
		}
		if _, dup := seen[fact]; dup {
			continue
		}
		seen[fact] = struct{}{}
		facts = append(facts, fact)
	}
	return facts
}

// RenderMemoryMarkdown formats active agent_memory facts as MEMORY.md bullets.
func RenderMemoryMarkdown(facts []string) string {
	var b strings.Builder
	b.WriteString("# Long-Term Memory\n\n")
	if len(facts) == 0 {
		b.WriteString("<!-- Add one fact per bullet line starting with '- ' -->\n")
		return b.String()
	}
	for _, f := range facts {
		b.WriteString("- " + strings.TrimSpace(f) + "\n")
	}
	return b.String()
}

// Get returns the current document for kind, seeding it on first access.
func (s *MemoryDocsService) Get(ctx context.Context, userID uuid.UUID, kind domain.MemoryDocKind) (*domain.MemoryDoc, error) {
	doc, err := s.Store.GetDoc(ctx, userID, kind)
	if err != nil {
		return nil, err
	}
	if doc != nil {
		return doc, nil
	}

	seedContent := s.seedContent(ctx, userID, kind)
	return s.Store.SeedDoc(ctx, userID, kind, seedContent)
}

func (s *MemoryDocsService) seedContent(ctx context.Context, userID uuid.UUID, kind domain.MemoryDocKind) string {
	switch kind {
	case domain.MemoryDocSoul:
		return DefaultSoulMarkdown
	case domain.MemoryDocUser:
		if s.UserSeeder != nil {
			if p := strings.TrimSpace(s.UserSeeder(ctx, userID)); p != "" {
				return "# Owner Profile\n\n" + p + "\n"
			}
		}
		return "# Owner Profile\n\nAdd your background, preferences, and goals here.\n"
	case domain.MemoryDocMemory:
		facts, _ := s.Store.ListActiveFacts(ctx, userID, 200)
		return RenderMemoryMarkdown(facts)
	default:
		return ""
	}
}

// Save updates a memory document with optimistic concurrency on baseVersion.
func (s *MemoryDocsService) Save(ctx context.Context, userID uuid.UUID, kind domain.MemoryDocKind, content string, baseVersion int, editedBy string) (*domain.MemoryDoc, error) {
	if len(content) > domain.MaxMemoryDocBytes {
		return nil, fmt.Errorf("%w: memory doc exceeds %d bytes", domain.ErrValidation, domain.MaxMemoryDocBytes)
	}
	if baseVersion < 0 {
		return nil, fmt.Errorf("%w: base_version must be >= 0", domain.ErrValidation)
	}
	switch editedBy {
	case "owner", "jj", "seed":
	default:
		editedBy = "owner"
	}

	// Ensure initial doc exists if baseVersion == 1 and doc hasn't been seeded yet.
	cur, err := s.Get(ctx, userID, kind)
	if err != nil {
		return nil, err
	}
	if baseVersion > 0 && cur.Version != baseVersion {
		return nil, fmt.Errorf("%w: version mismatch (have %d, got base_version %d)", domain.ErrConflict, cur.Version, baseVersion)
	}
	if baseVersion == 0 {
		baseVersion = cur.Version
	}

	nextVersion := cur.Version + 1
	var s3Key *string
	if s.BackupToS3 != nil {
		key := fmt.Sprintf("memory/%s/%s/%d.md", userID.String(), kind, nextVersion)
		if err := s.BackupToS3(ctx, key, []byte(content)); err == nil {
			s3Key = &key
		}
	}

	updated, err := s.Store.SaveDoc(ctx, userID, kind, content, baseVersion, editedBy, s3Key)
	if err != nil {
		return nil, err
	}

	if kind == domain.MemoryDocMemory {
		facts := ParseMemoryBullets(content)
		if err := s.Store.SyncFacts(ctx, userID, facts); err != nil {
			return nil, fmt.Errorf("sync agent_memory: %w", err)
		}
	}

	return updated, nil
}

// ListVersions returns all saved versions for a memory document, newest first.
func (s *MemoryDocsService) ListVersions(ctx context.Context, userID uuid.UUID, kind domain.MemoryDocKind) ([]domain.MemoryDocVersion, error) {
	// Ensure seeded so v1 is present
	if _, err := s.Get(ctx, userID, kind); err != nil {
		return nil, err
	}
	return s.Store.ListVersions(ctx, userID, kind)
}

// GetVersion returns one historical snapshot of a memory document.
func (s *MemoryDocsService) GetVersion(ctx context.Context, userID uuid.UUID, kind domain.MemoryDocKind, version int) (*domain.MemoryDocVersion, error) {
	if version < 1 {
		return nil, fmt.Errorf("%w: version must be >= 1", domain.ErrValidation)
	}
	return s.Store.GetVersion(ctx, userID, kind, version)
}

// TriadForPrompt returns (soul, user, memory) trimmed markdown for prompt injection.
func (s *MemoryDocsService) TriadForPrompt(ctx context.Context, userID uuid.UUID) (soul, user, memory string) {
	if s == nil {
		return "", "", ""
	}
	if d, err := s.Get(ctx, userID, domain.MemoryDocSoul); err == nil && d != nil {
		soul = strings.TrimSpace(d.Content)
	}
	if d, err := s.Get(ctx, userID, domain.MemoryDocUser); err == nil && d != nil {
		user = strings.TrimSpace(d.Content)
	}
	if d, err := s.Get(ctx, userID, domain.MemoryDocMemory); err == nil && d != nil {
		memory = strings.TrimSpace(d.Content)
	}
	return soul, user, memory
}

// PostgresMemoryDocStore implements MemoryDocStore against PostgreSQL.
type PostgresMemoryDocStore struct {
	pool database.Querier
}

func (p *PostgresMemoryDocStore) GetDoc(ctx context.Context, userID uuid.UUID, kind domain.MemoryDocKind) (*domain.MemoryDoc, error) {
	var d domain.MemoryDoc
	err := p.pool.QueryRow(ctx, `
		SELECT user_id, kind, content, version, updated_at
		FROM memory_docs
		WHERE user_id = $1 AND kind = $2`, userID, string(kind),
	).Scan(&d.UserID, &d.Kind, &d.Content, &d.Version, &d.UpdatedAt)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, nil
		}
		return nil, fmt.Errorf("get memory doc: %w", err)
	}
	return &d, nil
}

func (p *PostgresMemoryDocStore) SeedDoc(ctx context.Context, userID uuid.UUID, kind domain.MemoryDocKind, content string) (*domain.MemoryDoc, error) {
	now := time.Now().UTC()
	_, err := p.pool.Exec(ctx, `
		INSERT INTO memory_docs (user_id, kind, content, version, updated_at)
		VALUES ($1, $2, $3, 1, $4)
		ON CONFLICT (user_id, kind) DO NOTHING`,
		userID, string(kind), content, now)
	if err != nil {
		return nil, fmt.Errorf("seed memory doc: %w", err)
	}
	_, _ = p.pool.Exec(ctx, `
		INSERT INTO memory_doc_versions (user_id, kind, version, content, edited_by, created_at)
		VALUES ($1, $2, 1, $3, 'seed', $4)
		ON CONFLICT (user_id, kind, version) DO NOTHING`,
		userID, string(kind), content, now)
	return p.GetDoc(ctx, userID, kind)
}

func (p *PostgresMemoryDocStore) SaveDoc(ctx context.Context, userID uuid.UUID, kind domain.MemoryDocKind, content string, baseVersion int, editedBy string, s3Key *string) (*domain.MemoryDoc, error) {
	now := time.Now().UTC()
	var d domain.MemoryDoc
	err := p.pool.QueryRow(ctx, `
		UPDATE memory_docs
		SET content = $1, version = version + 1, updated_at = $2
		WHERE user_id = $3 AND kind = $4 AND version = $5
		RETURNING user_id, kind, content, version, updated_at`,
		content, now, userID, string(kind), baseVersion,
	).Scan(&d.UserID, &d.Kind, &d.Content, &d.Version, &d.UpdatedAt)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, fmt.Errorf("%w: concurrent modification on %s", domain.ErrConflict, kind)
		}
		return nil, fmt.Errorf("save memory doc: %w", err)
	}

	_, err = p.pool.Exec(ctx, `
		INSERT INTO memory_doc_versions (user_id, kind, version, content, edited_by, s3_key, created_at)
		VALUES ($1, $2, $3, $4, $5, $6, $7)
		ON CONFLICT (user_id, kind, version) DO NOTHING`,
		userID, string(kind), d.Version, content, editedBy, s3Key, now)
	if err != nil {
		return nil, fmt.Errorf("insert memory doc version: %w", err)
	}
	return &d, nil
}

func (p *PostgresMemoryDocStore) ListVersions(ctx context.Context, userID uuid.UUID, kind domain.MemoryDocKind) ([]domain.MemoryDocVersion, error) {
	rows, err := p.pool.Query(ctx, `
		SELECT user_id, kind, version, content, edited_by, s3_key, created_at
		FROM memory_doc_versions
		WHERE user_id = $1 AND kind = $2
		ORDER BY version DESC`, userID, string(kind))
	if err != nil {
		return nil, fmt.Errorf("list memory doc versions: %w", err)
	}
	defer rows.Close()

	out := []domain.MemoryDocVersion{}
	for rows.Next() {
		var v domain.MemoryDocVersion
		if err := rows.Scan(&v.UserID, &v.Kind, &v.Version, &v.Content, &v.EditedBy, &v.S3Key, &v.CreatedAt); err != nil {
			return nil, err
		}
		out = append(out, v)
	}
	return out, rows.Err()
}

func (p *PostgresMemoryDocStore) GetVersion(ctx context.Context, userID uuid.UUID, kind domain.MemoryDocKind, version int) (*domain.MemoryDocVersion, error) {
	var v domain.MemoryDocVersion
	err := p.pool.QueryRow(ctx, `
		SELECT user_id, kind, version, content, edited_by, s3_key, created_at
		FROM memory_doc_versions
		WHERE user_id = $1 AND kind = $2 AND version = $3`, userID, string(kind), version,
	).Scan(&v.UserID, &v.Kind, &v.Version, &v.Content, &v.EditedBy, &v.S3Key, &v.CreatedAt)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, domain.ErrNotFound
		}
		return nil, fmt.Errorf("get memory doc version: %w", err)
	}
	return &v, nil
}

func (p *PostgresMemoryDocStore) ListActiveFacts(ctx context.Context, userID uuid.UUID, limit int) ([]string, error) {
	if limit <= 0 {
		limit = 200
	}
	rows, err := p.pool.Query(ctx, `
		SELECT fact
		FROM agent_memory
		WHERE user_id = $1 AND deleted_at IS NULL
		ORDER BY created_at ASC
		LIMIT $2`, userID, limit)
	if err != nil {
		return nil, fmt.Errorf("list active facts: %w", err)
	}
	defer rows.Close()
	var facts []string
	for rows.Next() {
		var f string
		if err := rows.Scan(&f); err != nil {
			return nil, err
		}
		facts = append(facts, f)
	}
	return facts, rows.Err()
}

func (p *PostgresMemoryDocStore) SyncFacts(ctx context.Context, userID uuid.UUID, facts []string) error {
	rows, err := p.pool.Query(ctx, `
		SELECT id, fact
		FROM agent_memory
		WHERE user_id = $1 AND deleted_at IS NULL`, userID)
	if err != nil {
		return err
	}
	existing := make(map[string]uuid.UUID)
	for rows.Next() {
		var id uuid.UUID
		var fact string
		if err := rows.Scan(&id, &fact); err != nil {
			rows.Close()
			return err
		}
		existing[strings.TrimSpace(fact)] = id
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}

	desired := make(map[string]struct{}, len(facts))
	for _, f := range facts {
		desired[strings.TrimSpace(f)] = struct{}{}
	}

	// Soft-delete facts removed from MEMORY.md
	now := time.Now().UTC()
	for fact, id := range existing {
		if _, keep := desired[fact]; !keep {
			if _, err := p.pool.Exec(ctx, `UPDATE agent_memory SET deleted_at = $1 WHERE id = $2 AND user_id = $3`, now, id, userID); err != nil {
				return err
			}
		}
	}

	// Insert new facts added to MEMORY.md
	for _, f := range facts {
		clean := strings.TrimSpace(f)
		if clean == "" {
			continue
		}
		if _, exists := existing[clean]; !exists {
			if _, err := p.pool.Exec(ctx, `INSERT INTO agent_memory (id, user_id, fact) VALUES ($1, $2, $3)`, uuid.New(), userID, clean); err != nil {
				return err
			}
		}
	}
	return nil
}
