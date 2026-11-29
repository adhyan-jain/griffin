package localllm

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"os/exec"
	"strconv"
	"strings"
	"time"

	"github.com/griffin/core/internal/domain"
)

const (
	DefaultBaseURL     = "http://127.0.0.1:11434"
	DefaultModel       = "qwen3:8b"
	DefaultModelParams = 8e9
	MinVRAMMB          = 6144
)

// Result holds the output and telemetry from one local Ollama execution.
type Result struct {
	Output       string   `json:"output"`
	Model        string   `json:"model"`
	InputTokens  int      `json:"input_tokens"`
	OutputTokens int      `json:"output_tokens"`
	DurationMS   int      `json:"duration_ms"`
	VRAMPeakMB   *int     `json:"vram_peak_mb,omitempty"`
	EnergyJ      *float64 `json:"energy_j,omitempty"`
	FLOPsEst     *float64 `json:"flops_est,omitempty"`
}

// GPUSample captures instantaneous GPU VRAM (MB) and power draw (Watts).
type GPUSample struct {
	VRAMUsedMB int
	PowerW     float64
}

// Client calls a local Ollama daemon and samples GPU telemetry via nvidia-smi.
type Client struct {
	BaseURL     string
	Model       string
	ModelParams float64
	HTTP        *http.Client
	SampleGPU   func(ctx context.Context) (GPUSample, bool)
}

// NewClient constructs an Ollama Client with sensible defaults.
func NewClient(baseURL, model string) *Client {
	if strings.TrimSpace(baseURL) == "" {
		baseURL = DefaultBaseURL
	}
	if strings.TrimSpace(model) == "" {
		model = DefaultModel
	}
	return &Client{
		BaseURL:     strings.TrimRight(baseURL, "/"),
		Model:       model,
		ModelParams: DefaultModelParams,
		HTTP:        &http.Client{Timeout: 60 * time.Second},
		SampleGPU:   queryNvidiaSMI,
	}
}

// Available probes Ollama (/api/tags) and nvidia-smi total VRAM (>= MinVRAMMB).
func Available(ctx context.Context, baseURL string) bool {
	if strings.TrimSpace(baseURL) == "" {
		baseURL = DefaultBaseURL
	}
	reqCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, strings.TrimRight(baseURL, "/")+"/api/tags", nil)
	if err != nil {
		return false
	}
	resp, err := (&http.Client{Timeout: 2 * time.Second}).Do(req)
	if err != nil {
		return false
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return false
	}
	return hasMinVRAM(reqCtx, MinVRAMMB)
}

func hasMinVRAM(ctx context.Context, minMB int) bool {
	out, err := exec.CommandContext(ctx, "nvidia-smi", "--query-gpu=memory.total", "--format=csv,noheader,nounits").Output()
	if err != nil {
		return false
	}
	for _, line := range strings.Split(strings.TrimSpace(string(out)), "\n") {
		v, err := strconv.Atoi(strings.TrimSpace(line))
		if err == nil && v >= minMB {
			return true
		}
	}
	return false
}

func queryNvidiaSMI(ctx context.Context) (GPUSample, bool) {
	out, err := exec.CommandContext(ctx, "nvidia-smi", "--query-gpu=memory.used,power.draw", "--format=csv,noheader,nounits").Output()
	if err != nil {
		return GPUSample{}, false
	}
	line := strings.TrimSpace(strings.Split(strings.TrimSpace(string(out)), "\n")[0])
	parts := strings.Split(line, ",")
	if len(parts) < 2 {
		return GPUSample{}, false
	}
	vram, err1 := strconv.Atoi(strings.TrimSpace(parts[0]))
	power, err2 := strconv.ParseFloat(strings.TrimSpace(parts[1]), 64)
	if err1 != nil || err2 != nil {
		return GPUSample{}, false
	}
	return GPUSample{VRAMUsedMB: vram, PowerW: power}, true
}

// Run executes a bounded local_llm operation against Ollama and validates format_json against Schema.
func (c *Client) Run(ctx context.Context, act *domain.LocalLLMAction) (*Result, error) {
	if act == nil {
		return nil, fmt.Errorf("%w: local_llm action is nil", domain.ErrValidation)
	}
	model := strings.TrimSpace(act.Model)
	if model == "" {
		model = c.Model
	}
	prompt := buildPrompt(act)

	reqBody := map[string]any{
		"model":  model,
		"prompt": prompt,
		"stream": false,
	}
	if act.Op == domain.LocalLLMFormatJSON {
		reqBody["format"] = "json"
	}
	rawReq, _ := json.Marshal(reqBody)

	var preSample GPUSample
	var hasPre bool
	if c.SampleGPU != nil {
		preSample, hasPre = c.SampleGPU(ctx)
	}

	started := time.Now()
	httpClient := c.HTTP
	if httpClient == nil {
		httpClient = &http.Client{Timeout: 60 * time.Second}
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.BaseURL+"/api/generate", bytes.NewReader(rawReq))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := httpClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("ollama generate: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("ollama returned HTTP %d", resp.StatusCode)
	}

	var gen struct {
		Response        string `json:"response"`
		PromptEvalCount int    `json:"prompt_eval_count"`
		EvalCount       int    `json:"eval_count"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&gen); err != nil {
		return nil, fmt.Errorf("decode ollama response: %w", err)
	}
	dur := time.Since(started)

	if act.Op == domain.LocalLLMFormatJSON {
		if err := domain.ValidateJSONAgainstSchema(gen.Response, act.Schema); err != nil {
			return nil, fmt.Errorf("format_json schema validation failed: %w", err)
		}
	}

	res := &Result{
		Output:       strings.TrimSpace(gen.Response),
		Model:        model,
		InputTokens:  gen.PromptEvalCount,
		OutputTokens: gen.EvalCount,
		DurationMS:   int(dur.Milliseconds()),
	}

	if c.SampleGPU != nil {
		postSample, hasPost := c.SampleGPU(ctx)
		if hasPre || hasPost {
			peak := preSample.VRAMUsedMB
			if postSample.VRAMUsedMB > peak {
				peak = postSample.VRAMUsedMB
			}
			res.VRAMPeakMB = &peak
			avgPower := postSample.PowerW
			if hasPre && hasPost {
				avgPower = (preSample.PowerW + postSample.PowerW) / 2.0
			} else if hasPre {
				avgPower = preSample.PowerW
			}
			energy := avgPower * dur.Seconds()
			res.EnergyJ = &energy
		}
	}

	params := c.ModelParams
	if params <= 0 {
		params = DefaultModelParams
	}
	totalTokens := float64(gen.PromptEvalCount + gen.EvalCount)
	if totalTokens > 0 {
		flops := 2.0 * params * totalTokens
		res.FLOPsEst = &flops
	}

	return res, nil
}

func buildPrompt(act *domain.LocalLLMAction) string {
	switch act.Op {
	case domain.LocalLLMFormatJSON:
		schemaBytes, _ := json.Marshal(act.Schema)
		return fmt.Sprintf("Convert the input into strict JSON matching this schema: %s\n\nInput:\n%s\n\nJSON:", string(schemaBytes), act.Input)
	case domain.LocalLLMExtract:
		return "Extract the key structured facts concisely from the following text:\n\n" + act.Input
	case domain.LocalLLMSpellcheck:
		return "Fix spelling and grammar only; preserve meaning and tone:\n\n" + act.Input
	case domain.LocalLLMSummarizeShort:
		return "Summarize in 2-3 concise sentences:\n\n" + act.Input
	default:
		return act.Input
	}
}
