package main

import (
	"github.com/stretchr/testify/require"
	"os"
	"path/filepath"
	"testing"
)

func TestBoundaryRejectsSDKAndHTTPBypasses(t *testing.T) {
	root := t.TempDir()
	fixtures := map[string]string{
		"internal/newcaller/call.go":         `package caller; func run(){client.Converse(ctx,input)}`,
		"internal/newcaller/http.go":         `package caller; const endpoint="https://api.openai.com/v1/responses"`,
		"internal/newcaller/gemini.go":       `package caller; import "github.com/griffin/core/internal/provider/gemini"; var _ = gemini.New`,
		"internal/inference/adapter.go":      `package inference; func run(){client.Converse(ctx,input)}`,
		"internal/provider/gemini/client.go": `package gemini; const endpoint="https://generativelanguage.googleapis.com"`,
		"internal/agent/agent.go":            `package agent; import "github.com/griffin/core/internal/provider/gemini"; var _ = gemini.New`,
	}
	for name, content := range fixtures {
		path := filepath.Join(root, name)
		require.NoError(t, os.MkdirAll(filepath.Dir(path), 0755))
		require.NoError(t, os.WriteFile(path, []byte(content), 0600))
	}
	failures, err := violations(root)
	require.NoError(t, err)
	require.Len(t, failures, 3)
}
