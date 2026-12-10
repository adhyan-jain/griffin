package antigravity

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/griffin/core/internal/domain"
)

// createMockScript writes an executable bash script into a temporary directory.
func createMockScript(t *testing.T, content string) string {
	t.Helper()
	tmpDir := t.TempDir()
	scriptPath := filepath.Join(tmpDir, "mock_agy.sh")
	err := os.WriteFile(scriptPath, []byte("#!/bin/bash\n"+content), 0755)
	require.NoError(t, err)
	return scriptPath
}

func TestAntigravityExecutor_Success(t *testing.T) {
	script := createMockScript(t, `
echo '{"conversation_id":"conv-test-1","status":"SUCCESS","response":"Hello world","num_turns":1,"structured_output":{"greeting":"hello"},"usage":{"input_tokens":10,"output_tokens":5,"total_tokens":15}}'
exit 0
`)

	wsRoot := t.TempDir()
	exec, err := NewAntigravityExecutor(ExecutorConfig{
		BinaryPath:       script,
		WorkspaceRoot:    wsRoot,
		ExecutionTimeout: 5 * time.Second,
	})
	require.NoError(t, err)

	assert.Equal(t, "antigravity", exec.Name())

	healthy, hErr := exec.IsHealthy(context.Background())
	assert.NoError(t, hErr)
	assert.True(t, healthy)

	task := &domain.Task{
		ID:           uuid.New(),
		Title:        "Greeting Task",
		Goal:         "Say hello",
		InputPayload: json.RawMessage(`{"prompt":"Say hello"}`),
	}

	res, err := exec.Execute(context.Background(), task)
	require.NoError(t, err)
	require.NotNil(t, res)

	assert.Equal(t, "SUCCESS", res.Status)
	assert.Equal(t, "Hello world", res.TextOutput)
	assert.Equal(t, "conv-test-1", *res.ConversationID)
	assert.Equal(t, 15, res.Usage.TotalTokens)
	assert.Equal(t, 10, res.PromptTokens)
	assert.Equal(t, 5, res.CompletionTokens)

	var structOut map[string]string
	err = json.Unmarshal(res.Output, &structOut)
	require.NoError(t, err)
	assert.Equal(t, "hello", structOut["greeting"])
}

func TestAntigravityExecutor_ArgumentPassing(t *testing.T) {
	// Mock script dumps received arguments to stdout in a valid JSON response
	script := createMockScript(t, `
python3 -c '
import sys, json
args = " ".join(sys.argv[1:])
print(json.dumps({
    "conversation_id": "conv-arg-test",
    "status": "SUCCESS",
    "response": args,
    "usage": {}
}))
' "$@"
exit 0
`)

	wsRoot := t.TempDir()
	exec, err := NewAntigravityExecutor(ExecutorConfig{
		BinaryPath:       script,
		WorkspaceRoot:    wsRoot,
		ExecutionTimeout: 5 * time.Second,
	})
	require.NoError(t, err)

	task := &domain.Task{
		ID:    uuid.New(),
		Title: "Arg Test Task",
		Goal:  "Default Goal",
		InputPayload: json.RawMessage(`{
			"prompt": "Custom prompt text with special chars: \"quoted\" and $VAR",
			"conversation_id": "conv-continuation-uuid",
			"model": "gemini-2.5-pro",
			"json_schema": {"type":"object"}
		}`),
	}

	res, err := exec.Execute(context.Background(), task)
	require.NoError(t, err)
	require.NotNil(t, res)

	// Verify all arguments were passed as separate argv tokens
	assert.Contains(t, res.TextOutput, "Custom prompt text with special chars: \"quoted\" and $VAR")
	assert.Contains(t, res.TextOutput, "--output-format json")
	assert.Contains(t, res.TextOutput, "--disable-slash-commands")
	assert.Contains(t, res.TextOutput, "--conversation conv-continuation-uuid")
	assert.Contains(t, res.TextOutput, "--model gemini-2.5-pro")
	assert.Contains(t, res.TextOutput, "--json-schema {\"type\":\"object\"}")
}

