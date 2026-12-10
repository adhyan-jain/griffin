package bedrock

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/aws/signer/v4"
	awsconfig "github.com/aws/aws-sdk-go-v2/config"
	runtime "github.com/aws/aws-sdk-go-v2/service/bedrockruntime"
	"github.com/aws/aws-sdk-go-v2/service/bedrockruntime/document"
	"github.com/aws/aws-sdk-go-v2/service/bedrockruntime/types"
	"github.com/google/uuid"
	"github.com/griffin/core/internal/domain"
	"github.com/griffin/core/internal/inference"
	"github.com/griffin/core/internal/provider/gemini"
)

// AgentPayload is the text and typed tool conversation sent to Bedrock.
// Images, streaming, and non-tool structured output are deliberately rejected.
type AgentPayload struct {
	System   string                `json:"system"`
	Contents []gemini.Content      `json:"contents"`
	Tools    []gemini.FunctionDecl `json:"tools,omitempty"`
}

type ToolCounter interface {
	Count(context.Context, AgentPayload) (int64, error)
}

// AgentAdapter implements the existing agent's typed function-call contract over Converse.
// Counter must return an exact count or a strict upper bound of the model's input. Runtime
// CountTokens is not a safe fallback when the selected model is only available via a cross-region profile.
type AgentAdapter struct {
	Client          API
	ModelID, Effort string
	Counter         ToolCounter
}

// NewAgentAdapter loads the AWS credential chain and wires a single-attempt
// Converse client plus the exact-model Mantle token counter. Credentials resolve
// lazily on first call, so startup does not make a network request.
func NewAgentAdapter(ctx context.Context, region, modelID, countModelID, effort string) (*AgentAdapter, error) {
	if strings.TrimSpace(region) == "" || modelID == "" || (effort != "" && effort != "medium") {
		return nil, domain.ErrValidation
	}
	cfg, err := awsconfig.LoadDefaultConfig(ctx, awsconfig.WithRegion(region))
	if err != nil {
		return nil, err
	}
	client := runtime.NewFromConfig(cfg, func(o *runtime.Options) { o.Retryer = aws.NopRetryer{} })
	// Models without a CountTokens API (Nova 2) get a strict upper bound; Claude models on the Mantle
	// endpoint keep their exact counter.
	var counter ToolCounter = PayloadByteCounter{}
	if countModelID != "" {
		counter = &MantleCounter{Credentials: cfg.Credentials, Region: cfg.Region, ModelID: countModelID}
	}
	return &AgentAdapter{Client: client, ModelID: modelID, Effort: effort, Counter: counter}, nil
}

// providerOverheadTokens covers text the provider adds itself: a canary measured 927 input tokens for a
// 310-byte payload with one tiny tool, so Nova injects roughly 800 tokens of tool-use prompt. The margin
// is deliberately generous; the gateway rejects any call whose reported input exceeds the bound.
const providerOverheadTokens = 4000

// PayloadByteCounter bounds input tokens by the request's JSON size plus providerOverheadTokens. A token
// is never shorter than one byte, so this over-reserves (roughly 3-4x for English) but should not
// under-reserve; settlement uses the provider's reported usage. It exists because Nova 2 has no
// CountTokens operation.
type PayloadByteCounter struct{}

func (PayloadByteCounter) Count(_ context.Context, p AgentPayload) (int64, error) {
	data, err := json.Marshal(p)
	if err != nil {
		return 0, err
	}
	return int64(len(data)) + providerOverheadTokens, nil
}

const bedrockReasoningKey = "bedrock_reasoning"

type reasoningItem struct {
	Type      string `json:"type"`
	Text      string `json:"text,omitempty"`
	Signature string `json:"signature,omitempty"`
	Redacted  []byte `json:"redacted,omitempty"`
}

