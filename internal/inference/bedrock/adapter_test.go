package bedrock

import (
	"context"
	"encoding/json"
	"github.com/aws/aws-sdk-go-v2/aws"
	runtime "github.com/aws/aws-sdk-go-v2/service/bedrockruntime"
	"github.com/griffin/core/internal/inference"
	"github.com/stretchr/testify/require"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
)

func fixtureClient(server *httptest.Server) *runtime.Client {
	config := aws.Config{Region: "ap-south-1", Credentials: aws.CredentialsProviderFunc(func(context.Context) (aws.Credentials, error) {
		return aws.Credentials{AccessKeyID: "synthetic", SecretAccessKey: "synthetic"}, nil
	})}
	return runtime.NewFromConfig(config, func(options *runtime.Options) { options.BaseEndpoint = aws.String(server.URL) })
}
func TestCountAndConverseUseSameInputAndBoundOutput(t *testing.T) {
	var counted, invoked map[string]any
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		require.NotEmpty(t, r.Header.Get("Authorization"))
		w.Header().Set("Content-Type", "application/json")
		raw, _ := io.ReadAll(r.Body)
		var body map[string]any
		require.NoError(t, json.Unmarshal(raw, &body))
		if strings.HasSuffix(r.URL.Path, "count-tokens") {
			counted = body["input"].(map[string]any)["converse"].(map[string]any)
			io.WriteString(w, `{"inputTokens":12}`)
			return
		}
		invoked = body
		io.WriteString(w, `{"output":{"message":{"role":"assistant","content":[{"text":"hello"}]}},"stopReason":"end_turn","usage":{"inputTokens":12,"outputTokens":4,"totalTokens":16},"metrics":{"latencyMs":1}}`)
	}))
	defer server.Close()
	adapter := Adapter{Client: fixtureClient(server), ModelID: "qualified-profile", CountModelID: "qualified-base", Effort: "medium"}
	request := inference.Request{Payload: json.RawMessage(`{"system":"trusted system","messages":[{"role":"user","text":"synthetic input"}]}`), MaxOutputTokens: 20}
	count, err := adapter.InputTokenBound(context.Background(), request)
	require.NoError(t, err)
	require.EqualValues(t, 12, count)
	result, err := adapter.Invoke(context.Background(), request)
	require.NoError(t, err)
	require.True(t, result.UsageKnown)
	require.EqualValues(t, 12, result.InputTokens)
	require.EqualValues(t, 4, result.OutputTokens)
	require.Equal(t, counted["messages"], invoked["messages"])
	require.Equal(t, counted["system"], invoked["system"])
	require.EqualValues(t, 20, invoked["inferenceConfig"].(map[string]any)["maxTokens"])
	require.Equal(t, "medium", invoked["outputConfig"].(map[string]any)["effort"])
}
func TestConverseDoesNotRetryAmbiguousFailure(t *testing.T) {
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(500)
		io.WriteString(w, `{"message":"synthetic failure"}`)
	}))
	defer server.Close()
	adapter := Adapter{Client: fixtureClient(server), ModelID: "profile", CountModelID: "base"}
	result, err := adapter.Invoke(context.Background(), inference.Request{Payload: json.RawMessage(`{"messages":[{"role":"user","text":"test"}]}`), MaxOutputTokens: 10})
	require.Error(t, err)
	require.False(t, result.UsageKnown)
	require.EqualValues(t, 1, calls.Load())
}
func TestUnknownFieldsAndUnsupportedCountingFailBeforeInference(t *testing.T) {
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		require.True(t, strings.HasSuffix(r.URL.Path, "count-tokens"))
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(403)
		io.WriteString(w, `{"message":"not allowed"}`)
	}))
	defer server.Close()
	adapter := Adapter{Client: fixtureClient(server), ModelID: "profile", CountModelID: "base"}
	request := inference.Request{Payload: json.RawMessage(`{"messages":[{"role":"user","text":"test"}],"tools":[{}]}`), MaxOutputTokens: 10}
	_, err := adapter.InputTokenBound(context.Background(), request)
	require.Error(t, err)
	require.Zero(t, calls.Load())
	request.Payload = json.RawMessage(`{"messages":[{"role":"user","text":"test"}]}`)
	_, err = adapter.InputTokenBound(context.Background(), request)
	require.Error(t, err)
	require.EqualValues(t, 1, calls.Load())
}

func TestTruncatedResponseIsNotSuccessfulCompletion(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		io.WriteString(w, `{"output":{"message":{"role":"assistant","content":[{"text":"partial"}]}},"stopReason":"max_tokens","usage":{"inputTokens":10,"outputTokens":20,"totalTokens":30}}`)
	}))
	defer server.Close()
	adapter := Adapter{Client: fixtureClient(server), ModelID: "profile", CountModelID: "base"}
	result, err := adapter.Invoke(context.Background(), inference.Request{Payload: json.RawMessage(`{"messages":[{"role":"user","text":"test"}]}`), MaxOutputTokens: 20})
	require.Error(t, err)
	require.True(t, result.UsageKnown, "partial output must still settle its known bill")
}