func TestAntigravityExecutor_AuthFailure(t *testing.T) {
	script := createMockScript(t, `
echo "error: authentication required. Please run 'agy auth login'" >&2
exit 1
`)

	wsRoot := t.TempDir()
	exec, err := NewAntigravityExecutor(ExecutorConfig{
		BinaryPath:       script,
		WorkspaceRoot:    wsRoot,
		ExecutionTimeout: 5 * time.Second,
	})
	require.NoError(t, err)

	task := &domain.Task{
		ID:   uuid.New(),
		Goal: "Test Auth Error",
	}

	res, err := exec.Execute(context.Background(), task)
	assert.Error(t, err)
	assert.ErrorIs(t, err, ErrAuthenticationRequired)
	assert.False(t, res.Retryable, "Auth errors must not trigger retries")

	// Executor must be flagged unhealthy
	healthy, hErr := exec.IsHealthy(context.Background())
	assert.False(t, healthy)
	assert.ErrorIs(t, hErr, ErrAuthenticationRequired)
}

func TestAntigravityExecutor_QuotaCooldown(t *testing.T) {
	calls := filepath.Join(t.TempDir(), "calls")
	script := createMockScript(t, fmt.Sprintf(`
echo call >> %q
echo "error: Individual quota reached. Resets in 76h31m17s. AGY_ERROR: RESOURCE_EXHAUSTED (code 429)" >&2
exit 3
`, calls))
	exec, err := NewAntigravityExecutor(ExecutorConfig{BinaryPath: script, WorkspaceRoot: t.TempDir(), ExecutionTimeout: 5 * time.Second})
	require.NoError(t, err)
	task := &domain.Task{ID: uuid.New(), Goal: "synthetic quota check"}
	first, err := exec.Execute(context.Background(), task)
	require.ErrorIs(t, err, ErrRateLimitExceeded)
	require.Greater(t, first.RetryAfter, 76*time.Hour)
	before, err := os.ReadFile(calls)
	require.NoError(t, err)
	second, err := exec.Execute(context.Background(), task)
	require.ErrorIs(t, err, ErrRateLimitExceeded)
	require.Greater(t, second.RetryAfter, 76*time.Hour)
	after, err := os.ReadFile(calls)
	require.NoError(t, err)
	assert.Equal(t, string(before), string(after), "a quota cooldown must not spawn another AGY process")
	healthy, healthErr := exec.IsHealthy(context.Background())
	assert.False(t, healthy)
	assert.ErrorIs(t, healthErr, ErrRateLimitExceeded)
	exec.quotaUntil.Store(time.Now().Add(-time.Second).UnixNano())
	healthy, healthErr = exec.IsHealthy(context.Background())
	assert.True(t, healthy, "provider health should recover after the reset window")
	assert.NoError(t, healthErr)
}

func TestAntigravityExecutor_ProcessTimeoutAndKill(t *testing.T) {
	// Script traps SIGTERM and sleeps until hard killed by SIGKILL
	script := createMockScript(t, `
[ "$1" = "--version" ] && exit 0
trap '' TERM
sleep 30
exit 0
`)

	wsRoot := t.TempDir()
	exec, err := NewAntigravityExecutor(ExecutorConfig{
		BinaryPath:          script,
		WorkspaceRoot:       wsRoot,
		ExecutionTimeout:    100 * time.Millisecond,
		GracefulTermination: 100 * time.Millisecond,
	})
	require.NoError(t, err)

	task := &domain.Task{
		ID:   uuid.New(),
		Goal: "Timeout Task",
	}

	start := time.Now()
	res, err := exec.Execute(context.Background(), task)
	elapsed := time.Since(start)

	assert.Error(t, err)
	assert.ErrorIs(t, err, ErrProcessTimeout)
	require.NotNil(t, res)
	assert.Equal(t, "TIMED_OUT", res.Status)
	assert.True(t, res.Retryable, "Timeouts are retryable")
	assert.Less(t, elapsed, 2*time.Second, "Subprocess must be terminated quickly")
}

