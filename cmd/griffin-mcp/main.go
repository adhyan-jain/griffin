// Command griffin-mcp is a stdio MCP server that gives a model task running on a laptop or EC2 (the Claude CLI, agy)
// the same typed tools JJ uses in chat. It forwards each call to the Griffin API as the host that holds the task.
//
//	GRIFFIN_API_URL     API origin, e.g. https://api.example.com
//	GRIFFIN_HOST_TOKEN  the host token
//	GRIFFIN_TASK_ID     the task this run belongs to (the host must hold its lease)
package main

import (
	"context"
	"fmt"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
)

func resolveToken() string {
	if tok := strings.TrimSpace(os.Getenv("GRIFFIN_HOST_TOKEN")); tok != "" {
		return tok
	}
	if tok := strings.TrimSpace(os.Getenv("GRIFFIN_WORKER_KEY")); tok != "" {
		return tok
	}
	file := strings.TrimSpace(os.Getenv("GRIFFIN_HOST_TOKEN_FILE"))
	if file == "" {
		if home, err := os.UserHomeDir(); err == nil {
			file = filepath.Join(home, ".griffin-host", "token")
		}
	}
	if file != "" {
		if strings.HasPrefix(file, "~/") {
			if home, err := os.UserHomeDir(); err == nil {
				file = filepath.Join(home, file[2:])
			}
		}
		if b, err := os.ReadFile(file); err == nil {
			return strings.TrimSpace(string(b))
		}
	}
	return ""
}

func main() {
	api := strings.TrimSpace(os.Getenv("GRIFFIN_API_URL"))
	tok := resolveToken()
	task := strings.TrimSpace(os.Getenv("GRIFFIN_TASK_ID"))
	if api == "" || tok == "" || task == "" {
		fmt.Fprintln(os.Stderr, "griffin-mcp: GRIFFIN_API_URL, token (GRIFFIN_HOST_TOKEN / GRIFFIN_HOST_TOKEN_FILE / GRIFFIN_WORKER_KEY) and GRIFFIN_TASK_ID are required")
		os.Exit(2)
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	isWorker := strings.TrimSpace(os.Getenv("GRIFFIN_WORKER_KEY")) != "" && strings.TrimSpace(os.Getenv("GRIFFIN_HOST_TOKEN")) == ""
	server := newServer(api, tok, task, isWorker)
	server.workerID = os.Getenv("GRIFFIN_TASK_WORKER_ID")
	server.generation = os.Getenv("GRIFFIN_CLAIM_GENERATION")
	if err := server.serve(ctx, os.Stdin, os.Stdout); err != nil {
		fmt.Fprintln(os.Stderr, "griffin-mcp:", err)
		os.Exit(1)
	}
}
