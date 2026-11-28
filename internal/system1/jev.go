package system1

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"time"
)

var (
	// ErrJevDisabled indicates Jev external safety guard is not enabled.
	ErrJevDisabled = errors.New("jev guard is disabled")
	// ErrJevCapReached indicates monthly spending budget has been exceeded.
	ErrJevCapReached = errors.New("monthly jev spending cap reached")
)

// UsageRecorder tracks monthly API spending.
type UsageRecorder interface {
	GetMonthlyUsage(ctx context.Context) (float64, error)
	RecordUsage(ctx context.Context, costUSD float64) error
}

// Jev is an opt-in external guard adapter that routes requests through Jevons safety model.
type Jev struct {
	BaseURL       string
	APIKey        string
	MonthlyCapUSD float64
	Usage         UsageRecorder
	HTTP          *http.Client
}

// NewJev creates a Jev adapter.
func NewJev(apiKey string, monthlyCapUSD float64, usage UsageRecorder) *Jev {
	baseURL := os.Getenv("JEV_BASE_URL")
	if baseURL == "" {
		baseURL = "https://api.jevons.ai/v1"
	}
	return &Jev{
		BaseURL:       baseURL,
		APIKey:        apiKey,
		MonthlyCapUSD: monthlyCapUSD,
		Usage:         usage,
		HTTP:          &http.Client{Timeout: 5 * time.Second},
	}
}

// Enabled returns true if an API key is configured.
func (j *Jev) Enabled() bool {
	return j != nil && j.APIKey != ""
}

type jevRequest struct {
	Text string `json:"text"`
}

type jevResponse struct {
	Hazards Hazards `json:"hazards"`
	CostUSD float64 `json:"cost_usd"`
}

// Guard inspects text against external hazard policies if enabled and within budget.
func (j *Jev) Guard(ctx context.Context, text string) (Hazards, error) {
	if !j.Enabled() {
		return Hazards{}, nil
	}

	if j.Usage != nil && j.MonthlyCapUSD > 0 {
		used, err := j.Usage.GetMonthlyUsage(ctx)
		if err == nil && used >= j.MonthlyCapUSD {
			return nil, ErrJevCapReached
		}
	}

	body, err := json.Marshal(jevRequest{Text: text})
	if err != nil {
		return nil, fmt.Errorf("failed to marshal jev request: %w", err)
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, j.BaseURL+"/guard", bytes.NewReader(body))
	if err != nil {
		return nil, fmt.Errorf("failed to build jev request: %w", err)
	}
	req.Header.Set("Authorization", "Bearer "+j.APIKey)
	req.Header.Set("Content-Type", "application/json")

	httpClient := j.HTTP
	if httpClient == nil {
		httpClient = http.DefaultClient
	}

	resp, err := httpClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("jev request failed: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("jev request returned HTTP %d", resp.StatusCode)
	}

	var result jevResponse
	if err := json.NewDecoder(resp.Body).Decode(&result); err != nil {
		return nil, fmt.Errorf("failed to decode jev response: %w", err)
	}

	if j.Usage != nil && result.CostUSD > 0 {
		_ = j.Usage.RecordUsage(ctx, result.CostUSD)
	}

	if result.Hazards == nil {
		result.Hazards = make(Hazards)
	}

	return result.Hazards, nil
}
