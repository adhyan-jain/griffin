package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/google/uuid"

	"github.com/griffin/core/internal/domain"
)

// MemoryDocsAPI is the part of MemoryDocsService used by agent tools and prompt injection.
type MemoryDocsAPI interface {
	Get(ctx context.Context, userID uuid.UUID, kind domain.MemoryDocKind) (*domain.MemoryDoc, error)
	Save(ctx context.Context, userID uuid.UUID, kind domain.MemoryDocKind, content string, baseVersion int, editedBy string) (*domain.MemoryDoc, error)
	TriadForPrompt(ctx context.Context, userID uuid.UUID) (soul, user, memory string)
}

func readMemoryDoc(d Deps) *Tool {
	return &Tool{
		Name:        "read_memory_doc",
		Description: "Read one of the owner's memory triad Markdown documents: 'soul' (JJ persona), 'user' (owner profile), or 'memory' (long-term facts).",
		Effect:      EffectRead,
		Schema: obj(map[string]any{
			"kind": str("document kind: 'soul', 'user', or 'memory'"),
		}, "kind"),
		Run: func(ctx context.Context, c *Call, raw json.RawMessage) (Output, error) {
			var args struct {
				Kind string `json:"kind"`
			}
			if err := decode(raw, &args); err != nil {
				return Output{}, err
			}
			kind, err := domain.ParseMemoryDocKind(args.Kind)
			if err != nil {
				return Output{}, err
			}
			doc, err := d.MemoryDocs.Get(ctx, c.UserID, kind)
			if err != nil {
				return Output{}, err
			}
			return Output{
				Text: fmt.Sprintf("%s (v%d):\n%s", doc.Kind, doc.Version, strings.TrimSpace(doc.Content)),
			}, nil
		},
	}
}

func editMemoryDoc(d Deps) *Tool {
	return &Tool{
		Name:        "edit_memory_doc",
		Description: "Update one of the owner's memory triad Markdown documents ('soul', 'user', or 'memory').",
		Effect:      EffectInternal,
		Schema: obj(map[string]any{
			"kind":    str("document kind: 'soul', 'user', or 'memory'"),
			"content": str("full Markdown content to save"),
		}, "kind", "content"),
		Run: func(ctx context.Context, c *Call, raw json.RawMessage) (Output, error) {
			var args struct {
				Kind    string `json:"kind"`
				Content string `json:"content"`
			}
			if err := decode(raw, &args); err != nil {
				return Output{}, err
			}
			kind, err := domain.ParseMemoryDocKind(args.Kind)
			if err != nil {
				return Output{}, err
			}
			prev, err := d.MemoryDocs.Get(ctx, c.UserID, kind)
			if err != nil {
				return Output{}, err
			}
			updated, err := d.MemoryDocs.Save(ctx, c.UserID, kind, args.Content, prev.Version, "jj")
			if err != nil {
				return Output{}, err
			}
			undoData, _ := json.Marshal(map[string]any{
				"kind":    string(kind),
				"content": prev.Content,
			})
			return Output{
				Text:     fmt.Sprintf("Updated %s to v%d.", updated.Kind, updated.Version),
				UndoData: undoData,
			}, nil
		},
		Undo: func(ctx context.Context, userID uuid.UUID, data json.RawMessage) (string, error) {
			var u struct {
				Kind    string `json:"kind"`
				Content string `json:"content"`
			}
			if err := json.Unmarshal(data, &u); err != nil {
				return "", err
			}
			kind, err := domain.ParseMemoryDocKind(u.Kind)
			if err != nil {
				return "", err
			}
			cur, err := d.MemoryDocs.Get(ctx, userID, kind)
			if err != nil {
				return "", err
			}
			restored, err := d.MemoryDocs.Save(ctx, userID, kind, u.Content, cur.Version, "jj")
			if err != nil {
				return "", err
			}
			return fmt.Sprintf("Restored %s to v%d (prior content).", restored.Kind, restored.Version), nil
		},
	}
}
