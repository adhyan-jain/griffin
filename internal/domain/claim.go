package domain

import (
	"context"
	"encoding/json"

	"github.com/google/uuid"
)

const HostProtocolHeader = "X-Griffin-Host-Protocol"
const ClaimGenerationHeader = "X-Griffin-Claim-Generation"

type taskClaim struct {
	taskID     uuid.UUID
	generation int64
}

type claimKey struct{}

// WithTaskClaim carries the generation received at dispatch through one execution,
// including heartbeat and reporting contexts that outlive the execution itself.
func WithTaskClaim(ctx context.Context, taskID uuid.UUID, generation int64) context.Context {
	return context.WithValue(ctx, claimKey{}, taskClaim{taskID, generation})
}

func CurrentTaskClaim(ctx context.Context) (uuid.UUID, int64, bool) {
	c, ok := ctx.Value(claimKey{}).(taskClaim)
	return c.taskID, c.generation, ok
}

func TaskClaimGeneration(ctx context.Context, taskID uuid.UUID) *int64 {
	c, ok := ctx.Value(claimKey{}).(taskClaim)
	if !ok || c.taskID != taskID {
		return nil
	}
	return &c.generation
}

// LegacyHostReadOnly identifies the single typed read supported by v1 host claims.
func (t *Task) LegacyHostReadOnly() bool {
	var fields map[string]json.RawMessage
	var requires []string
	if json.Unmarshal(t.InputPayload, &fields) != nil || len(fields) != 2 || json.Unmarshal(fields["requires"], &requires) != nil ||
		len(requires) != 1 || requires[0] != HostCapFiles {
		return false
	}
	search, err := ParseKnowledgeSearch(t.InputPayload)
	return err == nil && search != nil
}

type fencedDispatchKey struct{}

// WithFencedDispatch opts a cloud worker into database-owned attempt accounting.
func WithFencedDispatch(ctx context.Context) context.Context {
	return context.WithValue(ctx, fencedDispatchKey{}, true)
}
func FencedDispatch(ctx context.Context) bool {
	enabled, _ := ctx.Value(fencedDispatchKey{}).(bool)
	return enabled
}
