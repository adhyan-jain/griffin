package localllm

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/griffin/core/internal/domain"
)

func TestOllamaClient_FormatJSONValidatesSchemaAndComputesTelemetry(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, "/api/generate", r.URL.Path)
		_ = json.NewEncoder(w).Encode(map[string]any{
			"response":          `{"company":"Acme","role":"Backend Engineer"}`,
			"prompt_eval_count": 40,
			"eval_count":        15,
		})
	}))
	defer srv.Close()

	client := NewClient(srv.URL, "qwen3:8b")
	client.SampleGPU = func(context.Context) (GPUSample, bool) {
		return GPUSample{VRAMUsedMB: 4820, PowerW: 45.0}, true
	}

	res, err := client.Run(context.Background(), &domain.LocalLLMAction{
		Op:    domain.LocalLLMFormatJSON,
		Input: "Acme is hiring a Backend Engineer",
		Schema: map[string]any{
			"type":     "object",
			"required": []string{"company", "role"},
			"properties": map[string]any{
				"company": map[string]any{"type": "string"},
				"role":    map[string]any{"type": "string"},
			},
		},
	})
	require.NoError(t, err)
	assert.Equal(t, `{"company":"Acme","role":"Backend Engineer"}`, res.Output)
	assert.Equal(t, 40, res.InputTokens)
	assert.Equal(t, 15, res.OutputTokens)
	require.NotNil(t, res.VRAMPeakMB)
	assert.Equal(t, 4820, *res.VRAMPeakMB)
	require.NotNil(t, res.FLOPsEst)
	assert.InDelta(t, 2.0*8e9*55.0, *res.FLOPsEst, 1.0)
}

func TestOllamaClient_FormatJSONRejectsInvalidSchema(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{
			"response":          `{"company":"Acme"}`,
			"prompt_eval_count": 20,
			"eval_count":        10,
		})
	}))
	defer srv.Close()

	client := NewClient(srv.URL, "qwen3:8b")
	client.SampleGPU = nil

	_, err := client.Run(context.Background(), &domain.LocalLLMAction{
		Op:    domain.LocalLLMFormatJSON,
		Input: "Acme",
		Schema: map[string]any{
			"type":     "object",
			"required": []string{"company", "role"},
		},
	})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "missing required field \"role\"")
}