func (a *AgentAdapter) input(p AgentPayload, maxOutput int64) (*runtime.ConverseInput, error) {
	if a == nil || a.Client == nil || a.ModelID == "" || maxOutput <= 0 || maxOutput > int64(^uint32(0)>>1) || len(p.Contents) == 0 {
		return nil, domain.ErrValidation
	}
	input := &runtime.ConverseInput{ModelId: aws.String(a.ModelID), InferenceConfig: &types.InferenceConfiguration{MaxTokens: aws.Int32(int32(maxOutput))}}
	if a.Effort != "" {
		if a.Effort != "medium" {
			return nil, domain.ErrValidation
		}
		input.OutputConfig = &types.OutputConfig{Effort: aws.String(a.Effort)}
	}
	if strings.TrimSpace(p.System) != "" {
		input.System = []types.SystemContentBlock{&types.SystemContentBlockMemberText{Value: p.System}}
	}
	for _, c := range p.Contents {
		roleName := c.Role
		if roleName == "model" { // the agent loop stores the model's own turns with Gemini's role name
			roleName = "assistant"
		}
		role := types.ConversationRole(roleName)
		if role != types.ConversationRoleUser && role != types.ConversationRoleAssistant {
			return nil, domain.ErrValidation
		}
		m := types.Message{Role: role}
		for _, part := range c.Parts {
			switch {
			case part.ProviderData[bedrockReasoningKey] != nil:
				var items []reasoningItem
				if err := json.Unmarshal(part.ProviderData[bedrockReasoningKey], &items); err != nil || len(items) == 0 {
					return nil, domain.ErrValidation
				}
				for _, item := range items {
					switch item.Type {
					case "reasoningText":
						if item.Text == "" || item.Signature == "" {
							return nil, domain.ErrValidation
						}
						m.Content = append(m.Content, &types.ContentBlockMemberReasoningContent{Value: &types.ReasoningContentBlockMemberReasoningText{Value: types.ReasoningTextBlock{Text: aws.String(item.Text), Signature: aws.String(item.Signature)}}})
					case "redactedContent":
						if len(item.Redacted) == 0 {
							return nil, domain.ErrValidation
						}
						m.Content = append(m.Content, &types.ContentBlockMemberReasoningContent{Value: &types.ReasoningContentBlockMemberRedactedContent{Value: item.Redacted}})
					default:
						return nil, domain.ErrValidation
					}
				}
			case part.Text != "":
				m.Content = append(m.Content, &types.ContentBlockMemberText{Value: part.Text})
			case part.FunctionCall != nil:
				call := part.FunctionCall
				if role != types.ConversationRoleAssistant || call.ID == "" || call.Name == "" {
					return nil, domain.ErrValidation
				}
				args := call.Args
				if args == nil {
					args = map[string]any{}
				}
				m.Content = append(m.Content, &types.ContentBlockMemberToolUse{Value: types.ToolUseBlock{
					ToolUseId: aws.String(call.ID), Name: aws.String(call.Name),
					Input: document.NewLazyDocument(args),
				}})
			case part.FunctionResponse != nil:
				response := part.FunctionResponse
				if role != types.ConversationRoleUser || response.ID == "" || response.Name == "" {
					return nil, domain.ErrValidation
				}
				m.Content = append(m.Content, &types.ContentBlockMemberToolResult{Value: types.ToolResultBlock{
					ToolUseId: aws.String(response.ID),
					Content:   []types.ToolResultContentBlock{&types.ToolResultContentBlockMemberJson{Value: document.NewLazyDocument(response.Response)}},
				}})
			default:
				return nil, domain.ErrValidation
			}
		}
		if len(m.Content) == 0 {
			return nil, domain.ErrValidation
		}
		input.Messages = append(input.Messages, m)
	}
	if len(p.Tools) > 0 {
		tools := make([]types.Tool, 0, len(p.Tools))
		for _, decl := range p.Tools {
			if decl.Name == "" || decl.Description == "" {
				return nil, domain.ErrValidation
			}
			schema := decl.Parameters
			if schema == nil {
				schema = map[string]any{"type": "object", "properties": map[string]any{}}
			}
			tools = append(tools, &types.ToolMemberToolSpec{Value: types.ToolSpecification{
				Name: aws.String(decl.Name), Description: aws.String(decl.Description),
				InputSchema: &types.ToolInputSchemaMemberJson{Value: document.NewLazyDocument(schema)},
			}})
		}
		input.ToolConfig = &types.ToolConfiguration{Tools: tools, ToolChoice: &types.ToolChoiceMemberAuto{Value: types.AutoToolChoice{}}}
	}
	return input, nil
}

