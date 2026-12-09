package main

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/griffin/core/internal/agent"
	"github.com/griffin/core/internal/config"
	"github.com/griffin/core/internal/service"
)

func TestRegistryWithoutModelCredentials(t *testing.T) {
	engine := service.NewTaskEngine(nil, nil, nil)
	chat := buildChatAgent(&config.Config{}, nil, engine, nil, nil, nil, nil, nil, nil, chatExtras{}, nil)
	a, ok := chat.(*agent.Agent)
	require.True(t, ok)
	require.Nil(t, a.Model)
	require.NotEmpty(t, a.ToolList())
	_, err := a.Run(context.Background(), agent.Input{Origin: agent.OriginOwnerChat})
	require.Error(t, err)
}
