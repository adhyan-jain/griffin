// Package bedrock provides a counted, bounded text-only Converse adapter.
// It is not registered in production until its model/profile binding is qualified.
package bedrock

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/aws/aws-sdk-go-v2/aws"
	runtime "github.com/aws/aws-sdk-go-v2/service/bedrockruntime"
	"github.com/aws/aws-sdk-go-v2/service/bedrockruntime/types"
	"github.com/griffin/core/internal/domain"
	"github.com/griffin/core/internal/inference"
	"math"
	"strings"
)

type API interface {
	CountTokens(context.Context, *runtime.CountTokensInput, ...func(*runtime.Options)) (*runtime.CountTokensOutput, error)
	Converse(context.Context, *runtime.ConverseInput, ...func(*runtime.Options)) (*runtime.ConverseOutput, error)
}

// CountModelID is the foundation model matching ModelID's qualified inference
// profile. CountTokens may not accept the cross-region profile itself.
type Adapter struct {
	Client                        API
	ModelID, CountModelID, Effort string
}
type Payload struct {
	System   string    `json:"system,omitempty"`
	Messages []Message `json:"messages"`
}
type Message struct {
	Role string `json:"role"`
	Text string `json:"text"`
}

func (a *Adapter) request(r inference.Request) (*runtime.ConverseInput, error) {
	if a.Client == nil || a.ModelID == "" || a.CountModelID == "" || r.MaxOutputTokens <= 0 || r.MaxOutputTokens > math.MaxInt32 {
		return nil, domain.ErrValidation
	}
	var payload Payload
	decoder := json.NewDecoder(bytes.NewReader(r.Payload))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&payload); err != nil {
		return nil, domain.ErrValidation
	}
	if !json.Valid(r.Payload) || len(payload.Messages) == 0 {
		return nil, domain.ErrValidation
	}
	input := &runtime.ConverseInput{ModelId: aws.String(a.ModelID), InferenceConfig: &types.InferenceConfiguration{MaxTokens: aws.Int32(int32(r.MaxOutputTokens))}}
	if a.Effort != "" {
		if a.Effort != "medium" && a.Effort != "low" {
			return nil, domain.ErrValidation
		}
		input.OutputConfig = &types.OutputConfig{Effort: aws.String(a.Effort)}
	}
	for _, message := range payload.Messages {
		if (message.Role != "user" && message.Role != "assistant") || strings.TrimSpace(message.Text) == "" {
			return nil, domain.ErrValidation
		}
		input.Messages = append(input.Messages, types.Message{Role: types.ConversationRole(message.Role), Content: []types.ContentBlock{&types.ContentBlockMemberText{Value: message.Text}}})
	}
	if payload.System != "" {
		input.System = []types.SystemContentBlock{&types.SystemContentBlockMemberText{Value: payload.System}}
	}
	return input, nil
}
func noRetries(options *runtime.Options) { options.Retryer = aws.NopRetryer{} }

// InputTokenBound makes only the uncharged CountTokens request. Denial or lack
// of model support fails before any inference reservation or paid dispatch.
func (a *Adapter) InputTokenBound(ctx context.Context, r inference.Request) (int64, error) {
	input, err := a.request(r)
	if err != nil {
		return 0, err
	}
	result, err := a.Client.CountTokens(ctx, &runtime.CountTokensInput{ModelId: aws.String(a.CountModelID), Input: &types.CountTokensInputMemberConverse{Value: types.ConverseTokensRequest{Messages: input.Messages, System: input.System}}}, noRetries)
	if err != nil {
		return 0, fmt.Errorf("bedrock token counting unavailable: %w", err)
	}
	if result == nil || result.InputTokens == nil || *result.InputTokens < 0 {
		return 0, errors.New("bedrock returned no valid token count")
	}
	return int64(*result.InputTokens), nil
}

func (a *Adapter) Invoke(ctx context.Context, r inference.Request) (inference.Result, error) {
	input, err := a.request(r)
	if err != nil {
		return inference.Result{}, err
	}
	// One reservation funds one attempt. SDK retries could cause unaccounted
	// duplicate billing after an ambiguous response, so they are disabled.
	response, err := a.Client.Converse(ctx, input, noRetries)
	if err != nil {
		return inference.Result{}, err
	}
	if response == nil {
		return inference.Result{}, errors.New("bedrock returned no response")
	}
	result := inference.Result{}
	if usage := response.Usage; usage != nil && usage.InputTokens != nil && usage.OutputTokens != nil {
		if aws.ToInt32(usage.CacheReadInputTokens) > 0 || aws.ToInt32(usage.CacheWriteInputTokens) > 0 {
			return result, errors.New("unexpected cache billing requires reconciliation")
		}
		result.InputTokens = int64(*usage.InputTokens)
		result.OutputTokens = int64(*usage.OutputTokens)
		result.UsageKnown = result.InputTokens >= 0 && result.OutputTokens >= 0
	}
	message, ok := response.Output.(*types.ConverseOutputMemberMessage)
	if !ok {
		return result, errors.New("bedrock returned no text message")
	}
	var text []string
	for _, block := range message.Value.Content {
		value, ok := block.(*types.ContentBlockMemberText)
		if !ok {
			return result, errors.New("bedrock non-text output is not enabled for this adapter")
		}
		text = append(text, value.Value)
	}
	reply := strings.TrimSpace(strings.Join(text, "\n"))
	if reply == "" {
		return result, errors.New("bedrock returned empty text")
	}
	result.Output, _ = json.Marshal(map[string]string{"response": reply, "stop_reason": string(response.StopReason)})
	if response.StopReason != types.StopReasonEndTurn && response.StopReason != types.StopReasonStopSequence {
		return result, fmt.Errorf("bedrock response not complete: %s", response.StopReason)
	}
	return result, nil
}

var _ inference.Provider = (*Adapter)(nil)
