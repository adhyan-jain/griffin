package bedrock

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/aws/aws-sdk-go-v2/service/bedrockruntime/types"
	"github.com/stretchr/testify/require"

	"github.com/griffin/core/internal/provider/gemini"
)

type apiStub struct{ API }

func TestPayloadByteCounterIsAtLeastTheTextSize(t *testing.T) {
	p := AgentPayload{System: "be brief", Contents: []gemini.Content{{Role: "user", Parts: []gemini.Part{{Text: "héllo wörld"}}}}}
	n, err := PayloadByteCounter{}.Count(context.Background(), p)
	require.NoError(t, err)
	raw, _ := json.Marshal(p)
	require.EqualValues(t, int64(len(raw))+providerOverheadTokens, n)
	require.Greater(t, n, int64(len("be brief")+len("héllo wörld")))
}

func TestAgentInputOmitsEffortForNova(t *testing.T) {
	a := &AgentAdapter{Client: apiStub{}, ModelID: "global.amazon.nova-2-lite-v1:0"}
	in, err := a.input(AgentPayload{Contents: []gemini.Content{{Role: "user", Parts: []gemini.Part{{Text: "hi"}}}}}, 100)
	require.NoError(t, err)
	require.Nil(t, in.OutputConfig)
}

func TestAgentInputAcceptsModelRoleToolRound(t *testing.T) {
	a := &AgentAdapter{Client: apiStub{}, ModelID: "global.amazon.nova-2-lite-v1:0"}
	call := gemini.FunctionCall{ID: "t1", Name: "daily_brief", Args: map[string]any{}}
	in, err := a.input(AgentPayload{Contents: []gemini.Content{
		{Role: "user", Parts: []gemini.Part{{Text: "whats on my plate today"}}},
		{Role: "model", Parts: []gemini.Part{{FunctionCall: &call}}},
		{Role: "user", Parts: []gemini.Part{{FunctionResponse: &gemini.FunctionResponse{ID: "t1", Name: "daily_brief", Response: map[string]any{"result": "ok"}}}}},
	}}, 100)
	require.NoError(t, err)
	require.Len(t, in.Messages, 3)
	require.Equal(t, "assistant", string(in.Messages[1].Role))
	tu, ok := in.Messages[1].Content[0].(*types.ContentBlockMemberToolUse)
	require.True(t, ok)
	require.Empty(t, tu.Value.Type)
}