func TestAntigravityExecutor_ProcessCancellation(t *testing.T) {
	script := createMockScript(t, `
[ "$1" = "--version" ] && exit 0
sleep 30
exit 0
`)

	wsRoot := t.TempDir()
	exec, err := NewAntigravityExecutor(ExecutorConfig{
		BinaryPath:          script,
		WorkspaceRoot:       wsRoot,
		ExecutionTimeout:    10 * time.Second,
		GracefulTermination: 100 * time.Millisecond,
	})
	require.NoError(t, err)

	task := &domain.Task{
		ID:   uuid.New(),
		Goal: "Cancel Task",
	}

	ctx, cancel := context.WithCancel(context.Background())
	go func() {
		time.Sleep(50 * time.Millisecond)
		cancel()
	}()

	res, err := exec.Execute(ctx, task)
	assert.Error(t, err)
	assert.ErrorIs(t, err, ErrProcessCancelled)
	require.NotNil(t, res)
	assert.Equal(t, "CANCELLED", res.Status)
	assert.False(t, res.Retryable)
}

func TestAntigravityExecutor_BoundedConcurrency(t *testing.T) {
	// Concurrency = 1. Launch 2 executions concurrently.
	// Script records start and end timestamps into a shared log file to verify no overlap.
	logFile := filepath.Join(t.TempDir(), "execution.log")

	script := createMockScript(t, fmt.Sprintf(`
[ "$1" = "--version" ] && exit 0
echo "START $(date +%%s%%N)" >> "%s"
sleep 0.15
echo "END $(date +%%s%%N)" >> "%s"
echo '{"conversation_id":"c","status":"SUCCESS","response":"ok","usage":{}}'
exit 0
`, logFile, logFile))

	wsRoot := t.TempDir()
	exec, err := NewAntigravityExecutor(ExecutorConfig{
		BinaryPath:       script,
		WorkspaceRoot:    wsRoot,
		MaxConcurrent:    1,
		ExecutionTimeout: 5 * time.Second,
	})
	require.NoError(t, err)

	var wg sync.WaitGroup
	wg.Add(2)

	for i := 0; i < 2; i++ {
		go func(idx int) {
			defer wg.Done()
			task := &domain.Task{
				ID:   uuid.New(),
				Goal: fmt.Sprintf("Concurrent task %d", idx),
			}
			_, _ = exec.Execute(context.Background(), task)
		}(i)
	}

	wg.Wait()

	// Read log file lines
	content, err := os.ReadFile(logFile)
	require.NoError(t, err)

	lines := splitLines(string(content))
	require.Len(t, lines, 4, "Expected 2 starts and 2 ends")

	// Order must be START, END, START, END (strictly serialized)
	assert.Contains(t, lines[0], "START")
	assert.Contains(t, lines[1], "END")
	assert.Contains(t, lines[2], "START")
	assert.Contains(t, lines[3], "END")
}

func TestAntigravityExecutor_BinaryNotFound(t *testing.T) {
	wsRoot := t.TempDir()
	exec, err := NewAntigravityExecutor(ExecutorConfig{
		BinaryPath:    "/nonexistent/binary/path/to/agy",
		WorkspaceRoot: wsRoot,
	})
	require.NoError(t, err)

	healthy, hErr := exec.IsHealthy(context.Background())
	assert.False(t, healthy)
	assert.ErrorIs(t, hErr, ErrBinaryNotFound)

	task := &domain.Task{
		ID:   uuid.New(),
		Goal: "Missing Binary",
	}

	res, err := exec.Execute(context.Background(), task)
	assert.Error(t, err)
	assert.ErrorIs(t, err, ErrBinaryNotFound)
	require.NotNil(t, res)
	assert.False(t, res.Retryable)
}