func (a *AgentAdapter) InputTokenBound(ctx context.Context, r inference.Request) (int64, error) {
	if a == nil || a.Counter == nil || !json.Valid(r.Payload) {
		return 0, errors.New("bedrock exact token counter is unavailable")
	}
	var p AgentPayload
	dec := json.NewDecoder(bytes.NewReader(r.Payload))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&p); err != nil {
		return 0, domain.ErrValidation
	}
	if _, err := a.input(p, r.MaxOutputTokens); err != nil {
		return 0, err
	}
	return a.Counter.Count(ctx, p)
}

func (a *AgentAdapter) Invoke(ctx context.Context, r inference.Request) (inference.Result, error) {
	if !json.Valid(r.Payload) {
		return inference.Result{}, domain.ErrValidation
	}
	var p AgentPayload
	dec := json.NewDecoder(bytes.NewReader(r.Payload))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&p); err != nil {
		return inference.Result{}, domain.ErrValidation
	}
	input, err := a.input(p, r.MaxOutputTokens)
	if err != nil {
		return inference.Result{}, err
	}
	response, err := a.Client.Converse(ctx, input, noRetries)
	if err != nil {
		return inference.Result{}, err
	}
	if response == nil {
		return inference.Result{}, errors.New("bedrock returned no response")
	}
	out := inference.Result{}
	if usage := response.Usage; usage != nil && usage.InputTokens != nil && usage.OutputTokens != nil {
		if aws.ToInt32(usage.CacheReadInputTokens) > 0 || aws.ToInt32(usage.CacheWriteInputTokens) > 0 {
			return out, errors.New("unexpected cache billing requires reconciliation")
		}
		out.InputTokens, out.OutputTokens = int64(*usage.InputTokens), int64(*usage.OutputTokens)
		out.UsageKnown = out.InputTokens >= 0 && out.OutputTokens >= 0
	}
	message, ok := response.Output.(*types.ConverseOutputMemberMessage)
	if !ok {
		return out, errors.New("bedrock returned no message")
	}
	reply := gemini.ToolReply{Raw: gemini.Content{Role: "model"}}
	var textParts []string
	for _, block := range message.Value.Content {
		switch b := block.(type) {
		case *types.ContentBlockMemberText:
			textParts = append(textParts, b.Value)
			reply.Raw.Parts = append(reply.Raw.Parts, gemini.Part{Text: b.Value})
		case *types.ContentBlockMemberToolUse:
			var args map[string]any
			if b.Value.Input == nil || b.Value.Input.UnmarshalSmithyDocument(&args) != nil || args == nil {
				return out, errors.New("bedrock returned invalid tool arguments")
			}
			call := gemini.FunctionCall{ID: aws.ToString(b.Value.ToolUseId), Name: aws.ToString(b.Value.Name), Args: args}
			if call.ID == "" || call.Name == "" {
				return out, errors.New("bedrock returned an incomplete tool call")
			}
			reply.Calls = append(reply.Calls, call)
			reply.Raw.Parts = append(reply.Raw.Parts, gemini.Part{FunctionCall: &call})
		case *types.ContentBlockMemberReasoningContent:
			item := reasoningItem{}
			switch reasoning := b.Value.(type) {
			case *types.ReasoningContentBlockMemberReasoningText:
				item = reasoningItem{Type: "reasoningText", Text: aws.ToString(reasoning.Value.Text), Signature: aws.ToString(reasoning.Value.Signature)}
			case *types.ReasoningContentBlockMemberRedactedContent:
				item = reasoningItem{Type: "redactedContent", Redacted: reasoning.Value}
			default:
				return out, errors.New("bedrock returned unsupported reasoning content")
			}
			data, err := json.Marshal([]reasoningItem{item})
			if err != nil {
				return out, err
			}
			reply.Raw.Parts = append(reply.Raw.Parts, gemini.Part{ProviderData: map[string]json.RawMessage{bedrockReasoningKey: data}})
		default:
			return out, errors.New("bedrock returned unsupported content")
		}
	}
	reply.Text = strings.TrimSpace(strings.Join(textParts, "\n"))
	if reply.Text == "" && len(reply.Calls) == 0 {
		return out, errors.New("bedrock returned empty output")
	}
	if response.StopReason != types.StopReasonEndTurn && response.StopReason != types.StopReasonStopSequence && !(response.StopReason == types.StopReasonToolUse && len(reply.Calls) > 0) {
		return out, fmt.Errorf("bedrock response not complete: %s", response.StopReason)
	}
	out.Output, err = json.Marshal(reply)
	return out, err
}

