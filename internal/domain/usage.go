package domain

import (
	"time"

	"github.com/google/uuid"
)

// TaskUsage records per-turn/per-task model & local-GPU telemetry in task_usage (ADR-145).
type TaskUsage struct {
	ID           uuid.UUID  `json:"id"`
	UserID       uuid.UUID  `json:"user_id"`
	TaskID       *uuid.UUID `json:"task_id,omitempty"`
	Engine       string     `json:"engine"` // agy_ec2, agy_laptop, gemini_api, ollama, jev, system1
	Model        string     `json:"model"`
	InputTokens  int        `json:"input_tokens"`
	OutputTokens int        `json:"output_tokens"`
	DurationMS   int        `json:"duration_ms"`
	VRAMPeakMB   *int       `json:"vram_peak_mb,omitempty"`
	EnergyJ      *float64   `json:"energy_j,omitempty"`
	FLOPsEst     *float64   `json:"flops_est,omitempty"`
	CostUSD      float64    `json:"cost_usd"`
	CreatedAt    time.Time  `json:"created_at"`
}

// EngineUsage aggregates telemetry for one engine over a window.
type EngineUsage struct {
	Engine       string   `json:"engine"`
	Turns        int      `json:"turns"`
	InputTokens  int64    `json:"input_tokens"`
	OutputTokens int64    `json:"output_tokens"`
	DurationMS   int64    `json:"duration_ms"`
	VRAMPeakMB   *int     `json:"vram_peak_mb,omitempty"`
	EnergyJ      *float64 `json:"energy_j,omitempty"`
	FLOPsEst     *float64 `json:"flops_est,omitempty"`
	CostUSD      float64  `json:"cost_usd"`
}

// UsageReport is returned by GET /api/v1/usage?days=.
type UsageReport struct {
	Days     int           `json:"days"`
	ByEngine []EngineUsage `json:"by_engine"`
	Totals   EngineUsage   `json:"totals"`
}
