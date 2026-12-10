package antigravity

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/google/uuid"

	"github.com/griffin/core/internal/domain"
	"github.com/griffin/core/internal/worker"
)

// ExecutorConfig holds configuration parameters for AntigravityExecutor.
type ExecutorConfig struct {
	BinaryPath                string
	MaxConcurrent             int
	ExecutionTimeout          time.Duration
	GracefulTermination       time.Duration
	WorkspaceRoot             string
	RetainWorkspacesOnFailure bool
	DefaultModel              string
	VersionProbeTimeout       time.Duration // timeout for `agy --version` at construction (default 5s)

	// ToolsEnabled is the master switch for the read and act tiers. Off (the default) means every task
	// runs text-only exactly as before, whatever tier it asked for.
	// Adaptive concurrency: MaxConcurrent is the ceiling; agents are admitted only while the machine has
	// memory and CPU for them (see Limiter). Zero values use sensible defaults.
	ReserveMB  int
	AgentMB    int
	LoadFactor float64
	Probe      Probe

	ToolsEnabled bool
	// AllowBypass allows --dangerously-skip-permissions on the laptop host (ADR-079) so headless agy print mode
	// can execute read/act tools non-interactively without prompting.
	AllowBypass bool
	// ReadArgs and ActArgs are the extra agy flags for each tier, for example "--mode plan --sandbox".
	// They are validated at construction: flags that bypass permission checks are refused.
	ReadArgs []string
	ActArgs  []string
	// Effort is an optional reasoning-effort level (low|medium|high|xhigh|max); empty leaves agy's default.
	Effort string
	Logger *slog.Logger
}

// AntigravityExecutor executes tasks by invoking the Google Antigravity CLI (agy).
type AntigravityExecutor struct {
	cfg       ExecutorConfig
	workspace *WorkspaceManager
	limiter   *Limiter
	logger    *slog.Logger
	facts     RuntimeFacts

	// Health and authentication telemetry
	healthy       atomic.Bool
	quotaUntil    atomic.Int64
	healthMu      sync.RWMutex
	lastHealthErr error
}

// NewAntigravityExecutor creates and initializes an AntigravityExecutor.
func NewAntigravityExecutor(cfg ExecutorConfig) (*AntigravityExecutor, error) {
	if cfg.BinaryPath == "" {
		cfg.BinaryPath = "agy"
	}
	if cfg.MaxConcurrent <= 0 {
		cfg.MaxConcurrent = 1
	}
	if cfg.MaxConcurrent > 32 {
		cfg.MaxConcurrent = 32 // an absolute sanity bound; the real limit is what the machine can hold
	}
	if cfg.ExecutionTimeout <= 0 {
		cfg.ExecutionTimeout = 300 * time.Second
	}
	if cfg.GracefulTermination <= 0 {
		cfg.GracefulTermination = 5 * time.Second
	}
	if cfg.VersionProbeTimeout <= 0 {
		cfg.VersionProbeTimeout = 5 * time.Second
	}
	if cfg.Logger == nil {
		cfg.Logger = slog.Default()
	}

	if err := validateToolArgs(cfg); err != nil {
		return nil, err
	}

	wsMgr, err := NewWorkspaceManager(cfg.WorkspaceRoot, cfg.RetainWorkspacesOnFailure)
	if err != nil {
		return nil, fmt.Errorf("antigravity executor workspace: %w", err)
	}

	exec := &AntigravityExecutor{
		cfg:       cfg,
		workspace: wsMgr,
		limiter:   NewLimiter(LimiterConfig{Ceiling: cfg.MaxConcurrent, ReserveMB: cfg.ReserveMB, AgentMB: cfg.AgentMB, LoadFactor: cfg.LoadFactor, Probe: cfg.Probe}),
		logger:    cfg.Logger,
	}
	exec.healthy.Store(true)

	model := cfg.DefaultModel
	if model == "" {
		model = "default"
	}
	exec.facts = RuntimeFacts{Name: providerLabel, Version: detectVersion(cfg.BinaryPath, cfg.VersionProbeTimeout), Model: model}
	cfg.Logger.Info("Antigravity runtime detected", "version", exec.facts.Version, "model", exec.facts.Model)

	return exec, nil
}