var _ inference.Provider = (*AgentAdapter)(nil)

// MantleCounter uses the model's own uncharged CountTokens endpoint. It signs with the
// separate bedrock-mantle service name and rejects errors rather than estimating.
type MantleCounter struct {
	Credentials aws.CredentialsProvider
	Region      string
	ModelID     string
	HTTP        *http.Client
}

func (c *MantleCounter) Count(ctx context.Context, p AgentPayload) (int64, error) {
	if c == nil || c.Credentials == nil || c.Region == "" || c.ModelID == "" {
		return 0, errors.New("bedrock-mantle token counter is not configured")
	}
	body, err := mantleCountPayload(c.ModelID, p)
	if err != nil {
		return 0, err
	}
	endpoint := "https://bedrock-mantle." + c.Region + ".api.aws/anthropic/v1/messages/count_tokens"
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(body))
	if err != nil {
		return 0, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("anthropic-version", "2023-06-01")
	creds, err := c.Credentials.Retrieve(ctx)
	if err != nil {
		return 0, fmt.Errorf("load Bedrock credentials: %w", err)
	}
	hash := sha256.Sum256(body)
	if err := v4.NewSigner().SignHTTP(ctx, creds, req, hex.EncodeToString(hash[:]), "bedrock-mantle", c.Region, time.Now()); err != nil {
		return 0, fmt.Errorf("sign Bedrock token count: %w", err)
	}
	hc := c.HTTP
	if hc == nil {
		hc = &http.Client{Timeout: 15 * time.Second}
	}
	resp, err := hc.Do(req)
	if err != nil {
		return 0, fmt.Errorf("Bedrock token count request failed: %w", err)
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return 0, err
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return 0, fmt.Errorf("Bedrock token count HTTP %d", resp.StatusCode)
	}
	var result struct {
		InputTokens int64 `json:"input_tokens"`
	}
	if err := json.Unmarshal(data, &result); err != nil || result.InputTokens <= 0 {
		return 0, errors.New("Bedrock returned no valid input token count")
	}
	return result.InputTokens, nil
}