func TestAntigravityLiveIntegration(t *testing.T) {
	if os.Getenv("GRIFFIN_ENABLE_LIVE_AGY_TEST") != "true" {
		t.Skip("Skipping live Antigravity CLI integration test (set GRIFFIN_ENABLE_LIVE_AGY_TEST=true to enable)")
	}

	binaryPath, err := exec.LookPath("agy")
	if err != nil {
		t.Skip("Antigravity binary 'agy' not found in PATH")
	}

	execInstance, err := NewAntigravityExecutor(ExecutorConfig{
		BinaryPath:       binaryPath,
		WorkspaceRoot:    t.TempDir(),
		ExecutionTimeout: 60 * time.Second,
	})
	require.NoError(t, err)

	task := &domain.Task{
		ID:    uuid.New(),
		Title: "Live Integration Probe",
		Goal:  "Answer in exactly one word: What is the capital of France?",
		InputPayload: json.RawMessage(`{
			"prompt": "Answer in exactly one word: What is the capital of France?",
			"json_schema": {
				"type": "object",
				"properties": {
					"city": {"type": "string"}
				},
				"required": ["city"]
			}
		}`),
	}

	res, err := execInstance.Execute(context.Background(), task)
	require.NoError(t, err)
	require.NotNil(t, res)
	assert.Equal(t, "SUCCESS", res.Status)
	assert.NotEmpty(t, res.Output)
	assert.NotNil(t, res.ConversationID)
}

func splitLines(s string) []string {
	var result []string
	var current []rune
	for _, r := range s {
		if r == '\n' {
			if len(current) > 0 {
				result = append(result, string(current))
				current = nil
			}
		} else {
			current = append(current, r)
		}
	}
	if len(current) > 0 {
		result = append(result, string(current))
	}
	return result
}

// argvRecorder is a fake agy that writes its arguments (one per line) to a file and answers normally.
func argvRecorder(t *testing.T) (script, argvFile string) {
	t.Helper()
	argvFile = filepath.Join(t.TempDir(), "argv.txt")
	script = createMockScript(t, fmt.Sprintf(`
printf '%%s\n' "$@" > %q
echo '{"conversation_id":"c","status":"SUCCESS","response":"ok","num_turns":1,"usage":{"input_tokens":1,"output_tokens":1,"total_tokens":2}}'
`, argvFile))
	return script, argvFile
}

func toolTask(mode string) *domain.Task {
	return &domain.Task{ID: uuid.New(), Title: "Research openings", Goal: "Find internships", InputPayload: json.RawMessage(`{"tool_mode":"` + mode + `"}`)}
}

func runRecorded(t *testing.T, cfg ExecutorConfig, task *domain.Task) (argv string) {
	t.Helper()
	script, file := argvRecorder(t)
	cfg.BinaryPath = script
	cfg.WorkspaceRoot = t.TempDir()
	cfg.ExecutionTimeout = 5 * time.Second
	e, err := NewAntigravityExecutor(cfg)
	require.NoError(t, err)
	res, err := e.Execute(context.Background(), task)
	require.NoError(t, err)
	require.Equal(t, "SUCCESS", res.Status)
	b, err := os.ReadFile(file)
	require.NoError(t, err)
	return string(b)
}

func TestToolTiers_OffByDefaultEveryTaskRunsTextOnly(t *testing.T) {
	for _, mode := range []string{"read", "act"} {
		argv := runRecorded(t, ExecutorConfig{ReadArgs: []string{"--mode", "plan", "--sandbox"}, ActArgs: []string{"--mode", "accept-edits"}}, toolTask(mode))
		assert.NotContains(t, argv, "--mode", "tools disabled: %s must run text-only", mode)
		assert.NotContains(t, argv, "--sandbox")
		assert.Contains(t, argv, "You have NO tools", "text-only preamble must be used")
	}
}