// forbiddenArgs can never reach agy, in any tier: they switch off the permission checks that make tool
// use safe, or they would let a config value replace the prompt.
var forbiddenArgs = []string{"--dangerously-skip-permissions", "-p", "--print", "--prompt", "--prompt-interactive", "-i", "--remote-agent", "--remote-control"}

func validateToolArgs(cfg ExecutorConfig) error {
	for _, set := range [][]string{cfg.ReadArgs, cfg.ActArgs} {
		for _, a := range set {
			name := a
			if i := strings.IndexByte(a, '='); i > 0 {
				name = a[:i]
			}
			for _, bad := range forbiddenArgs {
				if name == bad {
					if cfg.AllowBypass && bad == "--dangerously-skip-permissions" {
						continue
					}
					return fmt.Errorf("antigravity executor: %q is not allowed in tool arguments", bad)
				}
			}
		}
	}
	switch cfg.Effort {
	case "", "low", "medium", "high", "xhigh", "max":
	default:
		return fmt.Errorf("antigravity executor: invalid effort %q (want low|medium|high|xhigh|max)", cfg.Effort)
	}
	return nil
}

// HasCapacity reports whether another agent would be admitted right now. The worker checks it before
// claiming a task, so work waits in the queue instead of sitting claimed but not started.
func (e *AntigravityExecutor) HasCapacity() bool { return e.limiter.HasCapacity() }

// ToolsEnabled reports whether the read and act tiers are active. The worker only asks for an
// approval when this is true, so with tools off nothing changes.
func (e *AntigravityExecutor) ToolsEnabled() bool { return e.cfg.ToolsEnabled }

// toolArgs returns the extra flags for a tier (nil for text-only).
func (e *AntigravityExecutor) toolArgs(mode domain.ToolMode) []string {
	if !e.cfg.ToolsEnabled {
		return nil
	}
	switch mode {
	case domain.ToolRead:
		if len(e.cfg.ReadArgs) > 0 {
			return e.cfg.ReadArgs
		}
		return nil
	case domain.ToolAct:
		if len(e.cfg.ActArgs) > 0 {
			return e.cfg.ActArgs
		}
		return []string{"--mode", "accept-edits"}
	}
	return nil
}

// RuntimeFacts returns the cached provider runtime description.
func (e *AntigravityExecutor) RuntimeFacts() RuntimeFacts {
	return e.facts
}

// Name returns the provider name.
func (e *AntigravityExecutor) Name() string {
	return "antigravity"
}

// IsHealthy reports whether the executor is functional and authenticated.
func (e *AntigravityExecutor) IsHealthy(ctx context.Context) (bool, error) {
	e.healthMu.RLock()
	lastErr := e.lastHealthErr
	e.healthMu.RUnlock()

	if lastErr != nil {
		return false, lastErr
	}
	if time.Now().Before(time.Unix(0, e.quotaUntil.Load())) {
		return false, ErrRateLimitExceeded
	}

	// Verify the binary exists in PATH or at specified path
	_, err := exec.LookPath(e.cfg.BinaryPath)
	if err != nil {
		return false, fmt.Errorf("%w: %s", ErrBinaryNotFound, e.cfg.BinaryPath)
	}

	return e.healthy.Load(), nil
}

// MarkUnhealthy explicitly records a health/auth error.
func (e *AntigravityExecutor) MarkUnhealthy(err error) {
	e.healthy.Store(false)
	e.healthMu.Lock()
	e.lastHealthErr = err
	e.healthMu.Unlock()
}

// ResetHealth clears any recorded health errors.
func (e *AntigravityExecutor) ResetHealth() {
	e.healthy.Store(true)
	e.quotaUntil.Store(0)
	e.healthMu.Lock()
	e.lastHealthErr = nil
	e.healthMu.Unlock()
}

var quotaResetPattern = regexp.MustCompile(`(?i)resets?\s+in\s+([0-9]+(?:h|m|s)(?:[0-9]+(?:h|m|s))*)`)

func quotaRetryAfter(stderr string) time.Duration {
	const fallback = 15 * time.Minute
	match := quotaResetPattern.FindStringSubmatch(stderr)
	if len(match) < 2 {
		return fallback
	}
	wait, err := time.ParseDuration(match[1])
	if err != nil || wait <= 0 {
		return fallback
	}
	if wait > 7*24*time.Hour {
		return 7 * 24 * time.Hour
	}
	return wait
}

