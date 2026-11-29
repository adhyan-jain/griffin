package domain

import (
	"encoding/json"
	"fmt"
	"strings"
)

// KnowledgeSearchAction is the host op payload for querying the laptop's local knowledge.db FTS5 index.
type KnowledgeSearchAction struct {
	Query string `json:"query"`
	K     int    `json:"k,omitempty"`
}

// ParseKnowledgeSearch parses a knowledge_search host op from a task's InputPayload.
func ParseKnowledgeSearch(raw json.RawMessage) (*KnowledgeSearchAction, error) {
	if len(raw) == 0 {
		return nil, nil
	}
	var wrap struct {
		KnowledgeSearch *KnowledgeSearchAction `json:"knowledge_search"`
	}
	if err := json.Unmarshal(raw, &wrap); err != nil {
		return nil, nil
	}
	if wrap.KnowledgeSearch == nil {
		return nil, nil
	}
	q := strings.TrimSpace(wrap.KnowledgeSearch.Query)
	if q == "" {
		return nil, fmt.Errorf("%w: knowledge_search.query is required", ErrValidation)
	}
	k := wrap.KnowledgeSearch.K
	if k <= 0 {
		k = 5
	}
	if k > 10 {
		k = 10
	}
	return &KnowledgeSearchAction{Query: q, K: k}, nil
}
