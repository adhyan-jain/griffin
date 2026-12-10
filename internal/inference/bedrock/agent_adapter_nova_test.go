package bedrock

import (
	"context"
	"encoding/json"
	"testing"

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