func deniedNames(d []DeniedAction) string {
	names := make([]string, 0, len(d))
	for _, a := range d {
		n := a.DisplayName
		if n == "" {
			n = a.Action
		}
		names = append(names, n)
	}
	return strings.Join(names, ", ")
}

type inputImageData struct {
	MimeType string `json:"mime_type"`
	Data     string `json:"data"`
}

type inputEnvelope struct {
	ConversationID string           `json:"conversation_id"`
	Model          string           `json:"model"`
	JSONSchema     json.RawMessage  `json:"json_schema"`
	Images         []inputImageData `json:"images"`
}

// Execute claims a concurrency token, provisions an isolated scratchpad, invokes the CLI, and reaps process groups.
func (e *AntigravityExecutor) Execute(ctx context.Context, task *domain.Task) (*worker.ExecutionResult, error) {
	if wait := time.Until(time.Unix(0, e.quotaUntil.Load())); wait > 0 {
		return &worker.ExecutionResult{ProviderName: "antigravity", Status: "FAILED", Error: ErrRateLimitExceeded,
			Retryable: true, RetryAfter: wait}, ErrRateLimitExceeded
	}
	// 1. Wait until the machine has room for another agent (adaptive, not a fixed number).
	var peakMB atomic.Int64
	if err := e.limiter.Acquire(ctx); err != nil {
		return &worker.ExecutionResult{
			ProviderName: "antigravity",
			Status:       "FAILED",
			Error:        err,
			Retryable:    false,
		}, err
	}
	// The run's measured peak memory refines the limiter's estimate of what an agent costs here.
	defer func() { e.limiter.Release(int(peakMB.Load())) }()

	execID := uuid.New()
	start := time.Now()

	// 2. Provision isolated scratch workspace
	wsDir, err := e.workspace.CreateWorkspace(task, execID)
	if err != nil {
		return &worker.ExecutionResult{
			ExecutionID:  execID,
			ProviderName: "antigravity",
			Status:       "FAILED",
			Error:        err,
			Retryable:    false,
		}, err
	}

	failed := true
	defer func() {
		_ = e.workspace.CleanupWorkspace(wsDir, failed)
	}()

	// 3. Extract prompt, conversation continuation, model, schema from payload or task definition
	var conversationID string
	var model string
	var jsonSchema []byte

	if len(task.InputPayload) > 0 {
		var env inputEnvelope
		if err := json.Unmarshal(task.InputPayload, &env); err == nil {
			if env.ConversationID != "" {
				conversationID = env.ConversationID
			}
			if env.Model != "" {
				model = env.Model
			}
			if len(env.JSONSchema) > 0 && string(env.JSONSchema) != "null" {
				jsonSchema = env.JSONSchema
			}
			for i, img := range env.Images {
				if img.Data != "" {
					rawBytes, decErr := base64.StdEncoding.DecodeString(img.Data)
					if decErr == nil && len(rawBytes) > 0 {
						ext := ".png"
						if strings.Contains(img.MimeType, "jpeg") || strings.Contains(img.MimeType, "jpg") {
							ext = ".jpg"
						} else if strings.Contains(img.MimeType, "webp") {
							ext = ".webp"
						}
						imgName := fmt.Sprintf("attached_image_%d%s", i+1, ext)
						_ = os.WriteFile(filepath.Join(wsDir, imgName), rawBytes, 0o644)
					}
				}
			}
		}
	}

	if model == "" {
		model = e.cfg.DefaultModel
	}

	// 4. Construct argv arguments without shell interpolation
	isJJ := IsJJTurn(task)
	isJob := domain.IsAgentJob(task.Title)
	var prompt string
	var args []string

	execTimeout := e.cfg.ExecutionTimeout
	if isJJ {
		prompt = BuildJJTurnPrompt(task)
		execTimeout = 95 * time.Second
		jjModel := os.Getenv("JJ_AGY_MODEL")
		if jjModel == "" {
			jjModel = "gemini-4-hydrogen-medium"
		}
		args = []string{
			"-p", prompt,
			"--output-format", "json",
			"--disable-slash-commands",
			"--model", jjModel,
			"--print-timeout", "90s",
		}
	} else if isJob {
		prompt = BuildAgentJobPrompt(task)
		jobBudget := 15 * time.Minute
		if envBudget := os.Getenv("JJ_AGY_JOB_BUDGET"); envBudget != "" {
			if d, err := time.ParseDuration(envBudget); err == nil && d > 0 {
				jobBudget = d
			}
		} else if e.cfg.ExecutionTimeout > jobBudget {
			jobBudget = e.cfg.ExecutionTimeout
		}
		execTimeout = jobBudget + 30*time.Second
		jobModel := os.Getenv("JJ_AGY_JOB_MODEL")
		if jobModel == "" {
			jobModel = "gemini-4-hydrogen-high"
		}
		args = []string{
			"-p", prompt,
			"--output-format", "json",
			"--disable-slash-commands",
			"--model", jobModel,
			"--print-timeout", fmt.Sprintf("%ds", int(jobBudget.Seconds())),
		}
	} else {
		mode := domain.ToolModeFor(task)
		if !e.cfg.ToolsEnabled {
			mode = domain.ToolNone
		}
		prompt = buildPromptWith(preambleFor(mode), task, task.RetryCount+1, e.facts)
		args = []string{
			"-p", prompt,
			"--output-format", "json",
			"--disable-slash-commands",
		}
		// agy's own wait for a print run is 5 minutes, after which it returns nothing even when the work is going
		// well. Let it run as long as this executor will, less a margin so the result still comes back in time.
		if wait := e.cfg.ExecutionTimeout - 20*time.Second; wait > 5*time.Minute {
			args = append(args, "--print-timeout", fmt.Sprintf("%ds", int(wait/time.Second)))
		}
		if e.cfg.ToolsEnabled && e.cfg.AllowBypass {
			args = append(args, "--dangerously-skip-permissions")
			if _, err := os.Stat("/home/adhyan/Desktop"); err == nil {
				args = append(args, "--add-dir", "/home/adhyan/Desktop")
			}
			// Tailored resumes are written under Documents/Griffin, outside the Desktop folder.
			if _, err := os.Stat("/home/adhyan/Documents/Griffin"); err == nil {
				args = append(args, "--add-dir", "/home/adhyan/Documents/Griffin")
			}
		}
		args = append(args, e.toolArgs(mode)...)
	}

	if !isJJ && !isJob && e.cfg.Effort != "" {
		args = append(args, "--effort", e.cfg.Effort)
	}

	if !isJJ && !isJob && conversationID != "" {
		args = append(args, "--conversation", conversationID)
	}
	if !isJJ && !isJob && model != "" {
		args = append(args, "--model", model)
	}
	if !isJJ && !isJob && len(jsonSchema) > 0 {
		args = append(args, "--json-schema", string(jsonSchema))
	}

	// 5. Setup subprocess with isolated process group
	procCtx, cancelProc := context.WithTimeout(ctx, execTimeout)
	defer cancelProc()

	cmd := exec.Command(e.cfg.BinaryPath, args...)
	cmd.Dir = wsDir
	cmd.Env = append(os.Environ(), "GRIFFIN_TASK_ID="+task.ID.String(), fmt.Sprintf("GRIFFIN_CLAIM_GENERATION=%d", task.ClaimGeneration))
	if task.LeasedBy != nil {
		cmd.Env = append(cmd.Env, "GRIFFIN_TASK_WORKER_ID="+*task.LeasedBy)
	}
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}

	var stdoutBuf, stderrBuf bytes.Buffer
	cmd.Stdout = &stdoutBuf
	cmd.Stderr = &stderrBuf

	e.logger.Info("Starting Antigravity subprocess",
		"task_id", task.ID,
		"exec_id", execID,
		"binary", e.cfg.BinaryPath,
		"workspace", wsDir,
		"conversation_id", conversationID,
		"agy_version", e.facts.Version,
		"model", e.facts.Model,
	)

	if err := cmd.Start(); err != nil {
		if errors.Is(err, exec.ErrNotFound) || errors.Is(err, os.ErrNotExist) || errors.Is(err, syscall.ENOENT) {
			e.MarkUnhealthy(ErrBinaryNotFound)
			return &worker.ExecutionResult{
				ExecutionID:  execID,
				ProviderName: "antigravity",
				Status:       "FAILED",
				Error:        ErrBinaryNotFound,
				Retryable:    false,
			}, ErrBinaryNotFound
		}
		return &worker.ExecutionResult{
			ExecutionID:  execID,
			ProviderName: "antigravity",
			Status:       "FAILED",
			Error:        err,
			Retryable:    false,
		}, err
	}

	pgid := cmd.Process.Pid

	// Sample the process group's memory so admission follows what agents really use.
	stopSampling := make(chan struct{})
	defer close(stopSampling)
	go func() {
		t := time.NewTicker(2 * time.Second)
		defer t.Stop()
		for {
			select {
			case <-stopSampling:
				return
			case <-t.C:
				if m := int64(groupRSSMB(pgid)); m > peakMB.Load() {
					peakMB.Store(m)
				}
			}
		}
	}()

	// 6. Asynchronous wait with process tree termination
	done := make(chan error, 1)
	go func() {
		done <- cmd.Wait()
	}()

	var waitErr error
	select {
	case <-procCtx.Done():
		e.logger.Warn("Antigravity process context cancelled or timed out; terminating process group",
			"task_id", task.ID,
			"pgid", pgid,
		)

		// Send SIGTERM to entire process group (-pgid)
		_ = syscall.Kill(-pgid, syscall.SIGTERM)

		// Await graceful termination or enforce SIGKILL
		select {
		case <-done:
			// Terminated gracefully
		case <-time.After(e.cfg.GracefulTermination):
			e.logger.Error("Antigravity process did not exit within graceful period; killing with SIGKILL",
				"task_id", task.ID,
				"pgid", pgid,
			)
			_ = syscall.Kill(-pgid, syscall.SIGKILL)
			<-done // Ensure child is reaped to avoid zombie
		}

		duration := time.Since(start)
		if ctx.Err() != nil {
			return &worker.ExecutionResult{
				ExecutionID:  execID,
				ProviderName: "antigravity",
				Status:       "CANCELLED",
				Duration:     duration,
				Error:        ErrProcessCancelled,
				Retryable:    false,
			}, ErrProcessCancelled
		}

		return &worker.ExecutionResult{
			ExecutionID:  execID,
			ProviderName: "antigravity",
			Status:       "TIMED_OUT",
			Duration:     duration,
			Error:        ErrProcessTimeout,
			Retryable:    true,
		}, ErrProcessTimeout

	case waitErr = <-done:
		// Process completed
	}

	duration := time.Since(start)

	// Determine exit code
	exitCode := 0
	if waitErr != nil {
		var exitErr *exec.ExitError
		if errors.As(waitErr, &exitErr) {
			exitCode = exitErr.ExitCode()
		} else {
			exitCode = 1
		}
	}

	// 7. Parse structured response and handle errors
	parsed, parseErr := ParseOutput(stdoutBuf.Bytes(), stderrBuf.Bytes(), exitCode)
	if parseErr != nil {
		if errors.Is(parseErr, ErrAuthenticationRequired) {
			e.MarkUnhealthy(ErrAuthenticationRequired)
			e.logger.Error("Antigravity authentication failure encountered", "task_id", task.ID, "error", parseErr)
			return &worker.ExecutionResult{
				ExecutionID:  execID,
				ProviderName: "antigravity",
				Status:       "FAILED",
				Duration:     duration,
				Error:        ErrAuthenticationRequired,
				Retryable:    false,
			}, ErrAuthenticationRequired
		}

		if errors.Is(parseErr, ErrRateLimitExceeded) {
			wait := quotaRetryAfter(stderrBuf.String())
			e.quotaUntil.Store(time.Now().Add(wait).UnixNano())
			e.logger.Warn("Antigravity rate limit or quota exceeded", "task_id", task.ID, "error", parseErr)
			return &worker.ExecutionResult{
				ExecutionID:  execID,
				ProviderName: "antigravity",
				Status:       "FAILED",
				Duration:     duration,
				Error:        ErrRateLimitExceeded,
				Retryable:    true,
				RetryAfter:   wait,
			}, ErrRateLimitExceeded
		}

		e.logger.Error("Antigravity execution failed to produce valid output",
			"task_id", task.ID,
			"exit_code", exitCode,
			"stderr", truncateRunes(stderrBuf.String(), 500),
			"error", parseErr,
		)
		return &worker.ExecutionResult{
			ExecutionID:  execID,
			ProviderName: "antigravity",
			Status:       "FAILED",
			Duration:     duration,
			Error:        parseErr,
			Retryable:    false,
		}, parseErr
	}

	hasContent := len(parsed.StructuredOutput) > 0 || strings.TrimSpace(parsed.ResponseText) != ""
	if len(parsed.DeniedActions) > 0 {
		names := deniedNames(parsed.DeniedActions)
		if !hasContent {
			cause := fmt.Errorf("%w: model attempted a tool the headless runner cannot approve (denied: %s)", ErrToolPermissionDenied, names)
			e.logger.Warn("Antigravity produced no output because tool actions were denied",
				"task_id", task.ID, "exit_code", exitCode, "agy_version", e.facts.Version, "denied_actions", names)
			return &worker.ExecutionResult{
				ExecutionID:  execID,
				ProviderName: "antigravity",
				Status:       "FAILED",
				Duration:     duration,
				Error:        cause,
				Retryable:    true,
			}, cause
		}
		e.logger.Warn("Antigravity attempted denied tool actions but produced a response",
			"task_id", task.ID, "denied_actions", names)
	} else if !hasContent {
		cause := fmt.Errorf("%w: empty response and no structured output", ErrEmptyResult)
		e.logger.Warn("Antigravity returned an empty result", "task_id", task.ID, "exit_code", exitCode,
			"duration", duration.Round(time.Second).String(),
			"stdout_tail", truncateRunes(tailString(stdoutBuf.String(), 600), 600),
			"stderr_tail", truncateRunes(tailString(stderrBuf.String(), 600), 600))
		return &worker.ExecutionResult{
			ExecutionID:  execID,
			ProviderName: "antigravity",
			Status:       "FAILED",
			Duration:     duration,
			Error:        cause,
			Retryable:    true,
		}, cause
	}

	// Reset health on verified success
	e.ResetHealth()
	failed = false

	var outPayload json.RawMessage
	if len(parsed.StructuredOutput) > 0 {
		outPayload = parsed.StructuredOutput
	} else if strings.TrimSpace(parsed.ResponseText) != "" {
		encoded, _ := json.Marshal(map[string]string{"response": parsed.ResponseText})
		outPayload = encoded
	}

	if len(outPayload) == 0 {
		e.logger.Error("Antigravity exited 0 but returned no result", "task_id", task.ID, "exec_id", execID, "duration", duration)
		return &worker.ExecutionResult{
			ExecutionID:  execID,
			ProviderName: "antigravity",
			Status:       "FAILED",
			Duration:     duration,
			Error:        ErrEmptyResult,
			Retryable:    true,
		}, ErrEmptyResult
	}

	var convID *string
	if parsed.ConversationID != "" {
		cID := parsed.ConversationID
		convID = &cID
	}

	totalTokens := parsed.Usage["total_tokens"]
	inputTokens := parsed.Usage["input_tokens"]
	outputTokens := parsed.Usage["output_tokens"]

	e.logger.Info("Antigravity execution succeeded",
		"task_id", task.ID,
		"exec_id", execID,
		"duration", duration,
		"total_tokens", totalTokens,
		"exit_code", exitCode,
		"agy_version", e.facts.Version,
		"denied_actions", deniedNames(parsed.DeniedActions),
	)

	return &worker.ExecutionResult{
		ExecutionID:      execID,
		ProviderName:     "antigravity",
		ConversationID:   convID,
		Status:           "SUCCESS",
		Output:           outPayload,
		TextOutput:       parsed.ResponseText,
		Duration:         duration,
		PromptTokens:     inputTokens,
		CompletionTokens: outputTokens,
		ExitCode:         &exitCode,
		Model:            e.facts.Model,
		Usage: &worker.UsageMetadata{
			InputTokens:  inputTokens,
			OutputTokens: outputTokens,
			TotalTokens:  totalTokens,
		},
	}, nil
}

// tailString is the last n bytes of s: for a failed run the end of the output says why it stopped.
func tailString(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[len(s)-n:]
}