func TestToolTiers_ReadAndActGetTheirOwnFlagsAndPreamble(t *testing.T) {
	cfg := ExecutorConfig{ToolsEnabled: true, ReadArgs: []string{"--mode", "plan", "--sandbox"}, ActArgs: []string{"--mode", "accept-edits", "--sandbox"}}

	read := runRecorded(t, cfg, toolTask("read"))
	assert.Contains(t, read, "--mode\nplan\n--sandbox")
	assert.Contains(t, read, "READ-ONLY")
	assert.NotContains(t, read, "accept-edits")

	act := runRecorded(t, cfg, toolTask("act"))
	assert.Contains(t, act, "--mode\naccept-edits\n--sandbox")
	assert.Contains(t, act, "approved this specific task")

	none := runRecorded(t, cfg, toolTask("none"))
	assert.NotContains(t, none, "--mode")
	assert.Contains(t, none, "You have NO tools")
}

func TestToolTiers_ChatNeverGetsTools(t *testing.T) {
	cfg := ExecutorConfig{ToolsEnabled: true, ReadArgs: []string{"--sandbox"}, ActArgs: []string{"--sandbox"}}
	task := &domain.Task{ID: uuid.New(), Title: "chat", Goal: "hi", InputPayload: json.RawMessage(`{"kind":"chat","prompt":"hi","tool_mode":"act"}`)}
	argv := runRecorded(t, cfg, task)
	assert.NotContains(t, argv, "--sandbox")
}

func TestToolTiers_NeverAllowPermissionBypass(t *testing.T) {
	for _, bad := range []string{"--dangerously-skip-permissions", "-p", "--print", "--prompt", "--remote-control", "--dangerously-skip-permissions=true"} {
		_, err := NewAntigravityExecutor(ExecutorConfig{BinaryPath: createMockScript(t, "exit 0\n"), WorkspaceRoot: t.TempDir(), ReadArgs: []string{"--sandbox", bad}})
		require.Error(t, err, "%s must be refused in read args", bad)
		_, err = NewAntigravityExecutor(ExecutorConfig{BinaryPath: createMockScript(t, "exit 0\n"), WorkspaceRoot: t.TempDir(), ActArgs: []string{bad}})
		require.Error(t, err, "%s must be refused in act args", bad)
	}
	// And whatever the tier, the bypass flag never reaches the process.
	argv := runRecorded(t, ExecutorConfig{ToolsEnabled: true, ReadArgs: []string{"--sandbox"}, ActArgs: []string{"--sandbox"}}, toolTask("act"))
	assert.NotContains(t, argv, "dangerously")
}

func TestExecutor_EffortFlag(t *testing.T) {
	assert.Contains(t, runRecorded(t, ExecutorConfig{Effort: "low"}, toolTask("none")), "--effort\nlow")
	assert.NotContains(t, runRecorded(t, ExecutorConfig{}, toolTask("none")), "--effort")
	_, err := NewAntigravityExecutor(ExecutorConfig{BinaryPath: createMockScript(t, "exit 0\n"), WorkspaceRoot: t.TempDir(), Effort: "turbo"})
	require.Error(t, err)
}