func mantleCountPayload(model string, p AgentPayload) ([]byte, error) {
	type block map[string]any
	messages := make([]map[string]any, 0, len(p.Contents))
	for _, content := range p.Contents {
		role := content.Role
		if role == "model" {
			role = "assistant"
		}
		if role != "user" && role != "assistant" {
			return nil, domain.ErrValidation
		}
		blocks := make([]block, 0, len(content.Parts))
		for _, part := range content.Parts {
			switch {
			case part.ProviderData[bedrockReasoningKey] != nil:
				var items []reasoningItem
				if err := json.Unmarshal(part.ProviderData[bedrockReasoningKey], &items); err != nil {
					return nil, domain.ErrValidation
				}
				for _, item := range items {
					switch item.Type {
					case "reasoningText":
						blocks = append(blocks, block{"type": "thinking", "thinking": item.Text, "signature": item.Signature})
					case "redactedContent":
						blocks = append(blocks, block{"type": "redacted_thinking", "data": item.Redacted})
					default:
						return nil, domain.ErrValidation
					}
				}
			case part.Text != "":
				blocks = append(blocks, block{"type": "text", "text": part.Text})
			case part.FunctionCall != nil:
				c := part.FunctionCall
				if c.ID == "" || c.Name == "" {
					return nil, domain.ErrValidation
				}
				blocks = append(blocks, block{"type": "tool_use", "id": c.ID, "name": c.Name, "input": c.Args})
			case part.FunctionResponse != nil:
				r := part.FunctionResponse
				if r.ID == "" || r.Name == "" {
					return nil, domain.ErrValidation
				}
				encoded, _ := json.Marshal(r.Response)
				blocks = append(blocks, block{"type": "tool_result", "tool_use_id": r.ID, "content": string(encoded)})
			default:
				return nil, domain.ErrValidation
			}
		}
		if len(blocks) == 0 {
			return nil, domain.ErrValidation
		}
		messages = append(messages, map[string]any{"role": role, "content": blocks})
	}
	tools := make([]map[string]any, 0, len(p.Tools))
	for _, tool := range p.Tools {
		if tool.Name == "" || tool.Description == "" {
			return nil, domain.ErrValidation
		}
		schema := tool.Parameters
		if schema == nil {
			schema = map[string]any{"type": "object", "properties": map[string]any{}}
		}
		tools = append(tools, map[string]any{"name": tool.Name, "description": tool.Description, "input_schema": schema})
	}
	request := map[string]any{"model": model, "messages": messages}
	if p.System != "" {
		request["system"] = p.System
	}
	if len(tools) > 0 {
		request["tools"] = tools
	}
	return json.Marshal(request)
}

// AgentModel runs every chat/tool round through the per-owner reservation gateway.
type AgentModel struct {
	Gateway         *inference.Gateway
	Model           string
	MaxOutputTokens int64
}

func (m AgentModel) Generate(ctx context.Context, system string, contents []gemini.Content, decls []gemini.FunctionDecl) (gemini.ToolReply, error) {
	identity, ok := inference.IdentityFrom(ctx)
	if !ok {
		return gemini.ToolReply{}, errors.New("Bedrock call has no owner/invocation identity")
	}
	maxOutput := m.MaxOutputTokens
	if maxOutput <= 0 {
		maxOutput = 1500
	}
	payload, err := json.Marshal(AgentPayload{System: system, Contents: contents, Tools: decls})
	if err != nil {
		return gemini.ToolReply{}, err
	}
	invocationID := identity.InvocationID
	if identity.ScopeID != uuid.Nil {
		invocationID = inference.StableInvocationID(identity.ScopeID, payload)
	}
	result, err := m.Gateway.Run(ctx, inference.Request{Owner: identity.Owner, InvocationID: invocationID, Model: m.Model, Payload: payload, MaxOutputTokens: maxOutput})
	if err != nil {
		return gemini.ToolReply{}, err
	}
	var reply gemini.ToolReply
	if err := json.Unmarshal(result.Output, &reply); err != nil {
		return gemini.ToolReply{}, fmt.Errorf("decode Bedrock agent reply: %w", err)
	}
	if len(reply.Calls) > 0 {
		for i := range reply.Calls {
			if reply.Calls[i].ID == "" {
				return gemini.ToolReply{}, errors.New("Bedrock tool call is missing its id")
			}
		}
	}
	return reply, nil
}

var _ interface {
	Generate(context.Context, string, []gemini.Content, []gemini.FunctionDecl) (gemini.ToolReply, error)
} = AgentModel{}
