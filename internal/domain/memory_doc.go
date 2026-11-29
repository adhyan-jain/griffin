package domain

import (
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"
)

// MemoryDocKind identifies one of the three owner-inspectable memory triad documents.
type MemoryDocKind string

const (
	MemoryDocSoul   MemoryDocKind = "soul"
	MemoryDocUser   MemoryDocKind = "user"
	MemoryDocMemory MemoryDocKind = "memory"
)

// MaxMemoryDocBytes caps memory document content to match the DB check constraint.
const MaxMemoryDocBytes = 200000

// ParseMemoryDocKind validates and normalizes a memory document kind.
func ParseMemoryDocKind(raw string) (MemoryDocKind, error) {
	switch MemoryDocKind(strings.ToLower(strings.TrimSpace(raw))) {
	case MemoryDocSoul:
		return MemoryDocSoul, nil
	case MemoryDocUser:
		return MemoryDocUser, nil
	case MemoryDocMemory:
		return MemoryDocMemory, nil
	default:
		return "", fmt.Errorf("%w: invalid memory kind %q; must be soul, user, or memory", ErrValidation, raw)
	}
}

// MemoryDoc is a versioned Markdown document in the memory triad.
type MemoryDoc struct {
	UserID    uuid.UUID     `json:"user_id,omitempty"`
	Kind      MemoryDocKind `json:"kind"`
	Content   string        `json:"content"`
	Version   int           `json:"version"`
	UpdatedAt time.Time     `json:"updated_at"`
}

// MemoryDocVersion is an immutable snapshot of a MemoryDoc edit.
type MemoryDocVersion struct {
	UserID    uuid.UUID     `json:"user_id,omitempty"`
	Kind      MemoryDocKind `json:"kind"`
	Version   int           `json:"version"`
	Content   string        `json:"content"`
	EditedBy  string        `json:"edited_by"`
	S3Key     *string       `json:"s3_key,omitempty"`
	CreatedAt time.Time     `json:"created_at"`
}