func TestAntigravityExecutor_JJTurn(t *testing.T) {
	dumpFile := filepath.Join(t.TempDir(), "env_argv.json")
	script := createMockScript(t, fmt.Sprintf(`
python3 -c '
import os, sys, json
data = {
    "args": sys.argv[1:],
    "task_id_env": os.environ.get("GRIFFIN_TASK_ID", "")
}
with open(%q, "w") as f:
    json.dump(data, f)
print(json.dumps({
    "conversation_id": "c1",
    "status": "SUCCESS",
    "response": "JJ assistant turn response",
    "usage": {"total_tokens": 42}
}))
' "$@"
exit 0
`, dumpFile))

	wsRoot := t.TempDir()
	exec, err := NewAntigravityExecutor(ExecutorConfig{
		BinaryPath:       script,
		WorkspaceRoot:    wsRoot,
		ExecutionTimeout: 5 * time.Second,
		AllowBypass:      true, // Even with AllowBypass=true, JJ turns must not get --dangerously-skip-permissions
		ToolsEnabled:     true,
	})
	require.NoError(t, err)

	taskID := uuid.New()
	task := &domain.Task{
		ID:            taskID,
		Title:         "JJ TURN - How are my tasks?",
		ManagerDomain: "JJ",
		Goal:          "How are my tasks?",
		InputPayload:  json.RawMessage(`{"kind":"jj_turn","conversation_id":"` + uuid.NewString() + `","message":"How are my tasks?"}`),
	}

	res, err := exec.Execute(context.Background(), task)
	require.NoError(t, err)
	require.NotNil(t, res)
	assert.Equal(t, "SUCCESS", res.Status)
	assert.Equal(t, "JJ assistant turn response", res.TextOutput)

	dumpBytes, err := os.ReadFile(dumpFile)
	require.NoError(t, err)
	var dump struct {
		Args      []string `json:"args"`
		TaskIDEnv string   `json:"task_id_env"`
	}
	require.NoError(t, json.Unmarshal(dumpBytes, &dump))

	assert.Equal(t, taskID.String(), dump.TaskIDEnv, "GRIFFIN_TASK_ID env var must match task.ID")

	argsStr := fmt.Sprintf("%v", dump.Args)
	assert.Contains(t, dump.Args, "--output-format")
	assert.Contains(t, dump.Args, "--disable-slash-commands")
	assert.Contains(t, dump.Args, "--model")
	assert.Contains(t, dump.Args, "gemini-4-hydrogen-medium")
	assert.Contains(t, dump.Args, "--print-timeout")
	assert.NotContains(t, argsStr, "--dangerously-skip-permissions", "JJ turn must never skip permissions")
}

func TestAntigravityExecutor_AgentJobExecution(t *testing.T) {
	dumpFile := filepath.Join(t.TempDir(), "job_agy_dump.json")
	mockScript := createMockScript(t, fmt.Sprintf(`
args_json=$(printf '%%s\n' "$@" | jq -R . | jq -s .)
jq -n --arg task_id "$GRIFFIN_TASK_ID" --argjson args "$args_json" '{args: $args, task_id_env: $task_id}' > %q
echo '{"status":"SUCCESS","response":"Job completed successfully","num_turns":1,"usage":{"input_tokens":10,"output_tokens":10,"total_tokens":20}}'
`, dumpFile))

	exec, err := NewAntigravityExecutor(ExecutorConfig{
		BinaryPath:       mockScript,
		WorkspaceRoot:    t.TempDir(),
		ExecutionTimeout: 10 * time.Minute,
		AllowBypass:      true,
		ToolsEnabled:     true,
	})
	require.NoError(t, err)

	taskID := uuid.New()
	task := &domain.Task{
		ID:            taskID,
		Title:         domain.AgentJobTitlePrefix + "Research 20 venture funds",
		ManagerDomain: "JJ",
		Goal:          "Research 20 venture funds",
		InputPayload:  json.RawMessage(`{"kind":"agent_job","goal":"Research 20 venture funds","requires":["jj_brain"]}`),
	}

	res, err := exec.Execute(context.Background(), task)
	require.NoError(t, err)
	require.NotNil(t, res)
	assert.Equal(t, "SUCCESS", res.Status)

	dumpBytes, err := os.ReadFile(dumpFile)
	require.NoError(t, err)
	var dump struct {
		Args      []string `json:"args"`
		TaskIDEnv string   `json:"task_id_env"`
	}
	require.NoError(t, json.Unmarshal(dumpBytes, &dump))

	assert.Equal(t, taskID.String(), dump.TaskIDEnv, "GRIFFIN_TASK_ID env var must match task.ID")

	argsStr := fmt.Sprintf("%v", dump.Args)
	assert.Contains(t, dump.Args, "--output-format")
	assert.Contains(t, dump.Args, "--disable-slash-commands")
	assert.Contains(t, dump.Args, "--model")
	assert.Contains(t, dump.Args, "gemini-4-hydrogen-high")
	assert.Contains(t, dump.Args, "--print-timeout")
	assert.Contains(t, dump.Args, "900s")
	assert.NotContains(t, argsStr, "--dangerously-skip-permissions", "Agent job on brain must never skip permissions")
}
