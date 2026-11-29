package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/griffin/core/internal/domain"
	"github.com/griffin/core/internal/hostknowledge"
)

// KnowledgeSearchFn searches a local knowledge index directly when available.
type KnowledgeSearchFn func(ctx context.Context, query string, k int) ([]hostknowledge.Snippet, error)

func knowledgeSearchTool(d Deps) *Tool {
	return &Tool{
		Name:        "knowledge_search",
		Description: "Search the owner's local knowledge index (resumes, Library docs, past answers, and notes — never the encrypted vault) and return ranked snippets with source paths.",
		Effect:      EffectRead,
		Schema: obj(map[string]any{
			"query": str("search query terms"),
			"k":     num("maximum snippets to return (1-10, default 5)"),
		}, "query"),
		Run: func(ctx context.Context, c *Call, raw json.RawMessage) (Output, error) {
			var args struct {
				Query string `json:"query"`
				K     int    `json:"k"`
			}
			if err := decode(raw, &args); err != nil {
				return Output{}, err
			}
			q := strings.TrimSpace(args.Query)
			if q == "" {
				return Output{}, errors.New("query is required")
			}
			k := args.K
			if k <= 0 {
				k = 5
			}
			if k > 10 {
				k = 10
			}

			if d.KnowledgeSearch != nil {
				hits, err := d.KnowledgeSearch(ctx, q, k)
				if err != nil {
					return Output{}, err
				}
				return formatKnowledgeHits(hits), nil
			}

			if d.Tasks == nil || d.Covers == nil || !d.Covers(ctx, c.UserID, []string{domain.HostCapFiles}) {
				return Output{Text: "No laptop with local knowledge index is currently online."}, nil
			}

			payload, _ := json.Marshal(map[string]any{
				"requires":         []string{domain.HostCapFiles},
				"knowledge_search": map[string]any{"query": q, "k": k},
			})
			task, err := d.Tasks.CreateTask(ctx, &domain.Task{
				UserID:        c.UserID,
				ManagerDomain: "JJ",
				Title:         "Knowledge search: " + domain.ClipRunes(q, 60),
				Goal:          "Search local knowledge index for: " + q,
				InputPayload:  payload,
				Status:        domain.TaskStatusQueued,
				Priority:      domain.TaskPriorityHighP1,
				MaxRetries:    1,
			}, nil)
			if err != nil {
				return Output{}, err
			}

			// Wait briefly for the laptop host to return snippets.
			deadline := time.Now().Add(10 * time.Second)
			for time.Now().Before(deadline) {
				cur, gErr := d.Tasks.GetTask(ctx, task.ID)
				if gErr == nil && cur != nil {
					if cur.Status == domain.TaskStatusCompleted {
						var out struct {
							Snippets []hostknowledge.Snippet `json:"snippets"`
							Response string                  `json:"response"`
						}
						if json.Unmarshal(cur.OutputPayload, &out) == nil {
							if len(out.Snippets) > 0 {
								return formatKnowledgeHits(out.Snippets), nil
							}
							if out.Response != "" {
								return Output{Text: out.Response}, nil
							}
						}
						return Output{Text: "No matching snippets found."}, nil
					}
					if cur.Status == domain.TaskStatusFailed || cur.Status == domain.TaskStatusCancelled {
						return Output{Text: "Knowledge search failed on laptop."}, nil
					}
				}
				select {
				case <-ctx.Done():
					return Output{}, ctx.Err()
				case <-time.After(350 * time.Millisecond):
				}
			}
			return Output{Text: fmt.Sprintf("Queued knowledge search (%s) on laptop; still running.", task.ID)}, nil
		},
	}
}

func formatKnowledgeHits(hits []hostknowledge.Snippet) Output {
	if len(hits) == 0 {
		return Output{Text: "No matching snippets found."}
	}
	var sb strings.Builder
	for i, h := range hits {
		fmt.Fprintf(&sb, "%d. [%s] %s\n   %s\n", i+1, h.Kind, h.Path, strings.TrimSpace(h.Snippet))
	}
	return Output{Text: strings.TrimSpace(sb.String())}
}
